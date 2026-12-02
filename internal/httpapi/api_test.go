package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/httpapi"
	"github.com/ibroheemov/jamgram-server/internal/linkpreview"
	"github.com/ibroheemov/jamgram-server/internal/realtime"
	"github.com/ibroheemov/jamgram-server/internal/storage"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

type captureMailer struct {
	mu    sync.Mutex
	codes map[string]string
}

func (m *captureMailer) SendCode(_ context.Context, to, code string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[to] = code
	return nil
}

func (m *captureMailer) last(to string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.codes[to]
}

type env struct {
	t      *testing.T
	srv    *httptest.Server
	mailer *captureMailer
	pusher *fakePush
}

type pushCall struct {
	tokens []string
	data   map[string]string
}

// fakePush records pushes; tokens listed in invalid are reported back as no longer valid.
type fakePush struct {
	mu      sync.Mutex
	calls   chan pushCall
	invalid map[string]bool
}

func (f *fakePush) Send(_ context.Context, tokens []string, data map[string]string) ([]string, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(chan pushCall, 32)
	}
	calls, bad := f.calls, f.invalid
	f.mu.Unlock()
	calls <- pushCall{tokens: tokens, data: data}
	var invalid []string
	for _, t := range tokens {
		if bad[t] {
			invalid = append(invalid, t)
		}
	}
	return invalid, nil
}

func (f *fakePush) next(wait time.Duration) (pushCall, bool) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = make(chan pushCall, 32)
	}
	calls := f.calls
	f.mu.Unlock()
	select {
	case c := <-calls:
		return c, true
	case <-time.After(wait):
		return pushCall{}, false
	}
}

func setup(t *testing.T, accessTTL time.Duration) *env {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	if err := store.Migrate(dsn); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.Reset(ctx); err != nil {
		t.Fatalf("reset: %v", err)
	}
	m := &captureMailer{codes: map[string]string{}}
	fakePusher := &fakePush{}
	svc := auth.NewService(st, m, auth.Options{
		Secret: []byte("test-secret-test-secret-test-secret-1234"), AccessTTL: accessTTL,
		RefreshTTL: time.Hour, CodeTTL: 10 * time.Minute, AdminPasswordHash: testAdminHash(t),
	})
	srv := httptest.NewServer(httpapi.New(svc, st, realtime.NewHub(), fakePusher, storage.Local{Dir: t.TempDir()}, 5<<20, slog.New(slog.NewTextHandler(io.Discard, nil)), 10*time.Minute, httpapi.WithTURN(httpapi.TURNConfig{Host: "turn.test", Port: 3478, Secret: "turn-secret"}),
		httpapi.WithLinkPreviews(linkpreview.NewForTests(2*time.Second))))
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, mailer: m, pusher: fakePusher}
}

const testAdminPassword = "correct-horse-battery"

func testAdminHash(t *testing.T) []byte {
	t.Helper()
	h, err := auth.HashAdminPassword(testAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (e *env) do(method, path, token string, body any) (int, map[string]any) {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		buf, _ := json.Marshal(b)
		rd = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func errCode(m map[string]any) string {
	if e, ok := m["error"].(map[string]any); ok {
		s, _ := e["code"].(string)
		return s
	}
	return ""
}

func (e *env) signIn(email string) map[string]any {
	e.t.Helper()
	if st, _ := e.do("POST", "/v1/auth/send-code", "", map[string]string{"email": email}); st != 200 {
		e.t.Fatalf("send-code status %d", st)
	}
	norm, _ := auth.NormalizeEmail(email)
	st, res := e.do("POST", "/v1/auth/sign-in", "", map[string]string{"email": email, "code": e.mailer.last(norm)})
	if st != 200 {
		e.t.Fatalf("sign-in status %d: %v", st, res)
	}
	return res
}

func TestLoginAndProfileFlow(t *testing.T) {
	e := setup(t, 15*time.Minute)

	st, res := e.do("POST", "/v1/auth/send-code", "", map[string]string{"email": "Alice@Example.com"})
	if st != 200 || res["code_length"].(float64) != 5 {
		t.Fatalf("send-code: %d %v", st, res)
	}
	code := e.mailer.last("alice@example.com")
	if len(code) != 5 {
		t.Fatalf("expected 5-digit code, got %q", code)
	}

	if st, res := e.do("POST", "/v1/auth/sign-in", "", map[string]string{"email": "alice@example.com", "code": "00000"}); st != 400 || errCode(res) != "invalid_code" {
		t.Fatalf("wrong code: %d %v", st, res)
	}

	st, res = e.do("POST", "/v1/auth/sign-in", "", map[string]string{"email": "alice@example.com", "code": code, "device": "pixel"})
	if st != 200 || res["is_new"] != true {
		t.Fatalf("sign-in: %d %v", st, res)
	}
	access := res["access_token"].(string)
	user := res["user"].(map[string]any)
	if user["id"].(float64) < 1000001 || user["email"] != "alice@example.com" {
		t.Fatalf("unexpected user: %v", user)
	}

	if st, _ := e.do("POST", "/v1/auth/sign-in", "", map[string]string{"email": "alice@example.com", "code": code}); st != 400 {
		t.Fatalf("code must be single-use, got %d", st)
	}

	st, res = e.do("PATCH", "/v1/me", access, map[string]string{"first_name": " Alice ", "username": "alice_j"})
	if st != 200 || res["first_name"] != "Alice" || res["username"] != "alice_j" {
		t.Fatalf("patch me: %d %v", st, res)
	}
	st, res = e.do("GET", "/v1/me", access, nil)
	if st != 200 || res["username"] != "alice_j" {
		t.Fatalf("get me: %d %v", st, res)
	}

	again := e.signIn("alice@example.com")
	if again["is_new"] != false || again["user"].(map[string]any)["id"] != user["id"] {
		t.Fatalf("second sign-in should reuse the account: %v", again)
	}
}

func TestUsernameRules(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.signIn("a@example.com")["access_token"].(string)
	b := e.signIn("b@example.com")["access_token"].(string)

	if st, res := e.do("PATCH", "/v1/me", a, map[string]string{"username": "Taken_Name"}); st != 200 {
		t.Fatalf("first claim: %d %v", st, res)
	}
	if st, res := e.do("PATCH", "/v1/me", b, map[string]string{"username": "taken_name"}); st != 409 || errCode(res) != "username_taken" {
		t.Fatalf("case-insensitive conflict: %d %v", st, res)
	}
	for _, bad := range []string{"abc", "1abcdef", "has space", strings.Repeat("a", 33)} {
		if st, res := e.do("PATCH", "/v1/me", b, map[string]string{"username": bad}); st != 400 || errCode(res) != "invalid_username" {
			t.Fatalf("username %q: %d %v", bad, st, res)
		}
	}
	if st, res := e.do("PATCH", "/v1/me", b, map[string]string{"first_name": "  "}); st != 400 || errCode(res) != "invalid_first_name" {
		t.Fatalf("empty first name: %d %v", st, res)
	}
	if st, _ := e.do("PATCH", "/v1/me", b, `{"unknown_field":1}`); st != 400 {
		t.Fatalf("unknown fields must be rejected, got %d", st)
	}
}

func TestRefreshRotatesAndLogoutRevokes(t *testing.T) {
	e := setup(t, 15*time.Minute)
	res := e.signIn("r@example.com")
	oldRefresh := res["refresh_token"].(string)

	st, next := e.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": oldRefresh})
	if st != 200 || next["refresh_token"] == oldRefresh {
		t.Fatalf("refresh: %d %v", st, next)
	}
	if st, _ := e.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": oldRefresh}); st != 401 {
		t.Fatalf("old refresh token must be rejected, got %d", st)
	}
	if st, _ := e.do("GET", "/v1/me", next["access_token"].(string), nil); st != 200 {
		t.Fatalf("new access token should work, got %d", st)
	}

	if st, _ := e.do("POST", "/v1/auth/logout", next["access_token"].(string), nil); st != 204 {
		t.Fatalf("logout: %d", st)
	}
	if st, _ := e.do("GET", "/v1/me", next["access_token"].(string), nil); st != 401 {
		t.Fatalf("access token must die with the session, got %d", st)
	}
	if st, _ := e.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": next["refresh_token"].(string)}); st != 401 {
		t.Fatalf("refresh must fail after logout, got %d", st)
	}
}

func TestAuthRequiredAndExpiredTokens(t *testing.T) {
	e := setup(t, 15*time.Minute)
	if st, _ := e.do("GET", "/v1/me", "", nil); st != 401 {
		t.Fatalf("no token: %d", st)
	}
	if st, _ := e.do("GET", "/v1/me", "garbage", nil); st != 401 {
		t.Fatalf("bad token: %d", st)
	}

	expired := setup(t, -time.Minute)
	tok := expired.signIn("x@example.com")["access_token"].(string)
	if st, _ := expired.do("GET", "/v1/me", tok, nil); st != 401 {
		t.Fatalf("expired token: %d", st)
	}
}

func TestCodeAttemptLimit(t *testing.T) {
	e := setup(t, 15*time.Minute)
	e.do("POST", "/v1/auth/send-code", "", map[string]string{"email": "l@example.com"})
	good := e.mailer.last("l@example.com")
	wrong := "00000"
	if good == wrong {
		wrong = "11111"
	}
	for i := 0; i < 5; i++ {
		if st, _ := e.do("POST", "/v1/auth/sign-in", "", map[string]string{"email": "l@example.com", "code": wrong}); st != 400 {
			t.Fatalf("attempt %d: %d", i, st)
		}
	}
	if st, res := e.do("POST", "/v1/auth/sign-in", "", map[string]string{"email": "l@example.com", "code": good}); st != 429 || errCode(res) != "too_many_attempts" {
		t.Fatalf("locked code must not accept even the right value: %d %v", st, res)
	}
}

func TestSendCodeRateLimitAndValidation(t *testing.T) {
	e := setup(t, 15*time.Minute)
	for i := 0; i < 5; i++ {
		if st, _ := e.do("POST", "/v1/auth/send-code", "", map[string]string{"email": "s@example.com"}); st != 200 {
			t.Fatalf("send %d: %d", i, st)
		}
	}
	if st, res := e.do("POST", "/v1/auth/send-code", "", map[string]string{"email": "s@example.com"}); st != 429 || errCode(res) != "too_many_requests" {
		t.Fatalf("6th send: %d %v", st, res)
	}
	for _, bad := range []string{"", "not-an-email", "Bob <bob@example.com>", "a@b.com\r\nBcc: x@y.com"} {
		if st, res := e.do("POST", "/v1/auth/send-code", "", map[string]string{"email": bad}); st != 400 || errCode(res) != "invalid_email" {
			t.Fatalf("email %q: %d %v", bad, st, res)
		}
	}
	if st, _ := e.do("POST", "/v1/auth/send-code", "", "{nope"); st != 400 {
		t.Fatalf("malformed json: %d", st)
	}
}

func TestUsernameCheck(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	if st, r := e.do("GET", "/v1/username/check?username=fresh_name", a.token, nil); st != 200 || r["available"] != true {
		t.Fatalf("free name: %d %v", st, r)
	}
	if st, r := e.do("GET", "/v1/username/check?username=@Alice_A", b.token, nil); st != 409 || errCode(r) != "username_taken" {
		t.Fatalf("taken name (any case, leading @): %d %v", st, r)
	}
	if st, r := e.do("GET", "/v1/username/check?username=alice_a", a.token, nil); st != 200 || r["available"] != true {
		t.Fatalf("your own name stays available to you: %d %v", st, r)
	}
	for _, bad := range []string{"abc", "9abcdef", "has space", "bad-dash", ""} {
		if st, r := e.do("GET", "/v1/username/check?username="+strings.ReplaceAll(bad, " ", "%20"), a.token, nil); st != 400 || errCode(r) != "invalid_username" {
			t.Fatalf("%q: %d %v", bad, st, r)
		}
	}
	if st, _ := e.do("GET", "/v1/username/check?username=fresh_name", "", nil); st != 401 {
		t.Fatalf("anonymous: %d", st)
	}
}
