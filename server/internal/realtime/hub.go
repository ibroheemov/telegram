package realtime

import "sync"

// Client is one live connection of one session.
type Client struct {
	UserID    int64
	SessionID string
	Send      chan []byte
	done      chan struct{}
	once      sync.Once
	online    bool // guarded by Hub.mu; false while the app is in the background
}

func NewClient(userID int64, sessionID string) *Client {
	return &Client{UserID: userID, SessionID: sessionID, Send: make(chan []byte, 64), done: make(chan struct{}), online: true}
}

// Close signals the writer to stop. Send is never closed, so concurrent Publish calls cannot panic.
func (c *Client) Close() { c.once.Do(func() { close(c.done) }) }

func (c *Client) Done() <-chan struct{} { return c.done }

// Hub fans events out to the connections of each user and tracks who is online.
// It is in-memory, so it serves a single server instance.
type Hub struct {
	mu      sync.RWMutex
	clients map[int64]map[*Client]struct{}
	online  map[int64]bool

	// OnPresenceChange is called (without locks held) when a user goes online or offline.
	OnPresenceChange func(userID int64, online bool)
}

func NewHub() *Hub {
	return &Hub{clients: map[int64]map[*Client]struct{}{}, online: map[int64]bool{}}
}

func (h *Hub) Add(c *Client) {
	h.mu.Lock()
	if h.clients[c.UserID] == nil {
		h.clients[c.UserID] = map[*Client]struct{}{}
	}
	h.clients[c.UserID][c] = struct{}{}
	changed, now := h.recomputeLocked(c.UserID)
	h.mu.Unlock()
	h.notify(c.UserID, changed, now)
}

func (h *Hub) Remove(c *Client) {
	h.mu.Lock()
	if set := h.clients[c.UserID]; set != nil {
		delete(set, c)
		if len(set) == 0 {
			delete(h.clients, c.UserID)
		}
	}
	changed, now := h.recomputeLocked(c.UserID)
	h.mu.Unlock()
	c.Close()
	h.notify(c.UserID, changed, now)
}

// SetOnline marks one connection as foreground (true) or background (false).
func (h *Hub) SetOnline(userID int64, sessionID string, online bool) {
	h.mu.Lock()
	for c := range h.clients[userID] {
		if c.SessionID == sessionID {
			c.online = online
		}
	}
	changed, now := h.recomputeLocked(userID)
	h.mu.Unlock()
	h.notify(userID, changed, now)
}

func (h *Hub) recomputeLocked(userID int64) (changed, online bool) {
	for c := range h.clients[userID] {
		if c.online {
			online = true
			break
		}
	}
	prev := h.online[userID]
	if online {
		h.online[userID] = true
	} else {
		delete(h.online, userID)
	}
	return prev != online, online
}

func (h *Hub) notify(userID int64, changed, online bool) {
	if changed && h.OnPresenceChange != nil {
		h.OnPresenceChange(userID, online)
	}
}

func (h *Hub) IsOnline(userID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.online[userID]
}

// IsConnected reports whether the user has any live connection, in the foreground or not.
func (h *Hub) IsConnected(userID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients[userID]) > 0
}

// Publish sends payload to every connection of userID except those of excludeSession.
// A connection that cannot keep up is closed; it recovers through getDifference on reconnect.
func (h *Hub) Publish(userID int64, payload []byte, excludeSession string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients[userID] {
		if excludeSession != "" && c.SessionID == excludeSession {
			continue
		}
		select {
		case c.Send <- payload:
		case <-c.done:
		default:
			c.Close()
		}
	}
}
