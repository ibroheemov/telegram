package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

// messagesResponse writes messages with the users and groups they mention.
func (s *Server) messagesResponse(w http.ResponseWriter, r *http.Request, viewer int64, msgs []store.Message, extra map[string]any) {
	userIDs, chatIDs := map[int64]struct{}{viewer: {}}, map[int64]struct{}{}
	for i := range msgs {
		collectMessageRefs(&msgs[i], userIDs, chatIDs)
	}
	out := map[string]any{"messages": msgs, "users": s.usersFor(r.Context(), userIDs), "chats": s.chatsFor(r.Context(), viewer, chatIDs)}
	for k, v := range extra {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

// eventsResponse answers with the requester's own events, as updates the client applies directly.
func (s *Server) eventsResponse(w http.ResponseWriter, r *http.Request, viewer int64, ds []store.Delivery) {
	events := []store.Event{}
	userIDs, chatIDs := map[int64]struct{}{viewer: {}}, map[int64]struct{}{}
	for _, d := range ds {
		if d.UserID == viewer {
			events = append(events, d.Event)
			collectEventRefs(d.Event, userIDs, chatIDs)
		}
	}
	pts, err := s.store.State(r.Context(), viewer)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "pts": pts,
		"users": s.usersFor(r.Context(), userIDs), "chats": s.chatsFor(r.Context(), viewer, chatIDs)})
}

func parseIDs(raw string, max int) ([]int, bool) {
	parts := strings.Split(raw, ",")
	if raw == "" || len(parts) > max {
		return nil, false
	}
	ids := make([]int, 0, len(parts))
	for _, p := range parts {
		id, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || id <= 0 {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

// GET /v1/messages/by-ids?ids=1,2 returns the caller's messages by mailbox id; unknown ids are left out.
func (s *Server) handleMessagesByIDs(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ids, ok := parseIDs(r.URL.Query().Get("ids"), 100)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_ids", "ids must contain 1-100 positive message ids")
		return
	}
	msgs, err := s.store.MessagesByIDs(r.Context(), p.UserID, ids)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.messagesResponse(w, r, p.UserID, msgs, nil)
}

// GET /v1/messages/search?q=&peer_type=&peer_id=&filter=&offset_id=&limit=
// Without a peer it searches every chat, and then q is required.
func (s *Server) handleSearchMessages(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	qs := r.URL.Query()
	q := strings.TrimSpace(qs.Get("q"))
	if utf8.RuneCountInString(q) > 256 {
		writeError(w, http.StatusBadRequest, "invalid_query", "q is limited to 256 characters")
		return
	}
	var peer *store.Peer
	if qs.Get("peer_type") != "" {
		id, err := strconv.ParseInt(qs.Get("peer_id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_peer", "peer_id must be an integer")
			return
		}
		pp, ok := parsePeer(w, qs.Get("peer_type"), id)
		if !ok {
			return
		}
		peer = &pp
	}
	filter := qs.Get("filter")
	if peer == nil && q == "" {
		writeError(w, http.StatusBadRequest, "invalid_query", "q is required when searching all chats")
		return
	}
	offset, ok1 := intParam(r, "offset_id", 0, 0, 1<<31-1)
	limit, ok2 := intParam(r, "limit", 50, 1, 100)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "invalid_param", "offset_id or limit out of range")
		return
	}
	msgs, total, err := s.store.Search(r.Context(), p.UserID, peer, q, filter, offset, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.messagesResponse(w, r, p.UserID, msgs, map[string]any{"count": total})
}

// POST /v1/messages/forward {from_peer?, ids, random_ids, to_peer, drop_author}
func (s *Server) handleForward(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		FromPeer   *store.Peer `json:"from_peer"` // optional: mailbox ids are unique per user
		IDs        []int       `json:"ids"`
		RandomIDs  []int64     `json:"random_ids"`
		ToPeer     store.Peer  `json:"to_peer"`
		DropAuthor bool        `json:"drop_author"`
	}
	if !decode(w, r, &req) {
		return
	}
	var from *store.Peer
	if req.FromPeer != nil {
		f, ok := parsePeer(w, req.FromPeer.Type, req.FromPeer.ID)
		if !ok {
			return
		}
		from = &f
	}
	to, ok := parsePeer(w, req.ToPeer.Type, req.ToPeer.ID)
	if !ok {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 100 || len(req.IDs) != len(req.RandomIDs) {
		writeError(w, http.StatusBadRequest, "invalid_ids", "ids and random_ids must have the same 1-100 entries")
		return
	}
	for i := range req.IDs {
		if req.IDs[i] <= 0 || req.RandomIDs[i] == 0 {
			writeError(w, http.StatusBadRequest, "invalid_ids", "ids must be positive and random_ids non-zero")
			return
		}
	}
	publish, own, err := s.store.ForwardMessages(r.Context(), p.UserID, from, req.IDs, req.RandomIDs, to, req.DropAuthor)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.publish(r.Context(), publish, p.UserID, p.SessionID)
	results := make([]map[string]any, 0, len(own))
	msgs := make([]store.Message, 0, len(own))
	for i, d := range own {
		results = append(results, map[string]any{"message": d.Event.Message, "pts": d.Event.Pts, "random_id": req.RandomIDs[i]})
		msgs = append(msgs, *d.Event.Message)
	}
	userIDs, chatIDs := map[int64]struct{}{p.UserID: {}}, map[int64]struct{}{}
	for i := range msgs {
		collectMessageRefs(&msgs[i], userIDs, chatIDs)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "users": s.usersFor(r.Context(), userIDs), "chats": s.chatsFor(r.Context(), p.UserID, chatIDs)})
}

// POST /v1/messages/delete-history {peer, max_id, revoke}: max_id 0 clears everything.
func (s *Server) handleDeleteHistory(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Peer   store.Peer `json:"peer"`
		MaxID  int        `json:"max_id"`
		Revoke bool       `json:"revoke"`
	}
	if !decode(w, r, &req) {
		return
	}
	peer, ok := parsePeer(w, req.Peer.Type, req.Peer.ID)
	if !ok {
		return
	}
	if req.MaxID < 0 {
		writeError(w, http.StatusBadRequest, "invalid_max_id", "max_id must not be negative")
		return
	}
	ds, err := s.store.DeleteHistory(r.Context(), p.UserID, peer, req.MaxID, req.Revoke)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	s.eventsResponse(w, r, p.UserID, ds)
}

// POST /v1/messages/pin {peer, id, unpin}
func (s *Server) handlePin(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Peer  store.Peer `json:"peer"`
		ID    int        `json:"id"`
		Unpin bool       `json:"unpin"`
	}
	if !decode(w, r, &req) {
		return
	}
	peer, ok := parsePeer(w, req.Peer.Type, req.Peer.ID)
	if !ok {
		return
	}
	if req.ID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be positive")
		return
	}
	ds, err := s.store.SetPinned(r.Context(), p.UserID, peer, req.ID, !req.Unpin)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	s.eventsResponse(w, r, p.UserID, ds)
}

// POST /v1/messages/unpin-all {peer}
func (s *Server) handleUnpinAll(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Peer store.Peer `json:"peer"`
	}
	if !decode(w, r, &req) {
		return
	}
	peer, ok := parsePeer(w, req.Peer.Type, req.Peer.ID)
	if !ok {
		return
	}
	ds, err := s.store.UnpinAll(r.Context(), p.UserID, peer)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	s.eventsResponse(w, r, p.UserID, ds)
}
