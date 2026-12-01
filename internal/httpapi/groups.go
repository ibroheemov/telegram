package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

const maxTitleRunes = 128

func validTitle(w http.ResponseWriter, raw string) (string, bool) {
	title := strings.TrimSpace(raw)
	if title == "" || utf8.RuneCountInString(title) > maxTitleRunes {
		writeError(w, http.StatusBadRequest, "invalid_title", "title must be 1-128 characters")
		return "", false
	}
	return title, true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", name+" must be a positive integer")
		return 0, false
	}
	return id, true
}

// respondGroupChange publishes a group change and answers the requester with their own view of it.
func (s *Server) respondGroupChange(w http.ResponseWriter, r *http.Request, p auth.Principal, chatID int64, ds []store.Delivery) {
	s.publish(r.Context(), ds, p.UserID, p.SessionID)
	chats := s.chatsFor(r.Context(), p.UserID, map[int64]struct{}{chatID: {}})
	userIDs, chatIDs := map[int64]struct{}{}, map[int64]struct{}{}
	collectMessageRefs(ds[0].Event.Message, userIDs, chatIDs)
	resp := map[string]any{"message": ds[0].Event.Message, "pts": ds[0].Event.Pts, "users": s.usersFor(r.Context(), userIDs)}
	if len(chats) == 1 {
		resp["chat"] = chats[0]
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		Title   string  `json:"title"`
		UserIDs []int64 `json:"user_ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, ok := validTitle(w, req.Title)
	if !ok {
		return
	}
	chatID, ds, err := s.store.CreateGroup(r.Context(), p.UserID, title, req.UserIDs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.respondGroupChange(w, r, p, chatID, ds)
}

func (s *Server) handleRenameGroup(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	chatID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if !decode(w, r, &req) {
		return
	}
	title, ok := validTitle(w, req.Title)
	if !ok {
		return
	}
	ds, err := s.store.RenameGroup(r.Context(), p.UserID, chatID, title)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.respondGroupChange(w, r, p, chatID, ds)
}

// avatarRequest reads {"photo_id": n}; a missing or zero id means "remove the photo".
func avatarRequest(w http.ResponseWriter, r *http.Request, remove bool) (int64, bool) {
	if remove {
		return 0, true
	}
	var req struct {
		PhotoID int64 `json:"photo_id"`
	}
	if !decode(w, r, &req) {
		return 0, false
	}
	if req.PhotoID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_media", "photo_id must be a positive integer")
		return 0, false
	}
	return req.PhotoID, true
}

func (s *Server) handleSetGroupAvatar(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	s.groupAvatar(w, r, p, false)
}

func (s *Server) handleRemoveGroupAvatar(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	s.groupAvatar(w, r, p, true)
}

func (s *Server) groupAvatar(w http.ResponseWriter, r *http.Request, p auth.Principal, remove bool) {
	chatID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	mediaID, ok := avatarRequest(w, r, remove)
	if !ok {
		return
	}
	ds, err := s.store.SetGroupAvatar(r.Context(), p.UserID, chatID, mediaID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.respondGroupChange(w, r, p, chatID, ds)
}

func (s *Server) handleAddMember(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	chatID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		UserID int64 `json:"user_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.UserID <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", "user_id must be a positive integer")
		return
	}
	ds, err := s.store.AddGroupMember(r.Context(), p.UserID, chatID, req.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.respondGroupChange(w, r, p, chatID, ds)
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	chatID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	userID, ok := pathID(w, r, "user_id")
	if !ok {
		return
	}
	ds, err := s.store.RemoveGroupMember(r.Context(), p.UserID, chatID, userID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.respondGroupChange(w, r, p, chatID, ds)
}

func (s *Server) handleGetGroup(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	chatID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	members, err := s.store.GroupMembers(r.Context(), p.UserID, chatID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	userIDs := map[int64]struct{}{}
	for _, m := range members {
		userIDs[m.UserID] = struct{}{}
	}
	chats := s.chatsFor(r.Context(), p.UserID, map[int64]struct{}{chatID: {}})
	resp := map[string]any{"members": members, "users": s.usersFor(r.Context(), userIDs)}
	if len(chats) == 1 {
		resp["chat"] = chats[0]
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetChats(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	parts := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(parts) == 0 || len(parts) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_ids", "ids must contain 1-100 chat ids")
		return
	}
	ids := make([]int64, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_ids", "ids must be positive integers")
			return
		}
		ids = append(ids, id)
	}
	mine, err := s.store.MemberChatIDs(r.Context(), p.UserID, ids)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	set := map[int64]struct{}{}
	for _, id := range mine {
		set[id] = struct{}{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"chats": s.chatsFor(r.Context(), p.UserID, set)})
}
