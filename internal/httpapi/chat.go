package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

const maxMessageRunes = 4096

type publicUserJSON struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
	Bio       string `json:"bio"`
	AvatarID  int64  `json:"avatar_id,omitempty"`
	Online    bool   `json:"online"`
	LastSeen  int64  `json:"last_seen"`
}

func (s *Server) publicUsers(us []store.User) []publicUserJSON {
	out := make([]publicUserJSON, 0, len(us))
	for _, u := range us {
		out = append(out, publicUserJSON{
			ID: u.ID, FirstName: u.FirstName, LastName: u.LastName, Username: u.Username, Bio: u.Bio, AvatarID: u.AvatarID,
			Online: s.hub.IsOnline(u.ID), LastSeen: u.LastSeenAt.Unix(),
		})
	}
	return out
}

type stateJSON struct {
	Pts  int   `json:"pts"`
	Date int64 `json:"date"`
}

func intParam(r *http.Request, name string, def, min, max int) (int, bool) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return 0, false
	}
	return n, true
}

func (s *Server) usersFor(ctx context.Context, ids map[int64]struct{}) []publicUserJSON {
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	us, err := s.store.UsersByIDs(ctx, list)
	if err != nil {
		s.log.Error("load users", "err", err)
		return []publicUserJSON{}
	}
	return s.publicUsers(us)
}

func (s *Server) chatsFor(ctx context.Context, viewer int64, ids map[int64]struct{}) []store.ChatInfo {
	if len(ids) == 0 {
		return []store.ChatInfo{}
	}
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	byViewer, err := s.store.ChatInfosForViewers(ctx, list, []int64{viewer})
	if err != nil {
		s.log.Error("load chats", "err", err)
		return []store.ChatInfo{}
	}
	if byViewer[viewer] == nil {
		return []store.ChatInfo{}
	}
	return byViewer[viewer]
}

func (s *Server) handleSearchUsers(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	q := strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("q")), "@")
	if utf8.RuneCountInString(q) < 2 || utf8.RuneCountInString(q) > 32 {
		writeError(w, http.StatusBadRequest, "invalid_query", "q must be 2-32 characters")
		return
	}
	us, err := s.store.SearchUsers(r.Context(), q, p.UserID, 20)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": s.publicUsers(us)})
}

func (s *Server) handleContacts(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	us, err := s.store.Contacts(r.Context(), p.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": s.publicUsers(us)})
}

func (s *Server) handleGetUsers(w http.ResponseWriter, r *http.Request, _ auth.Principal) {
	parts := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(parts) == 0 || len(parts) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_ids", "ids must contain 1-100 user ids")
		return
	}
	ids := make([]int64, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_ids", "ids must be integers")
			return
		}
		ids = append(ids, id)
	}
	us, err := s.store.UsersByIDs(r.Context(), ids)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": s.publicUsers(us)})
}

func (s *Server) handleDialogs(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	limit, ok := intParam(r, "limit", 50, 1, 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be 1-100")
		return
	}
	// Read the state first: any event that lands afterwards is replayed by getDifference.
	pts, err := s.store.State(r.Context(), p.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ds, err := s.store.Dialogs(r.Context(), p.UserID, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	userIDs, chatIDs := map[int64]struct{}{}, map[int64]struct{}{}
	for _, d := range ds {
		collectMessageRefs(&d.TopMessage, userIDs, chatIDs)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dialogs": ds, "users": s.usersFor(r.Context(), userIDs), "chats": s.chatsFor(r.Context(), p.UserID, chatIDs),
		"state": stateJSON{Pts: pts, Date: time.Now().Unix()},
	})
}

func parsePeer(w http.ResponseWriter, typ string, id int64) (store.Peer, bool) {
	if (typ != "user" && typ != "chat") || id <= 0 {
		writeError(w, http.StatusBadRequest, "unsupported_peer", "peer must be a user or a chat")
		return store.Peer{}, false
	}
	return store.Peer{Type: typ, ID: id}, true
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	peerID, err := strconv.ParseInt(r.URL.Query().Get("peer_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_peer", "peer_id is required")
		return
	}
	peer, ok := parsePeer(w, r.URL.Query().Get("peer_type"), peerID)
	if !ok {
		return
	}
	offset, ok1 := intParam(r, "offset_id", 0, 0, 1<<31-1)
	limit, ok2 := intParam(r, "limit", 50, 1, 100)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "invalid_param", "offset_id or limit out of range")
		return
	}
	msgs, err := s.store.History(r.Context(), p.UserID, peer, offset, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	userIDs, chatIDs := map[int64]struct{}{p.UserID: {}}, map[int64]struct{}{}
	if peer.Type == "user" {
		userIDs[peer.ID] = struct{}{}
	}
	for i := range msgs {
		collectMessageRefs(&msgs[i], userIDs, chatIDs)
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs, "users": s.usersFor(r.Context(), userIDs), "chats": s.chatsFor(r.Context(), p.UserID, chatIDs)})
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Peer     store.Peer `json:"peer"`
		Text     string     `json:"text"`
		RandomID int64      `json:"random_id"`
		Media    *struct {
			PhotoID int64 `json:"photo_id"`
		} `json:"media"`
		ReplyTo int `json:"reply_to"`
		// WebpageURL asks for the link's preview to be attached; a page without one sends plain text.
		WebpageURL string `json:"webpage_url"`
	}
	if !decode(w, r, &req) {
		return
	}
	peer, ok := parsePeer(w, req.Peer.Type, req.Peer.ID)
	if !ok {
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		req.Text = ""
	}
	var mediaID int64
	if req.Media != nil {
		if req.Media.PhotoID <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_media", "media.photo_id must be a positive integer")
			return
		}
		mediaID = req.Media.PhotoID
	}
	if utf8.RuneCountInString(req.Text) > maxMessageRunes || (req.Text == "" && mediaID == 0) {
		writeError(w, http.StatusBadRequest, "invalid_text", "text must be 1-4096 characters (a photo may have an empty caption of up to 1024)")
		return
	}
	if req.RandomID == 0 {
		writeError(w, http.StatusBadRequest, "invalid_random_id", "random_id is required")
		return
	}
	x := store.SendExtras{ReplyBox: req.ReplyTo}
	if req.WebpageURL != "" && mediaID == 0 {
		page, err := s.preview(r.Context(), p.UserID, req.WebpageURL)
		if err != nil && !errors.Is(err, errNoPreview) {
			s.fail(w, r, err)
			return
		}
		x.Webpage = page
	}
	var ds []store.Delivery
	var dup bool
	var err error
	if peer.Type == "user" {
		ds, dup, err = s.store.SendPrivate(r.Context(), p.UserID, peer.ID, req.RandomID, req.Text, mediaID, x)
	} else {
		ds, dup, err = s.store.SendGroup(r.Context(), p.UserID, peer.ID, req.RandomID, req.Text, mediaID, x)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !dup {
		s.publish(r.Context(), ds, p.UserID, p.SessionID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": ds[0].Event.Message, "pts": ds[0].Event.Pts, "duplicate": dup})
}

func (s *Server) handleRead(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Peer  store.Peer `json:"peer"`
		MaxID int        `json:"max_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	peer, ok := parsePeer(w, req.Peer.Type, req.Peer.ID)
	if !ok {
		return
	}
	if req.MaxID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_max_id", "max_id must be positive")
		return
	}
	ds, err := s.store.MarkRead(r.Context(), p.UserID, peer, req.MaxID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	pts, err := s.store.State(r.Context(), p.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pts": pts, "advanced": len(ds) > 0})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	pts, err := s.store.State(r.Context(), p.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stateJSON{Pts: pts, Date: time.Now().Unix()})
}

func (s *Server) handleDifference(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	from, ok1 := intParam(r, "pts", 0, 0, 1<<31-1)
	limit, ok2 := intParam(r, "limit", 200, 1, 500)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "invalid_param", "pts or limit out of range")
		return
	}
	events, more, err := s.store.Difference(r.Context(), p.UserID, from, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	statePts := from
	if len(events) > 0 {
		statePts = events[len(events)-1].Pts
	}
	if !more {
		if statePts, err = s.store.State(r.Context(), p.UserID); err != nil {
			s.fail(w, r, err)
			return
		}
		if statePts < from {
			statePts = from
		}
	}
	userIDs, chatIDs := map[int64]struct{}{}, map[int64]struct{}{}
	for _, e := range events {
		collectEventRefs(e, userIDs, chatIDs)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": events, "users": s.usersFor(r.Context(), userIDs), "chats": s.chatsFor(r.Context(), p.UserID, chatIDs),
		"has_more": more, "state": stateJSON{Pts: statePts, Date: time.Now().Unix()},
	})
}

// collectMessageRefs records the users and groups a message refers to, so responses can include their objects.
func collectMessageRefs(m *store.Message, users, chats map[int64]struct{}) {
	users[m.FromID] = struct{}{}
	if m.Peer.Type == "user" {
		users[m.Peer.ID] = struct{}{}
	} else {
		chats[m.Peer.ID] = struct{}{}
	}
	if m.Forward != nil && m.Forward.FromID != 0 {
		users[m.Forward.FromID] = struct{}{}
	}
	if m.Service != nil {
		for _, id := range m.Service.UserIDs {
			users[id] = struct{}{}
		}
		if m.Service.UserID != 0 {
			users[m.Service.UserID] = struct{}{}
		}
	}
}

func collectEventRefs(e store.Event, users, chats map[int64]struct{}) {
	if e.Message != nil {
		collectMessageRefs(e.Message, users, chats)
	}
	if e.Peer != nil {
		if e.Peer.Type == "user" {
			users[e.Peer.ID] = struct{}{}
		} else {
			chats[e.Peer.ID] = struct{}{}
		}
	}
}
