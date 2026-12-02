package store_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/store"
)

func TestServerSecretIsCreatedOnceAndKept(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	if err := store.Migrate(dsn); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// A name of its own, and no Reset: the HTTP tests share this database and run at the same time.
	name := fmt.Sprintf("test-%d", time.Now().UnixNano())
	first, err := st.ServerSecret(ctx, name, func() (string, error) { return "first-value", nil })
	if err != nil || first != "first-value" {
		t.Fatalf("first: %q %v", first, err)
	}
	again, err := st.ServerSecret(ctx, name, func() (string, error) { return "second-value", nil })
	if err != nil || again != "first-value" {
		t.Fatalf("a stored secret must be kept: %q %v", again, err)
	}
}
