package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"net/mail"
	"strings"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/store"
)

const (
	CodeLength        = 5
	maxSendsPerHour   = 5
	maxVerifyAttempts = 5
)

var (
	ErrInvalidEmail    = errors.New("invalid email")
	ErrTooManyRequests = errors.New("too many code requests")
	ErrInvalidCode     = errors.New("invalid or expired code")
	ErrTooManyAttempts = errors.New("too many attempts")
	ErrUnauthorized    = errors.New("unauthorized")
)

type Options struct {
	Secret       []byte
	AccessTTL    time.Duration
	RefreshTTL   time.Duration
	CodeTTL      time.Duration
	DevFixedCode string
	// AdminPasswordHash (bcrypt) enables sign-in to the admin account with a password; empty turns it off.
	AdminPasswordHash []byte
}

type Service struct {
	store  *store.Store
	mailer Mailer
	opts   Options
	now    func() time.Time
	admin  adminGuard
}

func NewService(st *store.Store, m Mailer, opts Options) *Service {
	return &Service{store: st, mailer: m, opts: opts, now: time.Now}
}

type Principal struct {
	UserID    int64
	SessionID string
}

type Tokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int
}

type SignInResult struct {
	User   store.User
	IsNew  bool
	Tokens Tokens
}

func NormalizeEmail(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 254 {
		return "", ErrInvalidEmail
	}
	addr, err := mail.ParseAddress(raw)
	if err != nil || addr.Name != "" || addr.Address != raw {
		return "", ErrInvalidEmail
	}
	return strings.ToLower(addr.Address), nil
}

func (s *Service) hashCode(email, code string) []byte {
	m := hmac.New(sha256.New, s.opts.Secret)
	m.Write([]byte(email + "|" + code))
	return m.Sum(nil)
}

func (s *Service) generateCode() (string, error) {
	if s.opts.DevFixedCode != "" {
		return s.opts.DevFixedCode, nil
	}
	max := new(big.Int).Exp(big.NewInt(10), big.NewInt(CodeLength), nil)
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", CodeLength, n), nil
}

func (s *Service) SendCode(ctx context.Context, rawEmail string) error {
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return err
	}
	n, err := s.store.CountCodesSince(ctx, email, s.now().Add(-time.Hour))
	if err != nil {
		return err
	}
	if n >= maxSendsPerHour {
		return ErrTooManyRequests
	}
	code, err := s.generateCode()
	if err != nil {
		return err
	}
	if err := s.store.CreateEmailCode(ctx, email, s.hashCode(email, code), s.now().Add(s.opts.CodeTTL)); err != nil {
		return err
	}
	return s.mailer.SendCode(ctx, email, code)
}

func (s *Service) SignIn(ctx context.Context, rawEmail, code, device string) (SignInResult, error) {
	var res SignInResult
	email, err := NormalizeEmail(rawEmail)
	if err != nil {
		return res, err
	}
	stored, err := s.store.LatestActiveCode(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return res, ErrInvalidCode
	}
	if err != nil {
		return res, err
	}
	if stored.Attempts >= maxVerifyAttempts {
		return res, ErrTooManyAttempts
	}
	if !hmac.Equal(stored.CodeHash, s.hashCode(email, strings.TrimSpace(code))) {
		if err := s.store.IncrementCodeAttempts(ctx, stored.ID); err != nil {
			return res, err
		}
		return res, ErrInvalidCode
	}
	ok, err := s.store.ConsumeCode(ctx, stored.ID)
	if err != nil {
		return res, err
	}
	if !ok {
		return res, ErrInvalidCode
	}
	user, isNew, err := s.store.UpsertUserByEmail(ctx, email)
	if err != nil {
		return res, err
	}
	tokens, err := s.newSession(ctx, user.ID, device)
	if err != nil {
		return res, err
	}
	return SignInResult{User: user, IsNew: isNew, Tokens: tokens}, nil
}

func (s *Service) newSession(ctx context.Context, userID int64, device string) (Tokens, error) {
	sid, err := newUUID()
	if err != nil {
		return Tokens{}, err
	}
	refresh, hash, err := newRefreshToken()
	if err != nil {
		return Tokens{}, err
	}
	if err := s.store.CreateSession(ctx, sid, userID, hash, device, s.now().Add(s.opts.RefreshTTL)); err != nil {
		return Tokens{}, err
	}
	access, err := s.signAccess(userID, sid)
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{AccessToken: access, RefreshToken: refresh, ExpiresIn: s.expiresIn()}, nil
}

// Refresh rotates the refresh token; the old one stops working immediately.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	newRefresh, newHash, err := newRefreshToken()
	if err != nil {
		return Tokens{}, err
	}
	sess, err := s.store.RotateRefresh(ctx, hashRefresh(refreshToken), newHash, s.now().Add(s.opts.RefreshTTL))
	if errors.Is(err, store.ErrNotFound) {
		return Tokens{}, ErrUnauthorized
	}
	if err != nil {
		return Tokens{}, err
	}
	access, err := s.signAccess(sess.UserID, sess.ID)
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{AccessToken: access, RefreshToken: newRefresh, ExpiresIn: s.expiresIn()}, nil
}

func (s *Service) Logout(ctx context.Context, p Principal) error {
	return s.store.RevokeSession(ctx, p.SessionID, p.UserID)
}

func (s *Service) Authenticate(ctx context.Context, accessToken string) (Principal, error) {
	p, err := s.parseAccess(accessToken)
	if err != nil {
		return p, err
	}
	active, err := s.store.SessionActive(ctx, p.SessionID, p.UserID)
	if err != nil {
		return p, err
	}
	if !active {
		return p, ErrUnauthorized
	}
	return p, nil
}
