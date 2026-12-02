package store

import "context"

// ServerSecret returns the secret stored under name, storing generate's value the first time.
// Instances starting at the same moment all end up with the value that was stored first.
func (s *Store) ServerSecret(ctx context.Context, name string, generate func() (string, error)) (string, error) {
	fresh, err := generate()
	if err != nil {
		return "", err
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO server_secrets (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`, name, fresh); err != nil {
		return "", err
	}
	var value string
	err = s.pool.QueryRow(ctx, `SELECT value FROM server_secrets WHERE name = $1`, name).Scan(&value)
	return value, err
}
