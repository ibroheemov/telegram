package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Search filters, named after the Telegram filters the client sends.
const (
	FilterNone       = ""
	FilterPhoto      = "photo"
	FilterVideo      = "video"
	FilterPhotoVideo = "photo_video"
	FilterDocument   = "document"
	FilterPinned     = "pinned"
)

var ErrInvalidFilter = errors.New("unknown search filter")

// queryMessages renders the viewer's messages matching where, which may refer to mb (the viewer's mailbox,
// already restricted to $1), m and md; extra arguments start at $2. Results are newest first.
func (s *Store) queryMessages(ctx context.Context, viewer int64, where string, limit int, args ...any) ([]Message, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT mb.box_id, m.chat_id, c.type, m.sender_id, m.body, m.created_at, m.edited_at, m.service,
		       COALESCE((SELECT o.user_id FROM chat_members o WHERE c.type = 'private' AND o.chat_id = m.chat_id AND o.user_id <> $1 LIMIT 1), 0),
		       `+mediaSelect+`, `+msgExtraSelect("$1")+`
		FROM mailbox mb JOIN messages m ON m.id = mb.message_id JOIN chats c ON c.id = m.chat_id `+mediaJoin+`
		WHERE mb.user_id = $1 AND (`+where+`)
		ORDER BY mb.box_id DESC LIMIT `+itoa(limit), append([]any{viewer}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		r := msgRow{}
		var mc mediaCols
		if err := rows.Scan(append([]any{&r.box, &r.chatID, &r.chatType, &r.sender, &r.text, &r.created, &r.edited, &r.service, &r.otherID,
			&mc.id, &mc.kind, &mc.w, &mc.h, &mc.size, &mc.name, &mc.mime, &mc.duration, &mc.thumb, &mc.attrs}, r.extraDest()...)...); err != nil {
			return nil, err
		}
		r.media = mc.info()
		out = append(out, r.render(viewer))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	ptrs := make([]*Message, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	if err := s.attachReactions(ctx, viewer, ptrs...); err != nil {
		return nil, err
	}
	return out, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

// MessagesByIDs returns the viewer's messages with the given mailbox ids; unknown ids are skipped.
func (s *Store) MessagesByIDs(ctx context.Context, viewer int64, boxIDs []int) ([]Message, error) {
	if len(boxIDs) == 0 {
		return []Message{}, nil
	}
	return s.queryMessages(ctx, viewer, `mb.box_id = ANY($2)`, len(boxIDs), boxIDs)
}

// Search finds the viewer's messages, in one chat when peer is set or in all chats otherwise.
// query matches the text case-insensitively; filter narrows by media kind or pins. It also returns the total match count.
func (s *Store) Search(ctx context.Context, viewer int64, peer *Peer, query, filter string, offsetID, limit int) ([]Message, int, error) {
	conds := []string{"true"}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + itoa(len(args)+1)
	}
	if peer != nil {
		chatID, err := resolveChat(ctx, s.pool, viewer, *peer)
		if errors.Is(err, ErrNotFound) {
			return []Message{}, 0, nil
		}
		if err != nil {
			return nil, 0, err
		}
		conds = append(conds, "mb.chat_id = "+arg(chatID))
	}
	if q := strings.TrimSpace(query); q != "" {
		conds = append(conds, "m.body ILIKE "+arg("%"+escapeLike(q)+"%")+" ESCAPE '\\'")
	}
	switch filter {
	case FilterNone:
		conds = append(conds, "m.kind = 'text'")
	case FilterPhoto:
		conds = append(conds, "md.kind = 'photo'")
	case FilterVideo:
		conds = append(conds, "md.kind = 'video'")
	case FilterPhotoVideo:
		conds = append(conds, "md.kind IN ('photo', 'video')")
	case FilterDocument:
		conds = append(conds, "md.kind = 'document'")
	case FilterPinned:
		conds = append(conds, "m.pinned")
	default:
		return nil, 0, ErrInvalidFilter
	}
	where := strings.Join(conds, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM mailbox mb JOIN messages m ON m.id = mb.message_id `+mediaJoin+`
		WHERE mb.user_id = $1 AND `+where, append([]any{viewer}, args...)...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if offsetID > 0 {
		where += " AND mb.box_id < " + arg(offsetID)
	}
	msgs, err := s.queryMessages(ctx, viewer, where, limit, args...)
	return msgs, total, err
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// destination resolves where a new message goes: the chat, its type and who receives it (sender included).
func destination(ctx context.Context, tx pgx.Tx, s *Store, sender int64, to Peer) (int64, string, []int64, error) {
	if to.Type == "user" {
		if to.ID == sender {
			return 0, "", nil, ErrSelfMessage
		}
		ok, err := s.userExists(ctx, to.ID)
		if err != nil {
			return 0, "", nil, err
		}
		if !ok {
			return 0, "", nil, ErrUserNotFound
		}
		chatID, err := getOrCreatePrivateChat(ctx, tx, sender, to.ID)
		return chatID, chatPrivate, []int64{sender, to.ID}, err
	}
	if err := requireActiveGroupMember(ctx, tx, to.ID, sender); err != nil {
		return 0, "", nil, err
	}
	members, err := activeMembers(ctx, tx, to.ID)
	return to.ID, chatGroup, members, err
}

// ForwardMessages copies the actor's messages (by mailbox id) into another chat, one new message per source id with
// the matching random id. Mailbox ids are unique per user, so from may be nil; when set, the sources must be in that chat.
// Unless dropAuthor is set each copy names the original author.
// It returns every delivery to publish and, in source order, the actor's own ones.
func (s *Store) ForwardMessages(ctx context.Context, actor int64, from *Peer, boxIDs []int, randomIDs []int64, to Peer, dropAuthor bool) (publish, own []Delivery, err error) {
	if len(boxIDs) != len(randomIDs) {
		return nil, nil, ErrInvalidForward
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)

	var srcChat int64
	if from != nil {
		srcChat, err = resolveChat(ctx, tx, actor, *from)
		if errors.Is(err, ErrNotFound) {
			return nil, nil, ErrMessageNotFound
		}
		if err != nil {
			return nil, nil, err
		}
	}
	dstChat, dstType, recipients, err := destination(ctx, tx, s, actor, to)
	if err != nil {
		return nil, nil, err
	}
	for i, box := range boxIDs {
		var sender int64
		var kind, body string
		var created time.Time
		var fwdFrom *int64
		var fwdDate *time.Time
		var webpage []byte
		var mc mediaCols
		err := tx.QueryRow(ctx, `
			SELECT m.sender_id, m.kind, m.body, m.created_at, m.fwd_from_id, m.fwd_date, m.webpage, `+mediaSelect+`
			FROM mailbox mb JOIN messages m ON m.id = mb.message_id `+mediaJoin+`
			WHERE mb.user_id = $1 AND ($2 = 0 OR mb.chat_id = $2) AND mb.box_id = $3`, actor, srcChat, box).
			Scan(&sender, &kind, &body, &created, &fwdFrom, &fwdDate, &webpage, &mc.id, &mc.kind, &mc.w, &mc.h, &mc.size, &mc.name, &mc.mime, &mc.duration, &mc.thumb, &mc.attrs)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, ErrMessageNotFound
		}
		if err != nil {
			return nil, nil, err
		}
		if kind != "text" {
			return nil, nil, ErrInvalidForward
		}
		m := outMsg{chatID: dstChat, chatType: dstType, sender: actor, randomID: randomIDs[i], text: body, media: mc.info(), recipients: recipients}
		if len(webpage) > 0 {
			var w Webpage
			if json.Unmarshal(webpage, &w) == nil && w.URL != "" {
				m.webpage = &w
			}
		}
		if !dropAuthor {
			// A forward of a forward keeps naming the original author.
			m.fwdFrom, m.fwdDate = sender, &created
			if fwdDate != nil {
				m.fwdDate = fwdDate
				m.fwdFrom = 0
				if fwdFrom != nil {
					m.fwdFrom = *fwdFrom
				}
			}
		}
		ds, dup, err := deliver(ctx, tx, m)
		if err != nil {
			return nil, nil, err
		}
		own = append(own, ds[0])
		if !dup {
			publish = append(publish, ds...)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return publish, own, nil
}

var ErrInvalidForward = errors.New("invalid forward")

// DeleteHistory removes the actor's messages in a chat up to their mailbox id maxBox (0 means all).
// With revoke in a private chat the messages go for both sides; in groups only the actor's copy is removed.
func (s *Store) DeleteHistory(ctx context.Context, actor int64, peer Peer, maxBox int, revoke bool) ([]Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	chatID, err := resolveChat(ctx, tx, actor, peer)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if maxBox <= 0 {
		maxBox = 1<<31 - 1
	}
	everyone := revoke && peer.Type == "user"
	var msgIDs []int64
	if everyone {
		// Everything in the chat up to the actor's cut-off, including what they already cleared for themselves.
		upTo := int64(1<<63 - 1)
		if maxBox < 1<<31-1 {
			if err := tx.QueryRow(ctx, `SELECT COALESCE(max(message_id), 0) FROM mailbox WHERE user_id = $1 AND chat_id = $2 AND box_id <= $3`,
				actor, chatID, maxBox).Scan(&upTo); err != nil {
				return nil, err
			}
		}
		err = collect(ctx, tx, &msgIDs, `SELECT id FROM messages WHERE chat_id = $1 AND id <= $2`, chatID, upTo)
	} else {
		err = collect(ctx, tx, &msgIDs, `SELECT message_id FROM mailbox WHERE user_id = $1 AND chat_id = $2 AND box_id <= $3`, actor, chatID, maxBox)
	}
	if err != nil {
		return nil, err
	}
	if len(msgIDs) == 0 {
		return nil, nil
	}
	holders := `SELECT user_id, box_id FROM mailbox WHERE message_id = ANY($1) AND user_id = $2 ORDER BY box_id`
	if everyone {
		holders = `SELECT user_id, box_id FROM mailbox WHERE message_id = ANY($1) AND $2 <> 0 ORDER BY box_id`
	}
	rows, err := tx.Query(ctx, holders, msgIDs, actor)
	if err != nil {
		return nil, err
	}
	perUser := map[int64][]int{}
	for rows.Next() {
		var uid int64
		var box int
		if err := rows.Scan(&uid, &box); err != nil {
			rows.Close()
			return nil, err
		}
		perUser[uid] = append(perUser[uid], box)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pts, users, err := logPerUser(ctx, tx, perUser, "delete_messages", func(uid int64) any { return map[string]any{"box_ids": perUser[uid]} })
	if err != nil {
		return nil, err
	}
	if everyone {
		_, err = tx.Exec(ctx, `DELETE FROM messages WHERE id = ANY($1)`, msgIDs)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM mailbox WHERE user_id = $1 AND message_id = ANY($2)`, actor, msgIDs)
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

// collect scans a single-column query into dst.
func collect[T any](ctx context.Context, q rowQuerier, dst *[]T, sql string, args ...any) error {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v T
		if err := rows.Scan(&v); err != nil {
			return err
		}
		*dst = append(*dst, v)
	}
	return rows.Err()
}

// logPerUser allocates a pts and logs one event for each user in the map, in user id order.
func logPerUser[V any](ctx context.Context, tx pgx.Tx, perUser map[int64]V, kind string, payload func(int64) any) (map[int64]int, []int64, error) {
	users := make([]int64, 0, len(perUser))
	for uid := range perUser {
		users = append(users, uid)
	}
	sort.Slice(users, func(i, j int) bool { return users[i] < users[j] })
	pts := map[int64]int{}
	for _, uid := range users {
		p, err := allocPts(ctx, tx, uid)
		if err != nil {
			return nil, nil, err
		}
		pts[uid] = p
		if err := logEvent(ctx, tx, uid, p, kind, payload(uid)); err != nil {
			return nil, nil, err
		}
	}
	return pts, users, nil
}

type pinPayload struct {
	ChatID     int64   `json:"chat_id"`
	MessageIDs []int64 `json:"message_ids"`
	Pinned     bool    `json:"pinned"`
}

// SetPinned pins or unpins one message (the actor's mailbox id) for everyone in the chat.
// Pinning also posts a "pinned a message" service message.
func (s *Store) SetPinned(ctx context.Context, actor int64, peer Peer, box int, pinned bool) ([]Delivery, error) {
	return s.changePins(ctx, actor, peer, func(tx pgx.Tx, chatID int64) ([]int64, error) {
		id, err := messageAt(ctx, tx, actor, chatID, box)
		if err != nil {
			return nil, err
		}
		tag, err := tx.Exec(ctx, `UPDATE messages SET pinned = $2 WHERE id = $1 AND kind = 'text' AND pinned <> $2`, id, pinned)
		if err != nil || tag.RowsAffected() == 0 {
			return nil, err
		}
		return []int64{id}, nil
	}, pinned)
}

// UnpinAll unpins every pinned message in the chat.
func (s *Store) UnpinAll(ctx context.Context, actor int64, peer Peer) ([]Delivery, error) {
	return s.changePins(ctx, actor, peer, func(tx pgx.Tx, chatID int64) ([]int64, error) {
		var ids []int64
		err := collect(ctx, tx, &ids, `UPDATE messages SET pinned = false WHERE chat_id = $1 AND pinned RETURNING id`, chatID)
		return ids, err
	}, false)
}

func (s *Store) changePins(ctx context.Context, actor int64, peer Peer, change func(pgx.Tx, int64) ([]int64, error), pinned bool) ([]Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var chatID int64
	var chatType string
	var members []int64
	if peer.Type == "user" {
		chatID, err = privateChatID(ctx, tx, actor, peer.ID)
		if errors.Is(err, ErrNotFound) {
			return nil, ErrMessageNotFound
		}
		chatType, members = chatPrivate, []int64{actor, peer.ID}
	} else {
		chatID, chatType = peer.ID, chatGroup
		if err = requireActiveGroupMember(ctx, tx, chatID, actor); err == nil {
			members, err = activeMembers(ctx, tx, chatID)
		}
	}
	if err != nil {
		return nil, err
	}
	ids, err := change(tx, chatID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	// Everyone who holds a copy learns about the pin under their own mailbox ids.
	perUser := map[int64][]int{}
	rows, err := tx.Query(ctx, `SELECT user_id, box_id FROM mailbox WHERE message_id = ANY($1) ORDER BY box_id`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var uid int64
		var b int
		if err := rows.Scan(&uid, &b); err != nil {
			rows.Close()
			return nil, err
		}
		perUser[uid] = append(perUser[uid], b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pts, users, err := logPerUser(ctx, tx, perUser, "pinned_messages", func(int64) any {
		return pinPayload{ChatID: chatID, MessageIDs: ids, Pinned: pinned}
	})
	if err != nil {
		return nil, err
	}
	var out []Delivery
	for _, uid := range editorFirst(users, actor) {
		p := chatPeer(chatID, chatType, uid, members)
		out = append(out, Delivery{UserID: uid, Event: Event{Type: "pinned_messages", Pts: pts[uid], Peer: &p, Ids: perUser[uid], Pinned: pinned}})
	}
	if pinned {
		ds, _, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatType, sender: actor, recipients: members,
			service: &ServiceAction{Type: "pin_message"}, replyTo: ids[0]})
		if err != nil {
			return nil, err
		}
		out = append(out, ds...)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// chatPeer is how a chat appears to one of its members: the other user for private chats, the group otherwise.
func chatPeer(chatID int64, chatType string, viewer int64, members []int64) Peer {
	if chatType == chatPrivate {
		for _, m := range members {
			if m != viewer {
				return Peer{Type: "user", ID: m}
			}
		}
	}
	return Peer{Type: "chat", ID: chatID}
}

// pinnedEvent rebuilds a logged pinned_messages event for one user.
func (s *Store) pinnedEvent(ctx context.Context, userID int64, pts int, payload []byte) (*Event, error) {
	var p pinPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, err
	}
	var boxes []int
	if err := collect(ctx, s.pool, &boxes, `SELECT box_id FROM mailbox WHERE user_id = $1 AND message_id = ANY($2) ORDER BY box_id`, userID, p.MessageIDs); err != nil {
		return nil, err
	}
	if len(boxes) == 0 {
		return nil, nil
	}
	var chatType string
	if err := s.pool.QueryRow(ctx, `SELECT type FROM chats WHERE id = $1`, p.ChatID).Scan(&chatType); err != nil {
		return nil, err
	}
	var members []int64
	if chatType == chatPrivate {
		if err := collect(ctx, s.pool, &members, `SELECT user_id FROM chat_members WHERE chat_id = $1`, p.ChatID); err != nil {
			return nil, err
		}
	}
	peer := chatPeer(p.ChatID, chatType, userID, members)
	return &Event{Type: "pinned_messages", Pts: pts, Peer: &peer, Ids: boxes, Pinned: p.Pinned}, nil
}
