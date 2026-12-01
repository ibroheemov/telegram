package store

import (
	"context"
	"errors"
)

func (s *Store) TouchLastSeen(ctx context.Context, userID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE users SET last_seen_at = now() WHERE id = $1`, userID)
	return err
}

// PresenceAudience returns the users who share an active chat with userID, i.e. who may see their status.
func (s *Store) PresenceAudience(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT o.user_id FROM chat_members m
		JOIN chat_members o ON o.chat_id = m.chat_id AND o.user_id <> m.user_id
		WHERE m.user_id = $1 AND m.left_at IS NULL AND o.left_at IS NULL`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// TypingRecipients returns who should be told that actor is typing in peer.
func (s *Store) TypingRecipients(ctx context.Context, actor int64, peer Peer) ([]int64, error) {
	if peer.Type == "user" {
		if peer.ID == actor {
			return nil, ErrSelfMessage
		}
		ok, err := s.userExists(ctx, peer.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrUserNotFound
		}
		return []int64{peer.ID}, nil
	}
	if err := requireActiveGroupMember(ctx, s.pool, peer.ID, actor); err != nil {
		return nil, err
	}
	members, err := activeMembers(ctx, s.pool, peer.ID)
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(members))
	for _, m := range members {
		if m != actor {
			out = append(out, m)
		}
	}
	return out, nil
}

var ErrDeviceInvalid = errors.New("invalid device")

func (s *Store) RegisterDevice(ctx context.Context, userID int64, sessionID, platform, token string) error {
	if token == "" || platform == "" {
		return ErrDeviceInvalid
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO devices (user_id, session_id, platform, token) VALUES ($1, $2, $3, $4)
		ON CONFLICT (token) DO UPDATE SET user_id = EXCLUDED.user_id, session_id = EXCLUDED.session_id, platform = EXCLUDED.platform`,
		userID, sessionID, platform, token)
	return err
}

// DeviceTokens returns the push tokens of the given users, keyed by user.
func (s *Store) DeviceTokens(ctx context.Context, userIDs []int64) (map[int64][]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.user_id, d.token FROM devices d JOIN sessions s ON s.id = d.session_id
		WHERE d.user_id = ANY($1) AND s.revoked_at IS NULL AND s.expires_at > now()`, userIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var uid int64
		var tok string
		if err := rows.Scan(&uid, &tok); err != nil {
			return nil, err
		}
		out[uid] = append(out[uid], tok)
	}
	return out, rows.Err()
}

func (s *Store) RemoveDevices(ctx context.Context, tokens []string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM devices WHERE token = ANY($1)`, tokens)
	return err
}

func (s *Store) RemoveSessionDevices(ctx context.Context, sessionID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM devices WHERE session_id = $1`, sessionID)
	return err
}
