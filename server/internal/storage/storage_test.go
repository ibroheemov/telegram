package storage_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/ibroheemov/jamgram-server/internal/storage"
)

func exercise(t *testing.T, s storage.Store) {
	t.Helper()
	ctx := context.Background()
	data := []byte("hello media")
	if err := s.Put(ctx, "photos/abc123", data, "image/jpeg"); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := s.Get(ctx, "photos/abc123")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("get: %q %v", got, err)
	}
	if err := s.Put(ctx, "photos/abc123", []byte("replaced"), "image/jpeg"); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if got, _ := s.Get(ctx, "photos/abc123"); string(got) != "replaced" {
		t.Fatalf("overwrite not visible: %q", got)
	}
	if err := s.Delete(ctx, "photos/abc123"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.Get(ctx, "photos/abc123"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("deleted object must be gone, got %v", err)
	}
	blob := bytes.Repeat([]byte("abcdefghij"), 5000)
	if err := s.PutReader(ctx, "files/big", bytes.NewReader(blob), int64(len(blob)), "video/mp4"); err != nil {
		t.Fatalf("put reader: %v", err)
	}
	obj, err := s.Open(ctx, "files/big")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := obj.Seek(1000, io.SeekStart); err != nil {
		t.Fatalf("seek: %v", err)
	}
	part := make([]byte, 20)
	if _, err := io.ReadFull(obj, part); err != nil || !bytes.Equal(part, blob[1000:1020]) {
		t.Fatalf("ranged read: %q %v", part, err)
	}
	obj.Close()
	if err := s.PutReader(ctx, "files/short", bytes.NewReader(blob[:10]), 20, ""); err == nil {
		t.Fatal("a body shorter than the declared size must fail")
	}
	if _, err := s.Open(ctx, "files/short"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("failed upload left an object behind: %v", err)
	}
	if _, err := s.Open(ctx, "files/never-existed"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("open missing: %v", err)
	}
	_ = s.Delete(ctx, "files/big")
	if err := s.Delete(ctx, "photos/never-existed"); err != nil {
		t.Fatalf("deleting a missing object must not fail: %v", err)
	}
}

func TestLocal(t *testing.T) {
	l := storage.Local{Dir: t.TempDir()}
	exercise(t, l)
	for _, bad := range []string{"", "../escape", "/etc/passwd", "a/../../escape"} {
		if err := l.Put(context.Background(), bad, []byte("x"), ""); err == nil {
			t.Errorf("key %q must be rejected", bad)
		}
	}
}

func TestS3(t *testing.T) {
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("TEST_S3_ENDPOINT not set")
	}
	s, err := storage.NewS3(context.Background(), endpoint, "jamgram", "jamgram-secret", "jamgram-test", false)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	exercise(t, s)
}
