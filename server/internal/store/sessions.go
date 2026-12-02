package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type Session struct {
	ID        string
	UserID    int64
	ExpiresAt time.Time
}

func (s *Store) CreateSession(ctx context.Context, id string, userID int64, refreshHash []byte, device string, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (id, user_id, refresh_hash, device, expires_at)
		VALUES ($1, $2, $3, $4, $5)`, id, userID, refreshHash, device, expires)
	return err
}

// RotateRefresh atomically swaps the refresh hash of a live session that currently holds oldHash.
func (s *Store) RotateRefresh(ctx context.Context, oldHash, newHash []byte, newExpires time.Time) (Session, error) {
	var sess Session
	err := s.pool.QueryRow(ctx, `
		UPDATE sessions SET refresh_hash = $2, expires_at = $3, last_used_at = now()
		WHERE refresh_hash = $1 AND revoked_at IS NULL AND expires_at > now()
		RETURNING id, user_id, expires_at`, oldHash, newHash, newExpires).
		Scan(&sess.ID, &sess.UserID, &sess.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return sess, ErrNotFound
	}
	return sess, err
}

func (s *Store) SessionActive(ctx context.Context, id string, userID int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM sessions
			WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL AND expires_at > now())`, id, userID).Scan(&ok)
	return ok, err
}

func (s *Store) RevokeSession(ctx context.Context, id string, userID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE sessions SET revoked_at = now() WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, userID)
	return err
}
