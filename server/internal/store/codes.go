package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type EmailCode struct {
	ID       int64
	CodeHash []byte
	Attempts int
}

func (s *Store) CreateEmailCode(ctx context.Context, email string, codeHash []byte, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO email_codes (email, code_hash, expires_at) VALUES ($1, $2, $3)`, email, codeHash, expires)
	return err
}

func (s *Store) CountCodesSince(ctx context.Context, email string, since time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM email_codes WHERE email = $1 AND created_at > $2`, email, since).Scan(&n)
	return n, err
}

func (s *Store) LatestActiveCode(ctx context.Context, email string) (EmailCode, error) {
	var c EmailCode
	err := s.pool.QueryRow(ctx, `
		SELECT id, code_hash, attempts FROM email_codes
		WHERE email = $1 AND consumed_at IS NULL AND expires_at > now()
		ORDER BY created_at DESC, id DESC LIMIT 1`, email).Scan(&c.ID, &c.CodeHash, &c.Attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func (s *Store) IncrementCodeAttempts(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE email_codes SET attempts = attempts + 1 WHERE id = $1`, id)
	return err
}

// ConsumeCode marks the code used; it reports false if it was already consumed.
func (s *Store) ConsumeCode(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE email_codes SET consumed_at = now() WHERE id = $1 AND consumed_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
