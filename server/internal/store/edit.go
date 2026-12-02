package store

import (
	"context"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"
)

// EditMessage changes the text of a message the editor sent. boxID is the editor's own mailbox id.
// It returns one edit_message delivery per holder of the message, the editor's first.
func (s *Store) EditMessage(ctx context.Context, editor int64, boxID int, text string) ([]Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var msgID, sender int64
	var kind, body string
	var mediaID *int64
	err = tx.QueryRow(ctx, `
		SELECT m.id, m.sender_id, m.kind, m.body, m.media_id FROM mailbox mb JOIN messages m ON m.id = mb.message_id
		WHERE mb.user_id = $1 AND mb.box_id = $2 FOR UPDATE OF m`, editor, boxID).Scan(&msgID, &sender, &kind, &body, &mediaID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMessageNotFound
	}
	if err != nil {
		return nil, err
	}
	if sender != editor || kind != "text" {
		return nil, ErrForbidden
	}
	if text == "" && mediaID == nil {
		return nil, ErrEmptyMessage
	}
	if err := checkMessageText(text, mediaID != nil); err != nil {
		return nil, err
	}
	if body == text {
		return nil, ErrNotModified
	}
	if _, err := tx.Exec(ctx, `UPDATE messages SET body = $2, edited_at = now() WHERE id = $1`, msgID, text); err != nil {
		return nil, err
	}
	holders, err := messageHolders(ctx, tx, msgID)
	if err != nil {
		return nil, err
	}
	pts := map[int64]int{}
	for _, uid := range holders {
		p, err := allocPts(ctx, tx, uid)
		if err != nil {
			return nil, err
		}
		pts[uid] = p
		if err := logEvent(ctx, tx, uid, p, "edit_message", map[string]any{"message_id": msgID}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	var out []Delivery
	for _, uid := range editorFirst(holders, editor) {
		m, err := s.messageFor(ctx, uid, msgID)
		if err != nil {
			return nil, err
		}
		out = append(out, Delivery{UserID: uid, Event: Event{Type: "edit_message", Pts: pts[uid], Message: &m}})
	}
	return out, nil
}

func messageHolders(ctx context.Context, tx pgx.Tx, msgID int64) ([]int64, error) {
	rows, err := tx.Query(ctx, `SELECT user_id FROM mailbox WHERE message_id = $1 ORDER BY user_id`, msgID)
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

func editorFirst(ids []int64, first int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id == first {
			out = append(out, id)
		}
	}
	for _, id := range ids {
		if id != first {
			out = append(out, id)
		}
	}
	return out
}

// DeleteMessages removes messages by the actor's mailbox ids. With revoke it deletes them for everyone,
// which is only allowed for text messages the actor sent; without it only the actor's own copy goes.
// Unknown ids are ignored. Deliveries are delete_messages events carrying each recipient's own ids, actor first.
func (s *Store) DeleteMessages(ctx context.Context, actor int64, boxIDs []int, revoke bool) ([]Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT mb.box_id, mb.message_id, m.sender_id, m.kind
		FROM mailbox mb JOIN messages m ON m.id = mb.message_id
		WHERE mb.user_id = $1 AND mb.box_id = ANY($2)`, actor, boxIDs)
	if err != nil {
		return nil, err
	}
	var ownBoxes []int
	var msgIDs []int64
	for rows.Next() {
		var box int
		var msgID, sender int64
		var kind string
		if err := rows.Scan(&box, &msgID, &sender, &kind); err != nil {
			rows.Close()
			return nil, err
		}
		if revoke && (sender != actor || kind != "text") {
			rows.Close()
			return nil, ErrForbidden
		}
		ownBoxes = append(ownBoxes, box)
		msgIDs = append(msgIDs, msgID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(msgIDs) == 0 {
		return nil, nil
	}

	perUser := map[int64][]int{actor: ownBoxes}
	if revoke {
		perUser = map[int64][]int{}
		hrows, err := tx.Query(ctx, `SELECT user_id, box_id FROM mailbox WHERE message_id = ANY($1) ORDER BY box_id`, msgIDs)
		if err != nil {
			return nil, err
		}
		for hrows.Next() {
			var uid int64
			var box int
			if err := hrows.Scan(&uid, &box); err != nil {
				hrows.Close()
				return nil, err
			}
			perUser[uid] = append(perUser[uid], box)
		}
		hrows.Close()
		if err := hrows.Err(); err != nil {
			return nil, err
		}
	}
	users := make([]int64, 0, len(perUser))
	for uid := range perUser {
		users = append(users, uid)
	}
	sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
	pts := map[int64]int{}
	for _, uid := range users {
		p, err := allocPts(ctx, tx, uid)
		if err != nil {
			return nil, err
		}
		pts[uid] = p
		if err := logEvent(ctx, tx, uid, p, "delete_messages", map[string]any{"box_ids": perUser[uid]}); err != nil {
			return nil, err
		}
	}
	if revoke {
		_, err = tx.Exec(ctx, `DELETE FROM messages WHERE id = ANY($1)`, msgIDs)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM mailbox WHERE user_id = $1 AND box_id = ANY($2)`, actor, ownBoxes)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	var out []Delivery
	for _, uid := range editorFirst(users, actor) {
		out = append(out, Delivery{UserID: uid, Event: Event{Type: "delete_messages", Pts: pts[uid], Ids: perUser[uid]}})
	}
	return out, nil
}
