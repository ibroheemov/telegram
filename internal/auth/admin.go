package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// AdminEmail is the account the admin password signs in to. The .local domain never receives mail.
const AdminEmail = "admin@jamgram.local"

const (
	adminMaxFailures = 5
	adminLockout     = 15 * time.Minute
	adminPasswordLen = 16
	// No 0/O, 1/l/I: the password is read from a log and typed on a phone.
	adminAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var (
	ErrInvalidPassword = errors.New("invalid admin password")
	ErrAdminDisabled   = errors.New("admin sign-in is not set up")
)

// adminGuard locks admin sign-in after repeated wrong passwords, for everyone, so the password cannot be guessed.
type adminGuard struct {
	mu          sync.Mutex
	failures    int
	lockedUntil time.Time
}

// NewAdminPassword returns a random password and its bcrypt hash.
func NewAdminPassword() (password string, hash []byte, err error) {
	b := make([]byte, adminPasswordLen)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(adminAlphabet))))
		if err != nil {
			return "", nil, err
		}
		b[i] = adminAlphabet[n.Int64()]
	}
	password = string(b)
	hash, err = HashAdminPassword(password)
	return password, hash, err
}

func HashAdminPassword(password string) ([]byte, error) {
	return bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
}

// AdminSignIn signs in to the admin account with the admin password and starts a session.
func (s *Service) AdminSignIn(ctx context.Context, password, device string) (SignInResult, error) {
	var res SignInResult
	if len(s.opts.AdminPasswordHash) == 0 {
		return res, ErrAdminDisabled
	}
	s.admin.mu.Lock()
	if s.now().Before(s.admin.lockedUntil) {
		s.admin.mu.Unlock()
		return res, ErrTooManyAttempts
	}
	s.admin.mu.Unlock()

	if bcrypt.CompareHashAndPassword(s.opts.AdminPasswordHash, []byte(password)) != nil {
		s.admin.mu.Lock()
		s.admin.failures++
		if s.admin.failures >= adminMaxFailures {
			s.admin.failures = 0
			s.admin.lockedUntil = s.now().Add(adminLockout)
		}
		s.admin.mu.Unlock()
		return res, ErrInvalidPassword
	}
	s.admin.mu.Lock()
	s.admin.failures = 0
	s.admin.mu.Unlock()

	user, isNew, err := s.store.UpsertUserByEmail(ctx, AdminEmail)
	if err != nil {
		return res, err
	}
	tokens, err := s.newSession(ctx, user.ID, device)
	if err != nil {
		return res, err
	}
	return SignInResult{User: user, IsNew: isNew, Tokens: tokens}, nil
}
