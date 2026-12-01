package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Webpage is the link preview shown under a text message.
type Webpage struct {
	URL         string `json:"url"`
	SiteName    string `json:"site_name,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	PhotoID     int64  `json:"photo_id,omitempty"`
	PhotoW      int    `json:"photo_w,omitempty"`
	PhotoH      int    `json:"photo_h,omitempty"`
}

// CachedPreview returns the stored preview for a URL. found is false when the URL was never fetched;
// a nil page with found=true means the page has no preview.
func (s *Store) CachedPreview(ctx context.Context, url string) (page *Webpage, found bool, err error) {
	var data []byte
	err = s.pool.QueryRow(ctx, `SELECT data FROM link_previews WHERE url = $1 AND fetched_at > now() - interval '1 day'`, url).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var w Webpage
	if err := json.Unmarshal(data, &w); err != nil || w.URL == "" {
		return nil, true, nil
	}
	return &w, true, nil
}

// SavePreview stores what a URL offers; nil records that it has no preview, so it is not fetched again soon.
func (s *Store) SavePreview(ctx context.Context, url string, page *Webpage) error {
	data := []byte("{}")
	var photoID *int64
	if page != nil {
		if page.PhotoID != 0 {
			photoID = &page.PhotoID
		}
		var err error
		if data, err = json.Marshal(page); err != nil {
			return err
		}
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO link_previews (url, data, photo_id) VALUES ($1, $2, $3)
		ON CONFLICT (url) DO UPDATE SET data = EXCLUDED.data, photo_id = EXCLUDED.photo_id, fetched_at = now()`, url, data, photoID)
	return err
}
