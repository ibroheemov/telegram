package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"image"
	"net/http"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/linkpreview"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

// WithLinkPreviews replaces the fetcher used for link previews (tests use one that may reach localhost).
func WithLinkPreviews(f *linkpreview.Fetcher) Option {
	return func(s *Server) { s.previews = f }
}

var errNoPreview = errors.New("no preview")

// preview returns the preview for a URL, from the cache or by fetching the page (and its image) now.
// Pages without one are remembered as such. viewer owns a newly stored preview image.
func (s *Server) preview(ctx context.Context, viewer int64, rawURL string) (*store.Webpage, error) {
	u, err := linkpreview.Normalize(rawURL)
	if err != nil {
		return nil, errNoPreview
	}
	page, found, err := s.store.CachedPreview(ctx, u)
	if err != nil {
		return nil, err
	}
	if found {
		if page == nil {
			return nil, errNoPreview
		}
		return page, nil
	}
	fctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	p, err := s.previews.Fetch(fctx, u)
	if err != nil || p.Empty() {
		if ctx.Err() == nil { // a cancelled request says nothing about the page
			_ = s.store.SavePreview(ctx, u, nil)
		}
		return nil, errNoPreview
	}
	w := &store.Webpage{URL: p.URL, SiteName: p.SiteName, Title: p.Title, Description: p.Description}
	if p.ImageURL != "" {
		if photo, err := s.storePreviewImage(fctx, viewer, p.ImageURL); err == nil {
			w.PhotoID, w.PhotoW, w.PhotoH = photo.ID, photo.Width, photo.Height
		}
	}
	if err := s.store.SavePreview(ctx, u, w); err != nil {
		return nil, err
	}
	return w, nil
}

func (s *Server) storePreviewImage(ctx context.Context, owner int64, imageURL string) (store.Media, error) {
	data, err := s.previews.Image(ctx, imageURL)
	if err != nil {
		return store.Media{}, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") ||
		cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide || cfg.Width*cfg.Height > maxPhotoPixels {
		return store.Media{}, errNoPreview
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return store.Media{}, err
	}
	key := "previews/" + hex.EncodeToString(random[:])
	contentType := "image/" + format
	if err := s.media.Put(ctx, key, data, contentType); err != nil {
		return store.Media{}, err
	}
	m, err := s.store.CreateMedia(ctx, store.Media{OwnerID: owner, Kind: "photo", ContentType: contentType, Size: int64(len(data)),
		Width: cfg.Width, Height: cfg.Height, StorageKey: key})
	if err != nil {
		_ = s.media.Delete(ctx, key)
	}
	return m, err
}

// GET /v1/link-preview?url= returns {webpage} or 404 no_preview.
func (s *Server) handleLinkPreview(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	page, err := s.preview(r.Context(), p.UserID, r.URL.Query().Get("url"))
	if errors.Is(err, errNoPreview) {
		writeError(w, http.StatusNotFound, "no_preview", "the page has no preview")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"webpage": page})
}
