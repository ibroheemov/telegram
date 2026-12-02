package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const MaxCaptionRunes = 1024

var (
	ErrMediaNotFound = errors.New("media not found")
	ErrEmptyMessage  = errors.New("message needs text or media")
	ErrTextTooLong   = errors.New("text too long")
)

type Media struct {
	ID          int64
	OwnerID     int64
	Kind        string
	ContentType string
	Size        int64
	Width       int
	Height      int
	StorageKey  string
	FileName    string
	Duration    int
	ThumbID     int64
	Attrs       MediaAttrs
	CreatedAt   time.Time
}

// MediaAttrs are the kind-specific details stored with a file.
type MediaAttrs struct {
	Voice     bool   `json:"voice,omitempty"`     // audio recorded as a voice message
	Round     bool   `json:"round,omitempty"`     // video recorded as a round video message
	Waveform  []byte `json:"waveform,omitempty"`  // voice messages: the client's packed 5-bit waveform
	Title     string `json:"title,omitempty"`     // music
	Performer string `json:"performer,omitempty"` // music
}

// MediaInfo is what messages carry about their attachment.
type MediaInfo struct {
	Type   string `json:"type"`
	ID     int64  `json:"id"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Size   int64  `json:"size"`
	// Set for videos and documents.
	Name     string `json:"name,omitempty"`
	Mime     string `json:"mime,omitempty"`
	Duration int    `json:"duration,omitempty"`
	ThumbID  int64  `json:"thumb_id,omitempty"`
	MediaAttrs
}

// Info describes the media the way messages carry it.
func (m Media) Info() *MediaInfo {
	i := &MediaInfo{Type: m.Kind, ID: m.ID, Width: m.Width, Height: m.Height, Size: m.Size}
	if m.Kind != "photo" {
		i.Name, i.Mime, i.Duration, i.ThumbID = m.FileName, m.ContentType, m.Duration, m.ThumbID
		i.MediaAttrs = m.Attrs
	}
	return i
}

// mediaCols is the nullable column set produced by LEFT JOIN media md ON md.id = m.media_id.
type mediaCols struct {
	id         *int64
	kind       *string
	w, h       *int
	size       *int64
	name, mime *string
	duration   *int
	thumb      *int64
	attrs      []byte
}

func (c mediaCols) info() *MediaInfo {
	if c.id == nil {
		return nil
	}
	m := Media{ID: *c.id, Kind: *c.kind, Width: *c.w, Height: *c.h, Size: *c.size, FileName: *c.name, ContentType: *c.mime, Duration: *c.duration, ThumbID: *c.thumb}
	_ = json.Unmarshal(c.attrs, &m.Attrs)
	return m.Info()
}

const mediaSelect = `md.id, md.kind, md.width, md.height, md.size, md.file_name, md.content_type, md.duration, COALESCE(md.thumb_id, 0), md.attrs`
const mediaJoin = `LEFT JOIN media md ON md.id = m.media_id`

func (s *Store) CreateMedia(ctx context.Context, m Media) (Media, error) {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO media (owner_id, kind, content_type, size, width, height, storage_key, file_name, duration, thumb_id, attrs)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, 0::bigint), $11) RETURNING id, created_at`,
		m.OwnerID, m.Kind, m.ContentType, m.Size, m.Width, m.Height, m.StorageKey, m.FileName, m.Duration, m.ThumbID, m.Attrs).Scan(&m.ID, &m.CreatedAt)
	return m, err
}

func (s *Store) DeleteMedia(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM media WHERE id = $1`, id)
	return err
}

func (s *Store) GetMedia(ctx context.Context, id int64) (Media, error) {
	var m Media
	err := s.pool.QueryRow(ctx, `
		SELECT id, owner_id, kind, content_type, size, width, height, storage_key, file_name, duration, COALESCE(thumb_id, 0), attrs, created_at FROM media WHERE id = $1`, id).
		Scan(&m.ID, &m.OwnerID, &m.Kind, &m.ContentType, &m.Size, &m.Width, &m.Height, &m.StorageKey, &m.FileName, &m.Duration, &m.ThumbID, &m.Attrs, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, ErrMediaNotFound
	}
	return m, err
}

// CanReadMedia reports whether the user uploaded the media or holds a message that carries it.
func (s *Store) CanReadMedia(ctx context.Context, userID, mediaID int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM media md WHERE md.id = $2 AND (
				md.owner_id = $1
				OR EXISTS (SELECT 1 FROM users u WHERE u.avatar_id = md.id)
				OR EXISTS (SELECT 1 FROM chats c WHERE c.avatar_id = md.id)
				OR EXISTS (SELECT 1 FROM link_previews lp WHERE lp.photo_id = md.id)
				OR EXISTS (
					SELECT 1 FROM messages m JOIN mailbox mb ON mb.message_id = m.id AND mb.user_id = $1
					WHERE m.media_id = md.id)))`, userID, mediaID).Scan(&ok)
	return ok, err
}

// ownedMedia loads the media a user is about to send; it must be theirs.
func (s *Store) ownedMedia(ctx context.Context, ownerID, mediaID int64) (*MediaInfo, error) {
	if mediaID == 0 {
		return nil, nil
	}
	m, err := s.GetMedia(ctx, mediaID)
	if err != nil {
		return nil, err
	}
	if m.OwnerID != ownerID {
		return nil, ErrMediaNotFound
	}
	return m.Info(), nil
}

func checkMessageText(text string, hasMedia bool) error {
	limit := 4096
	if hasMedia {
		limit = MaxCaptionRunes
	}
	if utf8.RuneCountInString(text) > limit {
		return ErrTextTooLong
	}
	return nil
}
