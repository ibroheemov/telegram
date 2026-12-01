package store

import (
	"context"
)

// SetUserAvatar sets (mediaID > 0, which must be the user's own photo) or clears (0) the profile photo.
func (s *Store) SetUserAvatar(ctx context.Context, userID, mediaID int64) (User, error) {
	if _, err := s.ownedMedia(ctx, userID, mediaID); err != nil {
		return User{}, err
	}
	return scanUser(s.pool.QueryRow(ctx, `
		UPDATE users SET avatar_id = NULLIF($2, 0::bigint), updated_at = now() WHERE id = $1 RETURNING `+userCols, userID, mediaID))
}

// SetGroupAvatar changes a group's photo and tells every member with a service message.
func (s *Store) SetGroupAvatar(ctx context.Context, actor, chatID, mediaID int64) ([]Delivery, error) {
	if _, err := s.ownedMedia(ctx, actor, mediaID); err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := lockGroup(ctx, tx, chatID); err != nil {
		return nil, err
	}
	if err := requireActiveGroupMember(ctx, tx, chatID, actor); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET avatar_id = NULLIF($2, 0::bigint), version = version + 1 WHERE id = $1`, chatID, mediaID); err != nil {
		return nil, err
	}
	members, err := activeMembers(ctx, tx, chatID)
	if err != nil {
		return nil, err
	}
	ds, _, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatGroup, sender: actor, recipients: members,
		service: &ServiceAction{Type: "chat_edit_photo", PhotoID: mediaID}})
	if err != nil {
		return nil, err
	}
	return ds, tx.Commit(ctx)
}
