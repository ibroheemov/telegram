package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

const typingMinInterval = time.Second

func (s *Server) handleTyping(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Peer   store.Peer `json:"peer"`
		Action string     `json:"action"`
	}
	if !decode(w, r, &req) {
		return
	}
	peer, ok := parsePeer(w, req.Peer.Type, req.Peer.ID)
	if !ok {
		return
	}
	if req.Action != "typing" && req.Action != "cancel" {
		writeError(w, http.StatusBadRequest, "invalid_action", "action must be typing or cancel")
		return
	}
	recipients, err := s.store.TypingRecipients(r.Context(), p.UserID, peer)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Action == "typing" && !s.allowTyping(p.UserID, peer) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	for _, uid := range recipients {
		evPeer := peer
		if peer.Type == "user" {
			evPeer = store.Peer{Type: "user", ID: p.UserID}
		}
		payload, _ := json.Marshal(map[string]any{"type": "typing", "peer": evPeer, "user_id": p.UserID, "action": req.Action})
		s.hub.Publish(uid, payload, "")
	}
	w.WriteHeader(http.StatusNoContent)
}

// allowTyping drops "typing" pings that repeat faster than once a second per user and chat.
func (s *Server) allowTyping(userID int64, peer store.Peer) bool {
	key := strconv.FormatInt(userID, 10) + ":" + peer.Type + ":" + strconv.FormatInt(peer.ID, 10)
	now := time.Now()
	s.typingMu.Lock()
	defer s.typingMu.Unlock()
	if last, ok := s.typingLast[key]; ok && now.Sub(last) < typingMinInterval {
		return false
	}
	if len(s.typingLast) > 10000 {
		for k, t := range s.typingLast {
			if now.Sub(t) > time.Minute {
				delete(s.typingLast, k)
			}
		}
	}
	s.typingLast[key] = now
	return true
}

func (s *Server) handlePresence(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Online bool `json:"online"`
	}
	if !decode(w, r, &req) {
		return
	}
	s.hub.SetOnline(p.UserID, p.SessionID, req.Online)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEditMessage(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a positive integer")
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if !decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		req.Text = "" // the store accepts an empty caption only on photo messages
	}
	if utf8.RuneCountInString(req.Text) > maxMessageRunes {
		writeError(w, http.StatusBadRequest, "invalid_text", "text is too long")
		return
	}
	ds, err := s.store.EditMessage(r.Context(), p.UserID, id, req.Text)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	users, chats := map[int64]struct{}{}, map[int64]struct{}{}
	collectMessageRefs(ds[0].Event.Message, users, chats)
	writeJSON(w, http.StatusOK, map[string]any{
		"message": ds[0].Event.Message, "pts": ds[0].Event.Pts,
		"users": s.usersFor(r.Context(), users), "chats": s.chatsFor(r.Context(), p.UserID, chats),
	})
}

func (s *Server) handleSetReaction(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Emoji string `json:"emoji"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Emoji == "" {
		writeError(w, http.StatusBadRequest, "invalid_reaction", "emoji is required; use DELETE to remove a reaction")
		return
	}
	s.reaction(w, r, p, req.Emoji)
}

func (s *Server) handleRemoveReaction(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	s.reaction(w, r, p, "")
}

func (s *Server) reaction(w http.ResponseWriter, r *http.Request, p auth.Principal, emoji string) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a positive integer")
		return
	}
	ds, err := s.store.SetReaction(r.Context(), p.UserID, id, emoji)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(ds) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"unchanged": true})
		return
	}
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	users, chats := map[int64]struct{}{}, map[int64]struct{}{}
	collectMessageRefs(ds[0].Event.Message, users, chats)
	writeJSON(w, http.StatusOK, map[string]any{
		"message": ds[0].Event.Message, "pts": ds[0].Event.Pts,
		"users": s.usersFor(r.Context(), users), "chats": s.chatsFor(r.Context(), p.UserID, chats),
	})
}

func (s *Server) handleDeleteMessages(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		IDs    []int `json:"ids"`
		Revoke bool  `json:"revoke"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || len(req.IDs) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_ids", "ids must contain 1-100 message ids")
		return
	}
	for _, id := range req.IDs {
		if id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_ids", "ids must be positive")
			return
		}
	}
	ds, err := s.store.DeleteMessages(r.Context(), p.UserID, req.IDs, req.Revoke)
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
	deleted := 0
	if len(ds) > 0 {
		deleted = len(ds[0].Event.Ids)
	}
	writeJSON(w, http.StatusOK, map[string]any{"pts": pts, "deleted": deleted, "advanced": len(ds) > 0})
}

func (s *Server) handleRegisterDevice(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Token    string `json:"token"`
		Platform string `json:"platform"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Token = strings.TrimSpace(req.Token)
	if len(req.Token) > 4096 || (req.Platform != "fcm") {
		writeError(w, http.StatusBadRequest, "invalid_device", "platform must be fcm and token at most 4096 characters")
		return
	}
	if err := s.store.RegisterDevice(r.Context(), p.UserID, p.SessionID, req.Platform, req.Token); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
