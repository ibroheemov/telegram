package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/linkpreview"
	"github.com/ibroheemov/jamgram-server/internal/push"
	"github.com/ibroheemov/jamgram-server/internal/realtime"
	"github.com/ibroheemov/jamgram-server/internal/storage"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

type Server struct {
	auth      *auth.Service
	store     *store.Store
	hub       *realtime.Hub
	pusher    push.Sender
	media     storage.Store
	maxUpload int64
	turn      TURNConfig
	log       *slog.Logger
	codeT     time.Duration

	previews *linkpreview.Fetcher

	typingMu   sync.Mutex
	typingLast map[string]time.Time
}

// withDeadlines gives ordinary API calls 30 seconds to be read and answered, media transfers 30 minutes (large
// uploads and Range downloads on slow links), and leaves the WebSocket without a deadline.
func withDeadlines(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d := 30 * time.Second
		switch {
		case r.URL.Path == "/v1/ws":
			d = 0
		case strings.HasPrefix(r.URL.Path, "/v1/media/"):
			d = 30 * time.Minute
		}
		if d > 0 {
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(d))
			_ = rc.SetWriteDeadline(time.Now().Add(d))
		}
		next.ServeHTTP(w, r)
	})
}

func New(a *auth.Service, st *store.Store, hub *realtime.Hub, pusher push.Sender, media storage.Store, maxUpload int64, log *slog.Logger, codeTTL time.Duration, opts ...Option) http.Handler {
	s := &Server{auth: a, store: st, hub: hub, pusher: pusher, media: media, maxUpload: maxUpload, log: log, codeT: codeTTL, typingLast: map[string]time.Time{},
		previews: linkpreview.New(5 * time.Second)}
	for _, o := range opts {
		o(s)
	}
	hub.OnPresenceChange = s.onPresenceChange
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/auth/send-code", s.handleSendCode)
	mux.HandleFunc("POST /v1/auth/sign-in", s.handleSignIn)
	mux.HandleFunc("POST /v1/auth/admin-sign-in", s.handleAdminSignIn)
	mux.HandleFunc("POST /v1/auth/refresh", s.handleRefresh)
	mux.HandleFunc("POST /v1/auth/logout", s.authed(s.handleLogout))
	mux.HandleFunc("GET /v1/me", s.authed(s.handleGetMe))
	mux.HandleFunc("PATCH /v1/me", s.authed(s.handlePatchMe))
	mux.HandleFunc("GET /v1/username/check", s.authed(s.handleCheckUsername))
	mux.HandleFunc("PUT /v1/me/avatar", s.authed(s.handleSetMyAvatar))
	mux.HandleFunc("DELETE /v1/me/avatar", s.authed(s.handleRemoveMyAvatar))
	mux.HandleFunc("PUT /v1/groups/{id}/avatar", s.authed(s.handleSetGroupAvatar))
	mux.HandleFunc("DELETE /v1/groups/{id}/avatar", s.authed(s.handleRemoveGroupAvatar))
	mux.HandleFunc("GET /v1/users/search", s.authed(s.handleSearchUsers))
	mux.HandleFunc("GET /v1/users", s.authed(s.handleGetUsers))
	mux.HandleFunc("GET /v1/contacts", s.authed(s.handleContacts))
	mux.HandleFunc("GET /v1/dialogs", s.authed(s.handleDialogs))
	mux.HandleFunc("GET /v1/messages", s.authed(s.handleHistory))
	mux.HandleFunc("POST /v1/messages", s.authed(s.handleSendMessage))
	mux.HandleFunc("POST /v1/messages/read", s.authed(s.handleRead))
	mux.HandleFunc("PATCH /v1/messages/{id}", s.authed(s.handleEditMessage))
	mux.HandleFunc("PUT /v1/messages/{id}/reaction", s.authed(s.handleSetReaction))
	mux.HandleFunc("DELETE /v1/messages/{id}/reaction", s.authed(s.handleRemoveReaction))
	mux.HandleFunc("POST /v1/messages/delete", s.authed(s.handleDeleteMessages))
	mux.HandleFunc("GET /v1/link-preview", s.authed(s.handleLinkPreview))
	mux.HandleFunc("GET /v1/messages/by-ids", s.authed(s.handleMessagesByIDs))
	mux.HandleFunc("GET /v1/messages/search", s.authed(s.handleSearchMessages))
	mux.HandleFunc("POST /v1/messages/forward", s.authed(s.handleForward))
	mux.HandleFunc("POST /v1/messages/delete-history", s.authed(s.handleDeleteHistory))
	mux.HandleFunc("POST /v1/messages/pin", s.authed(s.handlePin))
	mux.HandleFunc("POST /v1/messages/unpin-all", s.authed(s.handleUnpinAll))
	mux.HandleFunc("POST /v1/media/photos", s.authed(s.handleUploadPhoto))
	mux.HandleFunc("POST /v1/media/files", s.authed(s.handleUploadFile))
	mux.HandleFunc("GET /v1/media/{id}/thumb", s.authed(s.handleGetThumb))
	mux.HandleFunc("GET /v1/media/{id}", s.authed(s.handleGetMedia))
	mux.HandleFunc("GET /v1/calls/config", s.authed(s.handleCallConfig))
	mux.HandleFunc("POST /v1/calls", s.authed(s.handleCreateCall))
	mux.HandleFunc("GET /v1/calls/{id}", s.authed(s.handleGetCall))
	mux.HandleFunc("POST /v1/calls/{id}/received", s.authed(s.handleReceivedCall))
	mux.HandleFunc("POST /v1/calls/{id}/accept", s.authed(s.handleAcceptCall))
	mux.HandleFunc("POST /v1/calls/{id}/confirm", s.authed(s.handleConfirmCall))
	mux.HandleFunc("POST /v1/calls/{id}/signal", s.authed(s.handleCallSignal))
	mux.HandleFunc("POST /v1/calls/{id}/discard", s.authed(s.handleDiscardCall))
	mux.HandleFunc("POST /v1/typing", s.authed(s.handleTyping))
	mux.HandleFunc("POST /v1/presence", s.authed(s.handlePresence))
	mux.HandleFunc("POST /v1/devices", s.authed(s.handleRegisterDevice))
	mux.HandleFunc("GET /v1/updates/state", s.authed(s.handleState))
	mux.HandleFunc("GET /v1/updates/difference", s.authed(s.handleDifference))
	mux.HandleFunc("GET /v1/chats", s.authed(s.handleGetChats))
	mux.HandleFunc("POST /v1/groups", s.authed(s.handleCreateGroup))
	mux.HandleFunc("GET /v1/groups/{id}", s.authed(s.handleGetGroup))
	mux.HandleFunc("PATCH /v1/groups/{id}", s.authed(s.handleRenameGroup))
	mux.HandleFunc("POST /v1/groups/{id}/members", s.authed(s.handleAddMember))
	mux.HandleFunc("DELETE /v1/groups/{id}/members/{user_id}", s.authed(s.handleRemoveMember))
	mux.HandleFunc("GET /v1/ws", s.handleWS)
	return withDeadlines(s.recoverer(s.logRequests(mux)))
}

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var e apiError
	e.Error.Code = code
	e.Error.Message = msg
	writeJSON(w, status, e)
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "malformed JSON body")
		return false
	}
	return true
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidEmail):
		writeError(w, http.StatusBadRequest, "invalid_email", "email address is not valid")
	case errors.Is(err, auth.ErrInvalidPassword):
		writeError(w, http.StatusUnauthorized, "invalid_password", "the admin password is wrong")
	case errors.Is(err, auth.ErrAdminDisabled):
		writeError(w, http.StatusNotFound, "admin_disabled", "admin sign-in is not set up on this server")
	case errors.Is(err, auth.ErrInvalidCode):
		writeError(w, http.StatusBadRequest, "invalid_code", "code is invalid or expired")
	case errors.Is(err, auth.ErrTooManyRequests):
		writeError(w, http.StatusTooManyRequests, "too_many_requests", "too many codes requested, try again later")
	case errors.Is(err, auth.ErrTooManyAttempts):
		writeError(w, http.StatusTooManyRequests, "too_many_attempts", "too many wrong codes, request a new code")
	case errors.Is(err, auth.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired credentials")
	case errors.Is(err, store.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "user_not_found", "user does not exist")
	case errors.Is(err, store.ErrSelfMessage):
		writeError(w, http.StatusBadRequest, "cannot_message_self", "you cannot message yourself")
	case errors.Is(err, store.ErrCallNotFound):
		writeError(w, http.StatusNotFound, "call_not_found", "call does not exist")
	case errors.Is(err, store.ErrCallState):
		writeError(w, http.StatusConflict, "call_state", "the call is not in a state that allows this")
	case errors.Is(err, store.ErrInvalidReaction):
		writeError(w, http.StatusBadRequest, "invalid_reaction", "that reaction is not available")
	case errors.Is(err, store.ErrMediaNotFound):
		writeError(w, http.StatusNotFound, "media_not_found", "media does not exist")
	case errors.Is(err, store.ErrEmptyMessage), errors.Is(err, store.ErrTextTooLong):
		writeError(w, http.StatusBadRequest, "invalid_text", "a message needs text or a photo; text is limited to 4096 characters, captions to 1024")
	case errors.Is(err, store.ErrInvalidForward):
		writeError(w, http.StatusBadRequest, "invalid_forward", "service messages cannot be forwarded, and ids must match random_ids")
	case errors.Is(err, store.ErrInvalidFilter):
		writeError(w, http.StatusBadRequest, "invalid_filter", "unknown search filter")
	case errors.Is(err, store.ErrMessageNotFound):
		writeError(w, http.StatusNotFound, "message_not_found", "message does not exist")
	case errors.Is(err, store.ErrNotModified):
		writeError(w, http.StatusBadRequest, "message_not_modified", "the text is unchanged")
	case errors.Is(err, store.ErrDeviceInvalid):
		writeError(w, http.StatusBadRequest, "invalid_device", "token and platform are required")
	case errors.Is(err, store.ErrChatNotFound):
		writeError(w, http.StatusNotFound, "chat_not_found", "chat does not exist")
	case errors.Is(err, store.ErrNotMember):
		writeError(w, http.StatusForbidden, "not_a_member", "you are not a member of this chat")
	case errors.Is(err, store.ErrForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "you are not allowed to do that")
	case errors.Is(err, store.ErrAlreadyMember):
		writeError(w, http.StatusConflict, "already_member", "user is already a member")
	case errors.Is(err, store.ErrGroupFull):
		writeError(w, http.StatusConflict, "group_full", "group has reached its size limit")
	case errors.Is(err, store.ErrTooFewUsers):
		writeError(w, http.StatusBadRequest, "too_few_users", "a group needs at least one other member")
	case errors.Is(err, store.ErrUsernameTaken):
		writeError(w, http.StatusConflict, "username_taken", "username is already taken")
	default:
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func (s *Server) authed(h func(http.ResponseWriter, *http.Request, auth.Principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
			return
		}
		p, err := s.auth.Authenticate(r.Context(), token)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		h(w, r, p)
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.log.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur", time.Since(start).String())
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "path", r.URL.Path, "panic", rec)
				writeError(w, http.StatusInternalServerError, "internal", "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
