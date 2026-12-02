package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

type Peer struct {
	Type string `json:"type"`
	ID   int64  `json:"id"`
}

// ServiceAction describes a group event shown as a service message.
type ServiceAction struct {
	Type    string  `json:"type"` // chat_create, chat_add_user, chat_delete_user, chat_edit_title, chat_edit_photo, phone_call, pin_message
	Title   string  `json:"title,omitempty"`
	UserIDs []int64 `json:"user_ids,omitempty"`
	UserID  int64   `json:"user_id,omitempty"`
	PhotoID int64   `json:"photo_id,omitempty"` // chat_edit_photo; 0 means the photo was removed
	// phone_call: how a call ended (missed, busy, hangup, disconnect), how long it lasted, and whether it had video.
	Reason   string `json:"reason,omitempty"`
	Duration int    `json:"duration,omitempty"`
	Video    bool   `json:"video,omitempty"`
}

// Message is rendered from one user's point of view: ID is that user's mailbox id.
type Message struct {
	ID        int             `json:"id"`
	Peer      Peer            `json:"peer"`
	FromID    int64           `json:"from_id"`
	Out       bool            `json:"out"`
	Text      string          `json:"text"`
	Date      int64           `json:"date"`
	EditedAt  *int64          `json:"edited_at,omitempty"`
	Service   *ServiceAction  `json:"service,omitempty"`
	Media     *MediaInfo      `json:"media,omitempty"`
	Reactions []ReactionCount `json:"reactions,omitempty"`
	// ReplyTo is the viewer's mailbox id of the message this one answers (pin_message: the pinned message).
	ReplyTo int      `json:"reply_to,omitempty"`
	Forward *Forward `json:"fwd_from,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
	Webpage *Webpage `json:"webpage,omitempty"`
}

// Forward names the author of the original message and when they wrote it.
type Forward struct {
	FromID int64 `json:"from_id"`
	Date   int64 `json:"date"`
}

// Event is the wire format for both realtime pushes and getDifference.
type Event struct {
	Type        string   `json:"type"`
	Pts         int      `json:"pts"`
	Message     *Message `json:"message,omitempty"`
	Peer        *Peer    `json:"peer,omitempty"`
	MaxID       int      `json:"max_id"`
	StillUnread int      `json:"still_unread"`
	Ids         []int    `json:"ids,omitempty"` // delete_messages and pinned_messages: the recipient's mailbox ids
	Pinned      bool     `json:"pinned,omitempty"`
}

type Delivery struct {
	UserID int64
	Event  Event
}

type Dialog struct {
	Peer            Peer    `json:"peer"`
	TopMessage      Message `json:"top_message"`
	UnreadCount     int     `json:"unread_count"`
	ReadInboxMaxID  int     `json:"read_inbox_max_id"`
	ReadOutboxMaxID int     `json:"read_outbox_max_id"`
}

var (
	ErrUserNotFound = errors.New("user not found")
	ErrSelfMessage  = errors.New("cannot message yourself")
	ErrChatNotFound = errors.New("chat not found")
	ErrNotMember    = errors.New("not a member of this chat")

	ErrMessageNotFound = errors.New("message not found")
	ErrNotModified     = errors.New("message not modified")
)

const (
	chatPrivate = "private"
	chatGroup   = "group"
)

// msgRow is a stored message plus the viewer-independent facts needed to render it for any viewer.
type msgRow struct {
	box      int
	chatID   int64
	chatType string
	otherID  int64 // private chats: the participant that is not the viewer
	sender   int64
	text     string
	created  time.Time
	edited   *time.Time
	service  []byte
	media    *MediaInfo
	replyBox int // the viewer's mailbox id of the replied-to message, 0 if none or not theirs
	fwdFrom  *int64
	fwdDate  *time.Time
	pinned   bool
	webpage  []byte
}

// msgExtraSelect returns the reply, forward and pin columns; viewer is the SQL expression for the viewing user.
// Scan them with msgRow.extraDest.
func msgExtraSelect(viewer string) string {
	return `COALESCE((SELECT rb.box_id FROM mailbox rb WHERE rb.user_id = ` + viewer + ` AND rb.message_id = m.reply_to_id), 0), m.fwd_from_id, m.fwd_date, m.pinned, m.webpage`
}

func (r *msgRow) extraDest() []any {
	return []any{&r.replyBox, &r.fwdFrom, &r.fwdDate, &r.pinned, &r.webpage}
}

func (r msgRow) render(viewer int64) Message {
	peer := Peer{Type: "chat", ID: r.chatID}
	if r.chatType == chatPrivate {
		peer = Peer{Type: "user", ID: r.otherID}
	}
	m := Message{ID: r.box, Peer: peer, FromID: r.sender, Out: r.sender == viewer, Text: r.text, Date: r.created.Unix(), Media: r.media,
		ReplyTo: r.replyBox, Pinned: r.pinned}
	if len(r.webpage) > 0 {
		var w Webpage
		if json.Unmarshal(r.webpage, &w) == nil && w.URL != "" {
			m.Webpage = &w
		}
	}
	if r.fwdDate != nil {
		m.Forward = &Forward{Date: r.fwdDate.Unix()}
		if r.fwdFrom != nil {
			m.Forward.FromID = *r.fwdFrom
		}
	}
	if r.edited != nil {
		e := r.edited.Unix()
		m.EditedAt = &e
	}
	if len(r.service) > 0 {
		var a ServiceAction
		if json.Unmarshal(r.service, &a) == nil {
			m.Service = &a
		}
	}
	return m
}

type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func privateKey(a, b int64) (lo, hi int64) {
	if a < b {
		return a, b
	}
	return b, a
}

func allocPts(ctx context.Context, tx pgx.Tx, userID int64) (int, error) {
	var pts int
	err := tx.QueryRow(ctx, `
		INSERT INTO user_state (user_id, pts) VALUES ($1, 1)
		ON CONFLICT (user_id) DO UPDATE SET pts = user_state.pts + 1
		RETURNING pts`, userID).Scan(&pts)
	return pts, err
}

func logEvent(ctx context.Context, tx pgx.Tx, userID int64, pts int, kind string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO update_log (user_id, pts, kind, payload) VALUES ($1, $2, $3, $4)`, userID, pts, kind, b)
	return err
}

func privateChatID(ctx context.Context, q queryer, a, b int64) (int64, error) {
	lo, hi := privateKey(a, b)
	var id int64
	err := q.QueryRow(ctx, `SELECT chat_id FROM private_chats WHERE user_lo = $1 AND user_hi = $2`, lo, hi).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

func getOrCreatePrivateChat(ctx context.Context, tx pgx.Tx, a, b int64) (int64, error) {
	lo, hi := privateKey(a, b)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fmt.Sprintf("priv:%d:%d", lo, hi)); err != nil {
		return 0, err
	}
	id, err := privateChatID(ctx, tx, a, b)
	if err == nil || !errors.Is(err, ErrNotFound) {
		return id, err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO chats (type, created_by) VALUES ('private', $1) RETURNING id`, a).Scan(&id); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO chat_members (chat_id, user_id) VALUES ($1, $2), ($1, $3)`, id, lo, hi); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO private_chats (user_lo, user_hi, chat_id) VALUES ($1, $2, $3)`, lo, hi, id); err != nil {
		return 0, err
	}
	return id, nil
}

func (s *Store) userExists(ctx context.Context, id int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// outMsg describes a message to store and hand to every recipient's mailbox.
type outMsg struct {
	chatID     int64
	chatType   string
	sender     int64
	randomID   int64          // text messages only
	text       string         // text messages only
	media      *MediaInfo     // optional photo on a text message
	service    *ServiceAction // set for service messages
	recipients []int64        // must include the sender for text messages
	replyTo    int64          // global id of the message this one answers, 0 for none
	fwdFrom    int64          // forwards: author of the original
	fwdDate    *time.Time     // forwards: when the original was written
	webpage    *Webpage       // text messages: the link preview
}

// deliver stores the message and returns one delivery per recipient, the sender's first when present.
// For a repeated text message (same sender and random id) it returns only the sender's original delivery and duplicate=true.
func deliver(ctx context.Context, tx pgx.Tx, m outMsg) (deliveries []Delivery, duplicate bool, err error) {
	var msgID int64
	var created time.Time
	var svc []byte
	if m.service != nil {
		if svc, err = json.Marshal(m.service); err != nil {
			return nil, false, err
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO messages (chat_id, sender_id, random_id, body, kind, service, reply_to_id) VALUES ($1, $2, 0, '', 'service', $3, NULLIF($4, 0::bigint))
			RETURNING id, created_at`, m.chatID, m.sender, svc, m.replyTo).Scan(&msgID, &created)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO messages (chat_id, sender_id, random_id, body, kind, media_id, reply_to_id, fwd_from_id, fwd_date, webpage)
			VALUES ($1, $2, $3, $4, 'text', $5, NULLIF($6, 0::bigint), NULLIF($7, 0::bigint), $8, $9)
			ON CONFLICT (sender_id, random_id) WHERE kind = 'text' DO NOTHING
			RETURNING id, created_at`, m.chatID, m.sender, m.randomID, m.text, mediaIDOrNil(m.media), m.replyTo, m.fwdFrom, m.fwdDate, m.webpage).Scan(&msgID, &created)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return existingDelivery(ctx, tx, m)
	}
	if err != nil {
		return nil, false, err
	}

	order := append([]int64(nil), m.recipients...)
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	pts := make(map[int64]int, len(order))
	for _, uid := range order {
		p, err := allocPts(ctx, tx, uid)
		if err != nil {
			return nil, false, err
		}
		pts[uid] = p
		if _, err := tx.Exec(ctx, `INSERT INTO mailbox (user_id, box_id, message_id, chat_id) VALUES ($1, $2, $3, $4)`, uid, p, msgID, m.chatID); err != nil {
			return nil, false, err
		}
		if err := logEvent(ctx, tx, uid, p, "new_message", map[string]any{"message_id": msgID}); err != nil {
			return nil, false, err
		}
	}
	// Sender first, so callers can answer the requester with deliveries[0].
	ordered := make([]int64, 0, len(m.recipients))
	for _, uid := range m.recipients {
		if uid == m.sender {
			ordered = append(ordered, uid)
		}
	}
	for _, uid := range m.recipients {
		if uid != m.sender {
			ordered = append(ordered, uid)
		}
	}
	for _, uid := range ordered {
		row := msgRow{box: pts[uid], chatID: m.chatID, chatType: m.chatType, otherID: privateOther(m, uid), sender: m.sender, text: m.text, created: created, service: svc, media: m.media,
			fwdDate: m.fwdDate}
		if m.webpage != nil {
			row.webpage, _ = json.Marshal(m.webpage)
		}
		if m.fwdFrom != 0 {
			row.fwdFrom = &m.fwdFrom
		}
		if m.replyTo != 0 {
			if row.replyBox, err = boxOf(ctx, tx, uid, m.replyTo); err != nil {
				return nil, false, err
			}
		}
		msg := row.render(uid)
		deliveries = append(deliveries, Delivery{UserID: uid, Event: Event{Type: "new_message", Pts: pts[uid], Message: &msg}})
	}
	return deliveries, false, nil
}

// boxOf returns the user's mailbox id for a global message id, or 0 if they do not hold it.
func boxOf(ctx context.Context, q queryer, userID, messageID int64) (int, error) {
	var box int
	err := q.QueryRow(ctx, `SELECT box_id FROM mailbox WHERE user_id = $1 AND message_id = $2`, userID, messageID).Scan(&box)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return box, err
}

// messageAt returns the global message id behind a user's mailbox id in a chat.
func messageAt(ctx context.Context, q queryer, userID, chatID int64, box int) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, `SELECT message_id FROM mailbox WHERE user_id = $1 AND chat_id = $2 AND box_id = $3`, userID, chatID, box).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrMessageNotFound
	}
	return id, err
}

// previewFor drops the link preview from messages that carry their own media.
func previewFor(w *Webpage, media *MediaInfo) *Webpage {
	if media != nil {
		return nil
	}
	return w
}

// replyTarget resolves the sender's mailbox id of a replied-to message in the chat; a missing one means no reply.
func replyTarget(ctx context.Context, q queryer, sender, chatID int64, box int) (int64, error) {
	if box <= 0 {
		return 0, nil
	}
	id, err := messageAt(ctx, q, sender, chatID, box)
	if errors.Is(err, ErrMessageNotFound) {
		return 0, nil
	}
	return id, err
}

func mediaIDOrNil(m *MediaInfo) any {
	if m == nil {
		return nil
	}
	return m.ID
}

func privateOther(m outMsg, viewer int64) int64 {
	if m.chatType != chatPrivate {
		return 0
	}
	for _, uid := range m.recipients {
		if uid != viewer {
			return uid
		}
	}
	return 0
}

func existingDelivery(ctx context.Context, tx pgx.Tx, m outMsg) ([]Delivery, bool, error) {
	row := msgRow{chatID: m.chatID, chatType: m.chatType, otherID: privateOther(m, m.sender), sender: m.sender}
	var mc mediaCols
	err := tx.QueryRow(ctx, `
		SELECT mb.box_id, m.body, m.created_at, m.edited_at, `+mediaSelect+`, `+msgExtraSelect("m.sender_id")+`
		FROM messages m JOIN mailbox mb ON mb.message_id = m.id AND mb.user_id = m.sender_id `+mediaJoin+`
		WHERE m.sender_id = $1 AND m.random_id = $2 AND m.kind = 'text'`, m.sender, m.randomID).
		Scan(append([]any{&row.box, &row.text, &row.created, &row.edited, &mc.id, &mc.kind, &mc.w, &mc.h, &mc.size, &mc.name, &mc.mime, &mc.duration, &mc.thumb, &mc.attrs}, row.extraDest()...)...)
	if err != nil {
		return nil, false, err
	}
	row.media = mc.info()
	msg := row.render(m.sender)
	return []Delivery{{UserID: m.sender, Event: Event{Type: "new_message", Pts: row.box, Message: &msg}}}, true, nil
}

// SendExtras are the optional parts of a new message.
type SendExtras struct {
	ReplyBox int      // the sender's mailbox id of the message being answered; an unknown one is ignored
	Webpage  *Webpage // link preview for a text message without media
}

// SendPrivate stores a text message between two users and returns the sender's delivery first.
func (s *Store) SendPrivate(ctx context.Context, sender, recipient, randomID int64, text string, mediaID int64, x SendExtras) ([]Delivery, bool, error) {
	if sender == recipient {
		return nil, false, ErrSelfMessage
	}
	media, err := s.ownedMedia(ctx, sender, mediaID)
	if err != nil {
		return nil, false, err
	}
	if text == "" && media == nil {
		return nil, false, ErrEmptyMessage
	}
	if err := checkMessageText(text, media != nil); err != nil {
		return nil, false, err
	}
	ok, err := s.userExists(ctx, recipient)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, ErrUserNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)
	chatID, err := getOrCreatePrivateChat(ctx, tx, sender, recipient)
	if err != nil {
		return nil, false, err
	}
	replyTo, err := replyTarget(ctx, tx, sender, chatID, x.ReplyBox)
	if err != nil {
		return nil, false, err
	}
	ds, dup, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatPrivate, sender: sender, randomID: randomID, text: text, media: media, recipients: []int64{sender, recipient}, replyTo: replyTo, webpage: previewFor(x.Webpage, media)})
	if err != nil {
		return nil, false, err
	}
	return ds, dup, tx.Commit(ctx)
}

// SendGroup stores a text message in a group for every active member.
func (s *Store) SendGroup(ctx context.Context, sender, chatID, randomID int64, text string, mediaID int64, x SendExtras) ([]Delivery, bool, error) {
	media, err := s.ownedMedia(ctx, sender, mediaID)
	if err != nil {
		return nil, false, err
	}
	if text == "" && media == nil {
		return nil, false, ErrEmptyMessage
	}
	if err := checkMessageText(text, media != nil); err != nil {
		return nil, false, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)
	if err := requireActiveGroupMember(ctx, tx, chatID, sender); err != nil {
		return nil, false, err
	}
	members, err := activeMembers(ctx, tx, chatID)
	if err != nil {
		return nil, false, err
	}
	replyTo, err := replyTarget(ctx, tx, sender, chatID, x.ReplyBox)
	if err != nil {
		return nil, false, err
	}
	ds, dup, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatGroup, sender: sender, randomID: randomID, text: text, media: media, recipients: members, replyTo: replyTo, webpage: previewFor(x.Webpage, media)})
	if err != nil {
		return nil, false, err
	}
	return ds, dup, tx.Commit(ctx)
}

type rowQuerier interface {
	queryer
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func activeMembers(ctx context.Context, q rowQuerier, chatID int64) ([]int64, error) {
	rows, err := q.Query(ctx, `SELECT user_id FROM chat_members WHERE chat_id = $1 AND left_at IS NULL ORDER BY user_id`, chatID)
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

// requireActiveGroupMember returns ErrChatNotFound for unknown or non-group chats and ErrNotMember for outsiders.
func requireActiveGroupMember(ctx context.Context, q queryer, chatID, userID int64) error {
	var typ string
	err := q.QueryRow(ctx, `SELECT type FROM chats WHERE id = $1`, chatID).Scan(&typ)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && typ != chatGroup) {
		return ErrChatNotFound
	}
	if err != nil {
		return err
	}
	var active bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM chat_members WHERE chat_id = $1 AND user_id = $2 AND left_at IS NULL)`, chatID, userID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return ErrNotMember
	}
	return nil
}

// resolveChat maps a peer to its chat id, checking that the viewer belongs to it (former group members may still read).
func resolveChat(ctx context.Context, q queryer, viewer int64, peer Peer) (int64, error) {
	if peer.Type == "user" {
		return privateChatID(ctx, q, viewer, peer.ID)
	}
	var typ string
	err := q.QueryRow(ctx, `SELECT c.type FROM chats c JOIN chat_members cm ON cm.chat_id = c.id AND cm.user_id = $2 WHERE c.id = $1`, peer.ID, viewer).Scan(&typ)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotMember
	}
	if err != nil {
		return 0, err
	}
	if typ != chatGroup {
		return 0, ErrChatNotFound
	}
	return peer.ID, nil
}

func (s *Store) History(ctx context.Context, viewer int64, peer Peer, offsetID, limit int) ([]Message, error) {
	chatID, err := resolveChat(ctx, s.pool, viewer, peer)
	if errors.Is(err, ErrNotFound) {
		return []Message{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT mb.box_id, m.sender_id, m.body, m.created_at, m.edited_at, m.service, `+mediaSelect+`, `+msgExtraSelect("$1")+`
		FROM mailbox mb JOIN messages m ON m.id = mb.message_id `+mediaJoin+`
		WHERE mb.user_id = $1 AND mb.chat_id = $2 AND ($3 = 0 OR mb.box_id < $3)
		ORDER BY mb.box_id DESC LIMIT $4`, viewer, chatID, offsetID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	typ, other := chatGroup, int64(0)
	if peer.Type == "user" {
		typ, other = chatPrivate, peer.ID
	}
	out := []Message{}
	for rows.Next() {
		r := msgRow{chatID: chatID, chatType: typ, otherID: other}
		var mc mediaCols
		if err := rows.Scan(append([]any{&r.box, &r.sender, &r.text, &r.created, &r.edited, &r.service, &mc.id, &mc.kind, &mc.w, &mc.h, &mc.size, &mc.name, &mc.mime, &mc.duration, &mc.thumb, &mc.attrs}, r.extraDest()...)...); err != nil {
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

func (s *Store) Dialogs(ctx context.Context, viewer int64, limit int) ([]Dialog, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.type,
		       COALESCE((SELECT o.user_id FROM chat_members o WHERE c.type = 'private' AND o.chat_id = c.id AND o.user_id <> cm.user_id LIMIT 1), 0) AS other_id,
		       top.box_id, m.sender_id, m.body, m.created_at, m.edited_at, m.service, `+mediaSelect+`, `+msgExtraSelect("cm.user_id")+`,
		       (SELECT count(*) FROM mailbox mb JOIN messages mm ON mm.id = mb.message_id
		         WHERE mb.user_id = cm.user_id AND mb.chat_id = c.id AND mm.sender_id <> cm.user_id AND mm.kind = 'text'
		           AND mb.message_id > cm.read_message_id) AS unread,
		       COALESCE((SELECT max(mb.box_id) FROM mailbox mb
		         WHERE mb.user_id = cm.user_id AND mb.chat_id = c.id AND mb.message_id <= cm.read_message_id), 0) AS read_in,
		       COALESCE((SELECT max(mb.box_id) FROM mailbox mb
		         JOIN messages mm ON mm.id = mb.message_id
		         JOIN chat_members o ON o.chat_id = c.id AND o.user_id <> cm.user_id
		         WHERE c.type = 'private' AND mb.user_id = cm.user_id AND mb.chat_id = c.id AND mm.sender_id = cm.user_id
		           AND mb.message_id <= o.read_message_id), 0) AS read_out
		FROM chat_members cm
		JOIN chats c ON c.id = cm.chat_id
		JOIN LATERAL (SELECT box_id, message_id FROM mailbox
		              WHERE user_id = cm.user_id AND chat_id = c.id ORDER BY box_id DESC LIMIT 1) top ON true
		JOIN messages m ON m.id = top.message_id `+mediaJoin+`
		WHERE cm.user_id = $1
		ORDER BY top.box_id DESC LIMIT $2`, viewer, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Dialog{}
	for rows.Next() {
		var d Dialog
		var chatID, other int64
		var typ string
		r := msgRow{}
		var mc mediaCols
		dest := append([]any{&chatID, &typ, &other, &r.box, &r.sender, &r.text, &r.created, &r.edited, &r.service, &mc.id, &mc.kind, &mc.w, &mc.h, &mc.size, &mc.name, &mc.mime, &mc.duration, &mc.thumb, &mc.attrs}, r.extraDest()...)
		if err := rows.Scan(append(dest, &d.UnreadCount, &d.ReadInboxMaxID, &d.ReadOutboxMaxID)...); err != nil {
			return nil, err
		}
		r.media = mc.info()
		r.chatID, r.chatType, r.otherID = chatID, typ, other
		d.TopMessage = r.render(viewer)
		d.Peer = d.TopMessage.Peer
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	tops := make([]*Message, len(out))
	for i := range out {
		tops[i] = &out[i].TopMessage
	}
	if err := s.attachReactions(ctx, viewer, tops...); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) State(ctx context.Context, userID int64) (int, error) {
	var pts int
	err := s.pool.QueryRow(ctx, `SELECT pts FROM user_state WHERE user_id = $1`, userID).Scan(&pts)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return pts, err
}

func (s *Store) unreadCount(ctx context.Context, q queryer, userID, chatID int64) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT count(*) FROM mailbox mb
		JOIN messages m ON m.id = mb.message_id
		JOIN chat_members cm ON cm.chat_id = mb.chat_id AND cm.user_id = mb.user_id
		WHERE mb.user_id = $1 AND mb.chat_id = $2 AND m.sender_id <> $1 AND m.kind = 'text' AND mb.message_id > cm.read_message_id`, userID, chatID).Scan(&n)
	return n, err
}

type readPayload struct {
	ChatID   int64  `json:"chat_id"`
	PeerType string `json:"peer_type"`
	PeerID   int64  `json:"peer_id"`
	UpTo     int64  `json:"up_to"`
}

func (p readPayload) peer() Peer {
	if p.PeerType == "chat" {
		return Peer{Type: "chat", ID: p.PeerID}
	}
	return Peer{Type: "user", ID: p.PeerID}
}

// MarkRead advances the reader's read pointer up to the given mailbox id.
// It returns a read_inbox delivery for the reader and, in private chats, a read_outbox delivery for the peer;
// it returns nothing if the pointer did not advance.
func (s *Store) MarkRead(ctx context.Context, reader int64, peer Peer, maxBoxID int) ([]Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	chatID, err := resolveChat(ctx, tx, reader, peer)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var upTo int64
	err = tx.QueryRow(ctx, `
		SELECT message_id FROM mailbox WHERE user_id = $1 AND chat_id = $2 AND box_id <= $3
		ORDER BY box_id DESC LIMIT 1`, reader, chatID, maxBoxID).Scan(&upTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	tag, err := tx.Exec(ctx, `UPDATE chat_members SET read_message_id = $3 WHERE chat_id = $1 AND user_id = $2 AND read_message_id < $3`, chatID, reader, upTo)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, nil
	}

	private := peer.Type == "user"
	order := []int64{reader}
	if private {
		order = append(order, peer.ID)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	pts := map[int64]int{}
	for _, uid := range order {
		p, err := allocPts(ctx, tx, uid)
		if err != nil {
			return nil, err
		}
		pts[uid] = p
		kind, evPeer := "read_inbox", peer
		if uid != reader {
			kind, evPeer = "read_outbox", Peer{Type: "user", ID: reader}
		}
		if err := logEvent(ctx, tx, uid, p, kind, readPayload{ChatID: chatID, PeerType: evPeer.Type, PeerID: evPeer.ID, UpTo: upTo}); err != nil {
			return nil, err
		}
	}
	inboxMax, err := maxBox(ctx, tx, reader, chatID, upTo, false)
	if err != nil {
		return nil, err
	}
	unread, err := s.unreadCount(ctx, tx, reader, chatID)
	if err != nil {
		return nil, err
	}
	out := []Delivery{{UserID: reader, Event: Event{Type: "read_inbox", Pts: pts[reader], Peer: &Peer{Type: peer.Type, ID: peer.ID}, MaxID: inboxMax, StillUnread: unread}}}
	if private {
		outboxMax, err := maxBox(ctx, tx, peer.ID, chatID, upTo, true)
		if err != nil {
			return nil, err
		}
		out = append(out, Delivery{UserID: peer.ID, Event: Event{Type: "read_outbox", Pts: pts[peer.ID], Peer: &Peer{Type: "user", ID: reader}, MaxID: outboxMax}})
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// maxBox returns the highest mailbox id of userID up to global message upTo; ownOnly restricts to messages they sent.
func maxBox(ctx context.Context, q queryer, userID, chatID, upTo int64, ownOnly bool) (int, error) {
	var box int
	err := q.QueryRow(ctx, `
		SELECT COALESCE(max(mb.box_id), 0) FROM mailbox mb JOIN messages m ON m.id = mb.message_id
		WHERE mb.user_id = $1 AND mb.chat_id = $2 AND mb.message_id <= $3 AND (NOT $4 OR m.sender_id = $1)`,
		userID, chatID, upTo, ownOnly).Scan(&box)
	return box, err
}

// Difference returns the user's events with pts greater than fromPts, oldest first.
func (s *Store) Difference(ctx context.Context, userID int64, fromPts, limit int) ([]Event, bool, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT pts, kind, payload FROM update_log WHERE user_id = $1 AND pts > $2 ORDER BY pts LIMIT $3`, userID, fromPts, limit+1)
	if err != nil {
		return nil, false, err
	}
	type raw struct {
		pts     int
		kind    string
		payload []byte
	}
	var logs []raw
	for rows.Next() {
		var r raw
		if err := rows.Scan(&r.pts, &r.kind, &r.payload); err != nil {
			rows.Close()
			return nil, false, err
		}
		logs = append(logs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(logs) > limit
	if more {
		logs = logs[:limit]
	}
	events := make([]Event, 0, len(logs))
	for _, r := range logs {
		switch r.kind {
		case "new_message", "edit_message", "message_reactions":
			var p struct {
				MessageID int64 `json:"message_id"`
			}
			if err := json.Unmarshal(r.payload, &p); err != nil {
				return nil, false, err
			}
			m, err := s.messageFor(ctx, userID, p.MessageID)
			if errors.Is(err, ErrNotFound) {
				continue // deleted since; the later delete_messages event covers it
			}
			if err != nil {
				return nil, false, err
			}
			events = append(events, Event{Type: r.kind, Pts: r.pts, Message: &m})
		case "delete_messages":
			var p struct {
				BoxIDs []int `json:"box_ids"`
			}
			if err := json.Unmarshal(r.payload, &p); err != nil {
				return nil, false, err
			}
			events = append(events, Event{Type: "delete_messages", Pts: r.pts, Ids: p.BoxIDs})
		case "pinned_messages":
			ev, err := s.pinnedEvent(ctx, userID, r.pts, r.payload)
			if err != nil {
				return nil, false, err
			}
			if ev != nil {
				events = append(events, *ev)
			}
		case "read_inbox", "read_outbox":
			var p readPayload
			if err := json.Unmarshal(r.payload, &p); err != nil {
				return nil, false, err
			}
			box, err := maxBox(ctx, s.pool, userID, p.ChatID, p.UpTo, r.kind == "read_outbox")
			if err != nil {
				return nil, false, err
			}
			peer := p.peer()
			ev := Event{Type: r.kind, Pts: r.pts, Peer: &peer, MaxID: box}
			if r.kind == "read_inbox" {
				if ev.StillUnread, err = s.unreadCount(ctx, s.pool, userID, p.ChatID); err != nil {
					return nil, false, err
				}
			}
			events = append(events, ev)
		}
	}
	return events, more, nil
}

func (s *Store) messageFor(ctx context.Context, viewer, messageID int64) (Message, error) {
	r := msgRow{}
	var mc mediaCols
	err := s.pool.QueryRow(ctx, `
		SELECT mb.box_id, m.chat_id, c.type, m.sender_id, m.body, m.created_at, m.edited_at, m.service,
		       COALESCE((SELECT o.user_id FROM chat_members o WHERE c.type = 'private' AND o.chat_id = m.chat_id AND o.user_id <> $1 LIMIT 1), 0),
		       `+mediaSelect+`, `+msgExtraSelect("$1")+`
		FROM mailbox mb JOIN messages m ON m.id = mb.message_id JOIN chats c ON c.id = m.chat_id `+mediaJoin+`
		WHERE mb.user_id = $1 AND mb.message_id = $2`, viewer, messageID).
		Scan(append([]any{&r.box, &r.chatID, &r.chatType, &r.sender, &r.text, &r.created, &r.edited, &r.service, &r.otherID, &mc.id, &mc.kind, &mc.w, &mc.h, &mc.size, &mc.name, &mc.mime, &mc.duration, &mc.thumb, &mc.attrs}, r.extraDest()...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	r.media = mc.info()
	m := r.render(viewer)
	if err := s.attachReactions(ctx, viewer, &m); err != nil {
		return Message{}, err
	}
	return m, nil
}
