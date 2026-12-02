package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/ibroheemov/jamgram-server/internal/realtime"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

type pushEnvelope struct {
	store.Event
	Users []publicUserJSON `json:"users,omitempty"`
	Chats []store.ChatInfo `json:"chats,omitempty"`
}

// publish pushes each delivery to its user's live connections; skipSession is the session that made the request.
func (s *Server) publish(ctx context.Context, ds []store.Delivery, skipUser int64, skipSession string) {
	if len(ds) == 0 {
		return
	}
	allUsers, allChats := map[int64]struct{}{}, map[int64]struct{}{}
	viewers := make([]int64, 0, len(ds))
	for _, d := range ds {
		collectEventRefs(d.Event, allUsers, allChats)
		viewers = append(viewers, d.UserID)
	}
	usersByID := make(map[int64]publicUserJSON)
	for _, u := range s.usersFor(ctx, allUsers) {
		usersByID[u.ID] = u
	}
	chatIDs := make([]int64, 0, len(allChats))
	for id := range allChats {
		chatIDs = append(chatIDs, id)
	}
	chatsByViewer, err := s.store.ChatInfosForViewers(ctx, chatIDs, viewers)
	if err != nil {
		s.log.Error("load chats for push", "err", err)
	}
	for _, d := range ds {
		users, chats := map[int64]struct{}{}, map[int64]struct{}{}
		collectEventRefs(d.Event, users, chats)
		env := pushEnvelope{Event: d.Event}
		for id := range users {
			if u, ok := usersByID[id]; ok {
				env.Users = append(env.Users, u)
			}
		}
		for _, ci := range chatsByViewer[d.UserID] {
			if _, ok := chats[ci.ID]; ok {
				env.Chats = append(env.Chats, ci)
			}
		}
		payload, err := json.Marshal(env)
		if err != nil {
			s.log.Error("marshal push", "err", err)
			continue
		}
		exclude := ""
		if d.UserID == skipUser {
			exclude = skipSession
		}
		s.hub.Publish(d.UserID, payload, exclude)
	}
	s.pushToOfflineRecipients(ds)
}

// pushToOfflineRecipients wakes devices of recipients who have no live connection, so they can sync and show a notification.
func (s *Server) pushToOfflineRecipients(ds []store.Delivery) {
	var offline []int64
	for _, d := range ds {
		m := d.Event.Message
		if d.Event.Type == "new_message" && m != nil && !m.Out && m.Service == nil && !s.hub.IsConnected(d.UserID) {
			offline = append(offline, d.UserID)
		}
	}
	if len(offline) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		byUser, err := s.store.DeviceTokens(ctx, offline)
		if err != nil {
			s.log.Error("load device tokens", "err", err)
			return
		}
		var tokens []string
		for _, toks := range byUser {
			tokens = append(tokens, toks...)
		}
		if len(tokens) == 0 {
			return
		}
		invalid, err := s.pusher.Send(ctx, tokens, map[string]string{"type": "sync"})
		if err != nil {
			s.log.Error("push failed", "err", err)
		}
		if len(invalid) > 0 {
			if err := s.store.RemoveDevices(ctx, invalid); err != nil {
				s.log.Error("remove invalid devices", "err", err)
			}
		}
	}()
}

// onPresenceChange tells everyone who shares a chat with the user, and is connected, that their status changed.
func (s *Server) onPresenceChange(userID int64, online bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !online {
		if err := s.store.TouchLastSeen(ctx, userID); err != nil {
			s.log.Error("touch last seen", "err", err)
		}
	}
	audience, err := s.store.PresenceAudience(ctx, userID)
	if err != nil {
		s.log.Error("presence audience", "err", err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"type": "presence", "user_id": userID, "online": online, "last_seen": time.Now().Unix()})
	for _, id := range audience {
		s.hub.Publish(id, payload, "")
	}
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		token = r.URL.Query().Get("token")
	}
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	p, err := s.auth.Authenticate(r.Context(), token)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The server-wide write deadline would otherwise kill the long-lived connection.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()

	client := realtime.NewClient(p.UserID, p.SessionID)
	s.hub.Add(client)
	defer s.hub.Remove(client)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	pts, _ := s.store.State(ctx, p.UserID)
	hello, _ := json.Marshal(map[string]any{"type": "hello", "pts": pts})
	if !writeWS(ctx, conn, hello) {
		return
	}
	// A device that connects while a call is ringing for it still gets to ring.
	if c, err := s.store.PendingCallFor(ctx, p.UserID); err == nil && c != nil {
		if !writeWS(ctx, conn, s.callEventPayload(ctx, *c, p.UserID)) {
			return
		}
	}
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case msg := <-client.Send:
			if !writeWS(ctx, conn, msg) {
				return
			}
		case <-ping.C:
			pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		case <-client.Done():
			conn.Close(websocket.StatusTryAgainLater, "slow consumer")
			return
		case <-ctx.Done():
			return
		}
	}
}

func writeWS(ctx context.Context, conn *websocket.Conn, msg []byte) bool {
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, msg) == nil
}
