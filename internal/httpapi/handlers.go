package httpapi

import (
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{4,31}$`)

type userJSON struct {
	ID        int64  `json:"id"`
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
	Bio       string `json:"bio"`
	AvatarID  int64  `json:"avatar_id,omitempty"`
}

func toUserJSON(u store.User) userJSON {
	return userJSON{ID: u.ID, Email: u.Email, FirstName: u.FirstName, LastName: u.LastName, Username: u.Username, Bio: u.Bio, AvatarID: u.AvatarID}
}

type tokensJSON struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func toTokensJSON(t auth.Tokens) tokensJSON {
	return tokensJSON{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, ExpiresIn: t.ExpiresIn}
}

func (s *Server) handleSendCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &req) {
		return
	}
	if err := s.auth.SendCode(r.Context(), req.Email); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"code_length": auth.CodeLength, "expires_in": int(s.codeT.Seconds())})
}

func (s *Server) handleSignIn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email  string `json:"email"`
		Code   string `json:"code"`
		Device string `json:"device"`
	}
	if !decode(w, r, &req) {
		return
	}
	if utf8.RuneCountInString(req.Device) > 100 {
		writeError(w, http.StatusBadRequest, "bad_request", "device is too long")
		return
	}
	res, err := s.auth.SignIn(r.Context(), req.Email, req.Code, req.Device)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		User  userJSON `json:"user"`
		IsNew bool     `json:"is_new"`
		tokensJSON
	}{toUserJSON(res.User), res.IsNew, toTokensJSON(res.Tokens)})
}

// handleAdminSignIn signs in to the admin account with the admin password.
func (s *Server) handleAdminSignIn(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Device   string `json:"device"`
	}
	if !decode(w, r, &req) {
		return
	}
	if utf8.RuneCountInString(req.Device) > 100 || len(req.Password) > 200 {
		writeError(w, http.StatusBadRequest, "bad_request", "password or device is too long")
		return
	}
	res, err := s.auth.AdminSignIn(r.Context(), req.Password, req.Device)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		User  userJSON `json:"user"`
		IsNew bool     `json:"is_new"`
		tokensJSON
	}{toUserJSON(res.User), res.IsNew, toTokensJSON(res.Tokens)})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !decode(w, r, &req) {
		return
	}
	t, err := s.auth.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toTokensJSON(t))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if err := s.auth.Logout(r.Context(), p); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.RemoveSessionDevices(r.Context(), p.SessionID); err != nil {
		s.log.Error("remove devices on logout", "err", err)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	u, err := s.store.GetUser(r.Context(), p.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUserJSON(u))
}

// handleCheckUsername says whether a username can be chosen, so clients can tell people before they save it.
func (s *Server) handleCheckUsername(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	name := strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("username")), "@")
	if !usernameRe.MatchString(name) {
		writeError(w, http.StatusBadRequest, "invalid_username", "username must be 5-32 letters, digits or underscores and start with a letter")
		return
	}
	taken, err := s.store.UsernameTaken(r.Context(), name, p.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if taken {
		s.fail(w, r, store.ErrUsernameTaken)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"available": true})
}

func (s *Server) handlePatchMe(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		FirstName *string `json:"first_name"`
		LastName  *string `json:"last_name"`
		Username  *string `json:"username"`
		Bio       *string `json:"bio"`
	}
	if !decode(w, r, &req) {
		return
	}
	upd := store.ProfileUpdate{FirstName: req.FirstName, LastName: req.LastName, Username: req.Username, Bio: req.Bio}
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"first_name", upd.FirstName, 64}, {"last_name", upd.LastName, 64}, {"bio", upd.Bio, 140}} {
		if f.v == nil {
			continue
		}
		*f.v = strings.TrimSpace(*f.v)
		if utf8.RuneCountInString(*f.v) > f.max {
			writeError(w, http.StatusBadRequest, "invalid_"+f.name, f.name+" is too long")
			return
		}
	}
	if upd.FirstName != nil && *upd.FirstName == "" {
		writeError(w, http.StatusBadRequest, "invalid_first_name", "first_name cannot be empty")
		return
	}
	if upd.Username != nil {
		*upd.Username = strings.TrimSpace(*upd.Username)
		if *upd.Username != "" && !usernameRe.MatchString(*upd.Username) {
			writeError(w, http.StatusBadRequest, "invalid_username", "username must be 5-32 letters, digits or underscores and start with a letter")
			return
		}
	}
	u, err := s.store.UpdateProfile(r.Context(), p.UserID, upd)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUserJSON(u))
}
