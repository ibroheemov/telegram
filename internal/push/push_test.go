package push_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ibroheemov/jamgram-server/internal/push"
)

func TestFCMSend(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	var tokenCalls atomic.Int32
	var sent []map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		if err := r.ParseForm(); err != nil || r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			http.Error(w, "bad grant", http.StatusBadRequest)
			return
		}
		claims := jwt.MapClaims{}
		if _, err := jwt.ParseWithClaims(r.Form.Get("assertion"), claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithValidMethods([]string{"RS256"})); err != nil {
			http.Error(w, "bad assertion: "+err.Error(), http.StatusUnauthorized)
			return
		}
		if claims["iss"] != "svc@example.iam" || claims["scope"] != "https://www.googleapis.com/auth/firebase.messaging" {
			http.Error(w, "bad claims", http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29.test", "expires_in": 3600})
	})
	mux.HandleFunc("POST /v1/projects/demo/messages:send", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ya29.test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body map[string]map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body["message"])
		if body["message"]["token"] == "dead-token" {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`))
			return
		}
		w.Write([]byte(`{"name":"projects/demo/messages/1"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	sa, _ := json.Marshal(map[string]string{"project_id": "demo", "client_email": "svc@example.iam", "private_key": string(pemKey), "token_uri": srv.URL + "/token"})
	path := filepath.Join(t.TempDir(), "sa.json")
	if err := os.WriteFile(path, sa, 0o600); err != nil {
		t.Fatal(err)
	}
	fcm, err := push.NewFCMFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fcm.Endpoint = srv.URL

	invalid, err := fcm.Send(context.Background(), []string{"good-1", "dead-token", "good-2"}, map[string]string{"type": "sync"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if len(invalid) != 1 || invalid[0] != "dead-token" {
		t.Fatalf("invalid tokens: %v", invalid)
	}
	if len(sent) != 3 {
		t.Fatalf("expected one request per token, got %d", len(sent))
	}
	msg := sent[0]
	if msg["token"] != "good-1" || msg["data"].(map[string]any)["type"] != "sync" || msg["android"].(map[string]any)["priority"] != "HIGH" {
		t.Fatalf("message shape: %v", msg)
	}
	if _, err := fcm.Send(context.Background(), []string{"good-3"}, map[string]string{"type": "sync"}); err != nil {
		t.Fatal(err)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("the access token must be cached, got %d exchanges", tokenCalls.Load())
	}
}

func TestNewFCMFromFileRejectsIncompleteAccounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sa.json")
	os.WriteFile(path, []byte(`{"project_id":"demo"}`), 0o600)
	if _, err := push.NewFCMFromFile(path); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected a missing-fields error, got %v", err)
	}
	if _, err := push.NewFCMFromFile(filepath.Join(t.TempDir(), "nope.json")); err == nil {
		t.Fatal("expected an error for a missing file")
	}
}
