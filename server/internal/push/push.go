package push

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Sender delivers a data-only push to devices. It returns the tokens the provider says are no longer valid.
type Sender interface {
	Send(ctx context.Context, tokens []string, data map[string]string) (invalid []string, err error)
}

// Log only records pushes; it is the default when no provider is configured.
type Log struct{ Log *slog.Logger }

func (l Log) Send(_ context.Context, tokens []string, data map[string]string) ([]string, error) {
	l.Log.Info("push (not sent, no provider configured)", "devices", len(tokens), "data", data)
	return nil, nil
}

// FCM sends through the Firebase Cloud Messaging HTTP v1 API using a service account.
type FCM struct {
	// Endpoint is the API base URL; it is only overridden in tests.
	Endpoint string

	projectID   string
	clientEmail string
	tokenURI    string
	key         *rsa.PrivateKey
	client      *http.Client

	mu     sync.Mutex
	access string
	expiry time.Time
}

type serviceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

func NewFCMFromFile(path string) (*FCM, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sa serviceAccount
	if err := json.Unmarshal(raw, &sa); err != nil {
		return nil, fmt.Errorf("parse service account: %w", err)
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("service account file is missing project_id, client_email or private_key")
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(sa.PrivateKey))
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	if sa.TokenURI == "" {
		sa.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &FCM{
		Endpoint: "https://fcm.googleapis.com", projectID: sa.ProjectID, clientEmail: sa.ClientEmail,
		tokenURI: sa.TokenURI, key: key, client: &http.Client{Timeout: 10 * time.Second},
	}, nil
}

func (f *FCM) accessToken(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.access != "" && time.Until(f.expiry) > time.Minute {
		return f.access, nil
	}
	now := time.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": f.clientEmail, "scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud": f.tokenURI, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}).SignedString(f.key)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned %d: %s", resp.StatusCode, body)
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tr); err != nil || tr.AccessToken == "" {
		return "", errors.New("token endpoint returned no access token")
	}
	f.access, f.expiry = tr.AccessToken, now.Add(time.Duration(tr.ExpiresIn)*time.Second)
	return f.access, nil
}

func (f *FCM) Send(ctx context.Context, tokens []string, data map[string]string) ([]string, error) {
	access, err := f.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	var invalid []string
	var firstErr error
	for _, tok := range tokens {
		payload, _ := json.Marshal(map[string]any{"message": map[string]any{
			"token": tok, "data": data, "android": map[string]any{"priority": "HIGH"},
		}})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/v1/projects/%s/messages:send", f.Endpoint, f.projectID), bytes.NewReader(payload))
		if err != nil {
			return invalid, err
		}
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Content-Type", "application/json")
		resp, err := f.client.Do(req)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusOK:
		case resp.StatusCode == http.StatusNotFound || bytes.Contains(body, []byte("UNREGISTERED")) || bytes.Contains(body, []byte("INVALID_ARGUMENT")):
			invalid = append(invalid, tok)
		case firstErr == nil:
			firstErr = fmt.Errorf("fcm returned %d: %s", resp.StatusCode, body)
		}
	}
	return invalid, firstErr
}
