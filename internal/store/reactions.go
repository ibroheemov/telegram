package store

import (
	"context"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5"
)

// AllowedReactions is the fixed set of emoji people can react with; clients show the same list.
var AllowedReactions = []string{"👍", "👎", "❤", "🔥", "😁", "😢", "🎉", "🤔"}

var ErrInvalidReaction = errors.New("unsupported reaction")

// ReactionCount is how many people used an emoji on a message; Chosen is set when the viewer is one of them.
type ReactionCount struct {
	Emoji  string `json:"emoji"`
	Count  int    `json:"count"`
	Chosen bool   `json:"chosen"`
}

func reactionAllowed(emoji string) bool {
	for _, e := range AllowedReactions {
		if e == emoji {
			return true
		}
	}
	return false
}

// attachReactions fills in the reactions of the given messages as the viewer sees them.
func (s *Store) attachReactions(ctx context.Context, viewer int64, msgs ...*Message) error {
	byBox := map[int]*Message{}
	boxes := make([]int32, 0, len(msgs))
	for _, m := range msgs {
		if m != nil && m.Service == nil {
			byBox[m.ID] = m
			boxes = append(boxes, int32(m.ID))
		}
	}
	if len(boxes) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT mb.box_id, r.emoji, count(*), bool_or(r.user_id = $1)
		FROM mailbox mb JOIN reactions r ON r.message_id = mb.message_id
		WHERE mb.user_id = $1 AND mb.box_id = ANY($2)
		GROUP BY mb.box_id, r.emoji`, viewer, boxes)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var box int
		var rc ReactionCount
		if err := rows.Scan(&box, &rc.Emoji, &rc.Count, &rc.Chosen); err != nil {
			return err
		}
		if m := byBox[box]; m != nil {
			m.Reactions = append(m.Reactions, rc)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, m := range byBox {
		sort.Slice(m.Reactions, func(i, j int) bool {
			a, b := m.Reactions[i], m.Reactions[j]
			if a.Count != b.Count {
				return a.Count > b.Count
			}
			return a.Emoji < b.Emoji
		})
	}
	return nil
}

// SetReaction sets (or, with an empty emoji, removes) the actor's reaction to one of their messages.
// It returns message_reactions deliveries for everyone who holds the message, the actor's first, or none
// when nothing changed.
func (s *Store) SetReaction(ctx context.Context, actor int64, boxID int, emoji string) ([]Delivery, error) {
	if emoji != "" && !reactionAllowed(emoji) {
		return nil, ErrInvalidReaction
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var msgID int64
	var kind string
	err = tx.QueryRow(ctx, `
		SELECT m.id, m.kind FROM mailbox mb JOIN messages m ON m.id = mb.message_id
		WHERE mb.user_id = $1 AND mb.box_id = $2 FOR UPDATE OF m`, actor, boxID).Scan(&msgID, &kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMessageNotFound
	}
	if err != nil {
		return nil, err
	}
	if kind != "text" {
		return nil, ErrForbidden
	}
	var tag int64
	if emoji == "" {
		tag, err = execRows(ctx, tx, `DELETE FROM reactions WHERE message_id = $1 AND user_id = $2`, msgID, actor)
	} else {
		tag, err = execRows(ctx, tx, `
			INSERT INTO reactions (message_id, user_id, emoji) VALUES ($1, $2, $3)
			ON CONFLICT (message_id, user_id) DO UPDATE SET emoji = EXCLUDED.emoji, created_at = now()
			WHERE reactions.emoji <> EXCLUDED.emoji`, msgID, actor, emoji)
	}
	if err != nil {
		return nil, err
	}
	if tag == 0 {
		return nil, nil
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
		if err := logEvent(ctx, tx, uid, p, "message_reactions", map[string]any{"message_id": msgID}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	var out []Delivery
	for _, uid := range editorFirst(holders, actor) {
		m, err := s.messageFor(ctx, uid, msgID)
		if err != nil {
			return nil, err
		}
		out = append(out, Delivery{UserID: uid, Event: Event{Type: "message_reactions", Pts: pts[uid], Message: &m}})
	}
	return out, nil
}

func execRows(ctx context.Context, tx pgx.Tx, sql string, args ...any) (int64, error) {
	tag, err := tx.Exec(ctx, sql, args...)
	return tag.RowsAffected(), err
}
