package store

import "context"

// ServerSecret returns the secret stored under name, storing generate's value the first time.
// Instances starting at the same moment all end up with the value that was stored first.
func (s *Store) ServerSecret(ctx context.Context, name string, generate func() (string, error)) (string, error) {
	fresh, err := generate()
	if err != nil {
		return "", err
	}
	value, _, err := s.StoreSecretOnce(ctx, name, fresh)
	return value, err
}

// StoreSecretOnce stores value under name unless a value is already there, and returns the stored value.
// created reports whether this call stored it.
func (s *Store) StoreSecretOnce(ctx context.Context, name, value string) (stored string, created bool, err error) {
	tag, err := s.pool.Exec(ctx, `INSERT INTO server_secrets (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`, name, value)
	if err != nil {
		return "", false, err
	}
	err = s.pool.QueryRow(ctx, `SELECT value FROM server_secrets WHERE name = $1`, name).Scan(&stored)
	return stored, tag.RowsAffected() == 1, err
}

// ReplaceSecret overwrites the secret stored under name.
func (s *Store) ReplaceSecret(ctx context.Context, name, value string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO server_secrets (name, value) VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value, created_at = now()`, name, value)
	return err
}
