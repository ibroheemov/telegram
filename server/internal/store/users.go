package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type User struct {
	ID         int64
	Email      string
	FirstName  string
	LastName   string
	Username   string
	Bio        string
	AvatarID   int64
	CreatedAt  time.Time
	LastSeenAt time.Time
}

const userCols = `id, email, first_name, last_name, username, bio, COALESCE(avatar_id, 0), created_at, last_seen_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.Username, &u.Bio, &u.AvatarID, &u.CreatedAt, &u.LastSeenAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// UpsertUserByEmail returns the user for the email, creating it if needed.
func (s *Store) UpsertUserByEmail(ctx context.Context, email string) (User, bool, error) {
	var created bool
	var u User
	err := s.pool.QueryRow(ctx, `
		INSERT INTO users (email) VALUES ($1)
		ON CONFLICT (email) DO UPDATE SET last_seen_at = now()
		RETURNING `+userCols+`, (xmax = 0)`, email).
		Scan(&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.Username, &u.Bio, &u.AvatarID, &u.CreatedAt, &u.LastSeenAt, &created)
	return u, created, err
}

func (s *Store) GetUser(ctx context.Context, id int64) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id))
}

type ProfileUpdate struct {
	FirstName *string
	LastName  *string
	Username  *string
	Bio       *string
}

func (s *Store) UpdateProfile(ctx context.Context, id int64, p ProfileUpdate) (User, error) {
	u, err := scanUser(s.pool.QueryRow(ctx, `
		UPDATE users SET
			first_name = COALESCE($2, first_name),
			last_name  = COALESCE($3, last_name),
			username   = COALESCE($4, username),
			bio        = COALESCE($5, bio),
			updated_at = now()
		WHERE id = $1
		RETURNING `+userCols, id, p.FirstName, p.LastName, p.Username, p.Bio))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return u, ErrUsernameTaken
	}
	return u, err
}

func (s *Store) UsersByIDs(ctx context.Context, ids []int64) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM users WHERE id = ANY($1) ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// SearchUsers finds users whose username starts with prefix (case-insensitive).
func (s *Store) SearchUsers(ctx context.Context, prefix string, exclude int64, limit int) ([]User, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+userCols+` FROM users
		WHERE username <> '' AND id <> $2 AND starts_with(lower(username), lower($1))
		ORDER BY lower(username) LIMIT $3`, prefix, exclude, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UsernameTaken reports whether someone other than the given user already has the username (case-insensitively).
func (s *Store) UsernameTaken(ctx context.Context, username string, exceptUser int64) (bool, error) {
	var taken bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1) AND id <> $2)`, username, exceptUser).Scan(&taken)
	return taken, err
}

// Contacts returns the users the given user has a private chat with.
func (s *Store) Contacts(ctx context.Context, userID int64) ([]User, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+userCols+` FROM users WHERE id IN (
			SELECT o.user_id FROM chat_members m
			JOIN chats c ON c.id = m.chat_id AND c.type = 'private'
			JOIN chat_members o ON o.chat_id = c.id AND o.user_id <> m.user_id
			WHERE m.user_id = $1)
		ORDER BY lower(first_name), id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
