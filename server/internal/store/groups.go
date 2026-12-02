package store

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const MaxGroupMembers = 200

var (
	ErrForbidden     = errors.New("forbidden")
	ErrAlreadyMember = errors.New("already a member")
	ErrGroupFull     = errors.New("group is full")
	ErrTooFewUsers   = errors.New("a group needs at least one other member")
)

type ChatInfo struct {
	ID                int64  `json:"id"`
	Title             string `json:"title"`
	ParticipantsCount int    `json:"participants_count"`
	Version           int    `json:"version"`
	CreatorID         int64  `json:"creator_id"`
	Date              int64  `json:"date"`
	Left              bool   `json:"left"`
	AvatarID          int64  `json:"avatar_id,omitempty"`
}

type Member struct {
	UserID   int64  `json:"user_id"`
	Role     string `json:"role"`
	JoinedAt int64  `json:"joined_at"`
}

// lockGroup serializes membership changes on one group and returns its creator.
func lockGroup(ctx context.Context, tx pgx.Tx, chatID int64) (creator int64, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(created_by, 0) FROM chats WHERE id = $1 AND type = 'group' FOR UPDATE`, chatID).Scan(&creator)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrChatNotFound
	}
	return creator, err
}

func (s *Store) CreateGroup(ctx context.Context, creator int64, title string, userIDs []int64) (int64, []Delivery, error) {
	seen := map[int64]bool{creator: true}
	members := []int64{creator}
	for _, id := range userIDs {
		if !seen[id] {
			seen[id] = true
			members = append(members, id)
		}
	}
	if len(members) < 2 {
		return 0, nil, ErrTooFewUsers
	}
	if len(members) > MaxGroupMembers {
		return 0, nil, ErrGroupFull
	}
	var found int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE id = ANY($1)`, members).Scan(&found); err != nil {
		return 0, nil, err
	}
	if found != len(members) {
		return 0, nil, ErrUserNotFound
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback(ctx)
	var chatID int64
	if err := tx.QueryRow(ctx, `INSERT INTO chats (type, title, created_by) VALUES ('group', $1, $2) RETURNING id`, title, creator).Scan(&chatID); err != nil {
		return 0, nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO chat_members (chat_id, user_id) SELECT $1, unnest($2::bigint[])`, chatID, members); err != nil {
		return 0, nil, err
	}
	sort.Slice(members, func(i, j int) bool { return members[i] < members[j] })
	ds, _, err := deliver(ctx, tx, outMsg{
		chatID: chatID, chatType: chatGroup, sender: creator, recipients: members,
		service: &ServiceAction{Type: "chat_create", Title: title, UserIDs: members},
	})
	if err != nil {
		return 0, nil, err
	}
	return chatID, ds, tx.Commit(ctx)
}

func (s *Store) RenameGroup(ctx context.Context, actor, chatID int64, title string) ([]Delivery, error) {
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
	if _, err := tx.Exec(ctx, `UPDATE chats SET title = $2, version = version + 1 WHERE id = $1`, chatID, title); err != nil {
		return nil, err
	}
	members, err := activeMembers(ctx, tx, chatID)
	if err != nil {
		return nil, err
	}
	ds, _, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatGroup, sender: actor, recipients: members,
		service: &ServiceAction{Type: "chat_edit_title", Title: title}})
	if err != nil {
		return nil, err
	}
	return ds, tx.Commit(ctx)
}

func (s *Store) AddGroupMember(ctx context.Context, actor, chatID, userID int64) ([]Delivery, error) {
	ok, err := s.userExists(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrUserNotFound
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
	members, err := activeMembers(ctx, tx, chatID)
	if err != nil {
		return nil, err
	}
	for _, m := range members {
		if m == userID {
			return nil, ErrAlreadyMember
		}
	}
	if len(members) >= MaxGroupMembers {
		return nil, ErrGroupFull
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO chat_members (chat_id, user_id) VALUES ($1, $2)
		ON CONFLICT (chat_id, user_id) DO UPDATE SET left_at = NULL, joined_at = now()`, chatID, userID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET version = version + 1 WHERE id = $1`, chatID); err != nil {
		return nil, err
	}
	members = append(members, userID)
	ds, _, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatGroup, sender: actor, recipients: members,
		service: &ServiceAction{Type: "chat_add_user", UserIDs: []int64{userID}}})
	if err != nil {
		return nil, err
	}
	return ds, tx.Commit(ctx)
}

// RemoveGroupMember removes userID; anyone may remove themselves, only the creator may remove others.
// The removed user still receives the service message, so their client learns they are out.
func (s *Store) RemoveGroupMember(ctx context.Context, actor, chatID, userID int64) ([]Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	creator, err := lockGroup(ctx, tx, chatID)
	if err != nil {
		return nil, err
	}
	if err := requireActiveGroupMember(ctx, tx, chatID, actor); err != nil {
		return nil, err
	}
	if actor != userID && actor != creator {
		return nil, ErrForbidden
	}
	members, err := activeMembers(ctx, tx, chatID)
	if err != nil {
		return nil, err
	}
	present := false
	for _, m := range members {
		present = present || m == userID
	}
	if !present {
		return nil, ErrNotMember
	}
	ds, _, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatGroup, sender: actor, recipients: members,
		service: &ServiceAction{Type: "chat_delete_user", UserID: userID}})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE chat_members SET left_at = now() WHERE chat_id = $1 AND user_id = $2`, chatID, userID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET version = version + 1 WHERE id = $1`, chatID); err != nil {
		return nil, err
	}
	return ds, tx.Commit(ctx)
}

func (s *Store) GroupMembers(ctx context.Context, viewer, chatID int64) ([]Member, error) {
	if err := requireActiveGroupMember(ctx, s.pool, chatID, viewer); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT cm.user_id, cm.user_id = COALESCE(c.created_by, 0), cm.joined_at
		FROM chat_members cm JOIN chats c ON c.id = cm.chat_id
		WHERE cm.chat_id = $1 AND cm.left_at IS NULL ORDER BY cm.joined_at, cm.user_id`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		var m Member
		var creator bool
		var joined time.Time
		if err := rows.Scan(&m.UserID, &creator, &joined); err != nil {
			return nil, err
		}
		m.Role, m.JoinedAt = "member", joined.Unix()
		if creator {
			m.Role = "creator"
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ChatInfosForViewers describes the given groups once per viewer (only Left differs between viewers).
func (s *Store) ChatInfosForViewers(ctx context.Context, chatIDs, viewers []int64) (map[int64][]ChatInfo, error) {
	out := make(map[int64][]ChatInfo, len(viewers))
	if len(chatIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT c.id, c.title, c.version, COALESCE(c.created_by, 0), c.created_at, COALESCE(c.avatar_id, 0),
		       (SELECT count(*) FROM chat_members m WHERE m.chat_id = c.id AND m.left_at IS NULL)
		FROM chats c WHERE c.id = ANY($1) AND c.type = 'group' ORDER BY c.id`, chatIDs)
	if err != nil {
		return nil, err
	}
	var base []ChatInfo
	for rows.Next() {
		var ci ChatInfo
		var created time.Time
		if err := rows.Scan(&ci.ID, &ci.Title, &ci.Version, &ci.CreatorID, &created, &ci.AvatarID, &ci.ParticipantsCount); err != nil {
			rows.Close()
			return nil, err
		}
		ci.Date = created.Unix()
		base = append(base, ci)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	left := map[[2]int64]bool{}
	lrows, err := s.pool.Query(ctx, `SELECT user_id, chat_id FROM chat_members WHERE chat_id = ANY($1) AND user_id = ANY($2) AND left_at IS NOT NULL`, chatIDs, viewers)
	if err != nil {
		return nil, err
	}
	defer lrows.Close()
	for lrows.Next() {
		var u, c int64
		if err := lrows.Scan(&u, &c); err != nil {
			return nil, err
		}
		left[[2]int64{u, c}] = true
	}
	if err := lrows.Err(); err != nil {
		return nil, err
	}
	for _, v := range viewers {
		for _, ci := range base {
			ci.Left = left[[2]int64{v, ci.ID}]
			out[v] = append(out[v], ci)
		}
	}
	return out, nil
}

// MemberChatIDs returns the subset of chatIDs the user belongs to (including groups they left).
func (s *Store) MemberChatIDs(ctx context.Context, userID int64, chatIDs []int64) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT cm.chat_id FROM chat_members cm JOIN chats c ON c.id = cm.chat_id
		WHERE cm.user_id = $1 AND cm.chat_id = ANY($2) AND c.type = 'group' ORDER BY cm.chat_id`, userID, chatIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
