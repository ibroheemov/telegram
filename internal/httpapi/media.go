package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/storage"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

const (
	maxPhotoBytes  = 20 << 20
	maxPhotoSide   = 12000
	maxPhotoPixels = 60_000_000
)

// handleUploadPhoto stores the raw request body (a JPEG or PNG) and returns its id, to be attached to a message.
func (s *Server) handleUploadPhoto(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPhotoBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "photos are limited to 20 MB")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "could not read the upload")
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media", "only JPEG and PNG photos are supported")
		return
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPhotoSide || cfg.Height > maxPhotoSide || cfg.Width*cfg.Height > maxPhotoPixels {
		writeError(w, http.StatusBadRequest, "invalid_image", "the photo dimensions are not supported")
		return
	}

	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		s.fail(w, r, err)
		return
	}
	key := "photos/" + hex.EncodeToString(random[:])
	contentType := "image/" + format
	if err := s.media.Put(r.Context(), key, data, contentType); err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.store.CreateMedia(r.Context(), store.Media{
		OwnerID: p.UserID, Kind: "photo", ContentType: contentType, Size: int64(len(data)),
		Width: cfg.Width, Height: cfg.Height, StorageKey: key,
	})
	if err != nil {
		_ = s.media.Delete(r.Context(), key)
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, m.Info())
}

// handleGetMedia serves a photo, video or file to its uploader or to anyone who holds a message carrying it.
func (s *Server) handleGetMedia(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := mediaID(w, r)
	if !ok {
		return
	}
	s.serveMedia(w, r, p, id, false)
}

// handleGetThumb serves a video or file's preview image.
func (s *Server) handleGetThumb(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := mediaID(w, r)
	if !ok {
		return
	}
	s.serveMedia(w, r, p, id, true)
}

func mediaID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a positive integer")
		return 0, false
	}
	return id, true
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request, p auth.Principal, id int64, thumb bool) {
	ok, err := s.store.CanReadMedia(r.Context(), p.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		s.fail(w, r, store.ErrMediaNotFound)
		return
	}
	m, err := s.store.GetMedia(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if thumb {
		if m.ThumbID == 0 {
			s.fail(w, r, store.ErrMediaNotFound)
			return
		}
		if m, err = s.store.GetMedia(r.Context(), m.ThumbID); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	obj, err := s.media.Open(r.Context(), m.StorageKey)
	if errors.Is(err, storage.ErrNotFound) {
		s.fail(w, r, store.ErrMediaNotFound)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer obj.Close()
	w.Header().Set("Content-Type", m.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if m.Kind != "photo" {
		w.Header().Set("Content-Disposition", "attachment")
	}
	http.ServeContent(w, r, "", m.CreatedAt, obj)
}

var mimeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,126}/[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,126}$`)

// handleUploadFile stores a video, audio file or document streamed as the raw request body; the details come in the
// query string: mime, name, w, h, duration, thumb_id, and for audio voice=1, waveform (base64) or title and performer,
// for video round=1.
func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	q := r.URL.Query()
	kind := q.Get("kind")
	if kind != "video" && kind != "document" && kind != "audio" {
		writeError(w, http.StatusBadRequest, "invalid_kind", "kind must be video, audio or document")
		return
	}
	attrs, ok := uploadAttrs(w, q, kind)
	if !ok {
		return
	}
	if r.ContentLength < 0 {
		writeError(w, http.StatusLengthRequired, "length_required", "send a Content-Length header")
		return
	}
	if r.ContentLength == 0 {
		writeError(w, http.StatusBadRequest, "empty_file", "the file is empty")
		return
	}
	if r.ContentLength > s.maxUpload {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the file is too large")
		return
	}
	mime := q.Get("mime")
	if !mimeRe.MatchString(mime) {
		mime = "application/octet-stream"
	}
	name := strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f || c == '/' || c == '\\' {
			return -1
		}
		return c
	}, q.Get("name"))
	if utf8.RuneCountInString(name) > 255 {
		name = string([]rune(name)[:255])
	}
	num := func(key string, max int) int {
		n, _ := strconv.Atoi(q.Get(key))
		if n < 0 || n > max {
			return 0
		}
		return n
	}
	var thumbID int64
	if t := q.Get("thumb_id"); t != "" {
		id, err := strconv.ParseInt(t, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_media", "thumb_id must be a positive integer")
			return
		}
		thumb, err := s.store.GetMedia(r.Context(), id)
		if err != nil || thumb.OwnerID != p.UserID || thumb.Kind != "photo" {
			s.fail(w, r, store.ErrMediaNotFound)
			return
		}
		thumbID = id
	}

	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		s.fail(w, r, err)
		return
	}
	key := "files/" + hex.EncodeToString(random[:])
	body := http.MaxBytesReader(w, r.Body, s.maxUpload)
	if err := s.media.PutReader(r.Context(), key, body, r.ContentLength, mime); err != nil {
		_ = s.media.Delete(r.Context(), key)
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the file is too large")
			return
		}
		if r.Context().Err() != nil || errors.Is(err, io.ErrUnexpectedEOF) {
			writeError(w, http.StatusBadRequest, "bad_request", "the upload was interrupted")
			return
		}
		s.fail(w, r, err)
		return
	}
	m, err := s.store.CreateMedia(r.Context(), store.Media{
		OwnerID: p.UserID, Kind: kind, ContentType: mime, Size: r.ContentLength, Width: num("w", 20000), Height: num("h", 20000),
		StorageKey: key, FileName: name, Duration: num("duration", 24*3600), ThumbID: thumbID, Attrs: attrs,
	})
	if err != nil {
		_ = s.media.Delete(r.Context(), key)
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, m.Info())
}

const maxWaveformBytes = 256

func uploadAttrs(w http.ResponseWriter, q url.Values, kind string) (store.MediaAttrs, bool) {
	var a store.MediaAttrs
	text := func(key string) string {
		v := strings.TrimSpace(q.Get(key))
		if utf8.RuneCountInString(v) > 128 {
			v = string([]rune(v)[:128])
		}
		return v
	}
	switch kind {
	case "audio":
		a.Voice = q.Get("voice") == "1"
		if a.Voice {
			if raw := q.Get("waveform"); raw != "" {
				wf, err := base64.StdEncoding.DecodeString(raw)
				if err != nil || len(wf) > maxWaveformBytes {
					writeError(w, http.StatusBadRequest, "invalid_waveform", "waveform must be base64 of at most 256 bytes")
					return a, false
				}
				a.Waveform = wf
			}
		} else {
			a.Title, a.Performer = text("title"), text("performer")
		}
	case "video":
		a.Round = q.Get("round") == "1"
	}
	return a, true
}

func (s *Server) handleSetMyAvatar(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	s.myAvatar(w, r, p, false)
}

func (s *Server) handleRemoveMyAvatar(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	s.myAvatar(w, r, p, true)
}

func (s *Server) myAvatar(w http.ResponseWriter, r *http.Request, p auth.Principal, remove bool) {
	mediaID, ok := avatarRequest(w, r, remove)
	if !ok {
		return
	}
	u, err := s.store.SetUserAvatar(r.Context(), p.UserID, mediaID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toUserJSON(u))
}
