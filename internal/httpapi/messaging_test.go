package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type user struct {
	id    int64
	token string
}

func (e *env) newUser(email, username string) user {
	e.t.Helper()
	res := e.signIn(email)
	tok := res["access_token"].(string)
	if st, r := e.do("PATCH", "/v1/me", tok, map[string]string{"first_name": strings.Split(email, "@")[0], "username": username}); st != 200 {
		e.t.Fatalf("patch me: %d %v", st, r)
	}
	return user{id: int64(res["user"].(map[string]any)["id"].(float64)), token: tok}
}

func (e *env) send(from user, to user, text string, randomID int64) map[string]any {
	e.t.Helper()
	st, res := e.do("POST", "/v1/messages", from.token, map[string]any{
		"peer": map[string]any{"type": "user", "id": to.id}, "text": text, "random_id": randomID,
	})
	if st != 200 {
		e.t.Fatalf("send: %d %v", st, res)
	}
	return res
}

func list(m map[string]any, key string) []any {
	l, _ := m[key].([]any)
	return l
}

func TestSendReceiveAndIdempotency(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")

	res := e.send(a, b, "hello", 111)
	msg := res["message"].(map[string]any)
	if msg["out"] != true || msg["text"] != "hello" || res["pts"].(float64) != 1 {
		t.Fatalf("sender view: %v", res)
	}

	_, bd := e.do("GET", "/v1/dialogs", b.token, nil)
	dialogs := list(bd, "dialogs")
	if len(dialogs) != 1 {
		t.Fatalf("dialogs: %v", bd)
	}
	d := dialogs[0].(map[string]any)
	top := d["top_message"].(map[string]any)
	if d["unread_count"].(float64) != 1 || top["out"] != false || d["peer"].(map[string]any)["id"].(float64) != float64(a.id) {
		t.Fatalf("recipient dialog: %v", d)
	}
	if u := list(bd, "users"); len(u) == 0 {
		t.Fatalf("dialogs must include the peer's user object: %v", bd)
	}
	for _, raw := range list(bd, "users") {
		if _, leaked := raw.(map[string]any)["email"]; leaked {
			t.Fatalf("public users must not expose email: %v", raw)
		}
	}

	dup := e.send(a, b, "hello", 111)
	if dup["duplicate"] != true || dup["message"].(map[string]any)["id"] != msg["id"] {
		t.Fatalf("resend must be idempotent: %v", dup)
	}
	_, hist := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
	if n := len(list(hist, "messages")); n != 1 {
		t.Fatalf("duplicate must not create a second message, got %d", n)
	}

	e.send(b, a, "hi back", 222)
	_, ah := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(b.id), a.token, nil)
	msgs := list(ah, "messages")
	if len(msgs) != 2 || msgs[0].(map[string]any)["text"] != "hi back" || msgs[0].(map[string]any)["out"] != false {
		t.Fatalf("history newest-first: %v", msgs)
	}
	first := int(msgs[1].(map[string]any)["id"].(float64))
	_, page := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(b.id)+"&offset_id="+itoa(int64(first+1)), a.token, nil)
	if n := len(list(page, "messages")); n != 1 {
		t.Fatalf("offset_id paging: got %d", n)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestContactsAreChatPartners(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	if _, res := e.do("GET", "/v1/contacts", a.token, nil); len(list(res, "users")) != 0 {
		t.Fatalf("no chats yet, no contacts: %v", res)
	}
	e.send(b, a, "hi", 1)
	_, res := e.do("GET", "/v1/contacts", a.token, nil)
	us := list(res, "users")
	if len(us) != 1 || us[0].(map[string]any)["id"].(float64) != float64(b.id) {
		t.Fatalf("a's contacts: %v", res)
	}
	if _, res := e.do("GET", "/v1/contacts", c.token, nil); len(list(res, "users")) != 0 {
		t.Fatalf("bystander has no contacts: %v", res)
	}
}

func TestReadReceipts(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	e.send(a, b, "one", 1)
	sent := e.send(a, b, "two", 2)["message"].(map[string]any)

	_, bd := e.do("GET", "/v1/dialogs", b.token, nil)
	bTop := int(list(bd, "dialogs")[0].(map[string]any)["top_message"].(map[string]any)["id"].(float64))
	st, rr := e.do("POST", "/v1/messages/read", b.token, map[string]any{"peer": map[string]any{"type": "user", "id": a.id}, "max_id": bTop})
	if st != 200 || rr["advanced"] != true {
		t.Fatalf("read: %d %v", st, rr)
	}

	_, bd = e.do("GET", "/v1/dialogs", b.token, nil)
	d := list(bd, "dialogs")[0].(map[string]any)
	if d["unread_count"].(float64) != 0 || d["read_inbox_max_id"].(float64) != float64(bTop) {
		t.Fatalf("reader dialog after read: %v", d)
	}
	_, ad := e.do("GET", "/v1/dialogs", a.token, nil)
	if got := list(ad, "dialogs")[0].(map[string]any)["read_outbox_max_id"]; got != sent["id"] {
		t.Fatalf("sender should see outbox read up to %v, got %v", sent["id"], got)
	}

	if _, again := e.do("POST", "/v1/messages/read", b.token, map[string]any{"peer": map[string]any{"type": "user", "id": a.id}, "max_id": bTop}); again["advanced"] != false {
		t.Fatalf("re-reading must be a no-op: %v", again)
	}

	_, diff := e.do("GET", "/v1/updates/difference?pts=2", a.token, nil)
	evs := list(diff, "events")
	if len(evs) != 1 || evs[0].(map[string]any)["type"] != "read_outbox" || evs[0].(map[string]any)["max_id"] != sent["id"] {
		t.Fatalf("sender difference should carry the read receipt: %v", diff)
	}
}

func TestDifferencePaging(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	for i := int64(1); i <= 3; i++ {
		e.send(a, b, "m"+itoa(i), i)
	}
	_, st := e.do("GET", "/v1/updates/state", b.token, nil)
	if st["pts"].(float64) != 3 {
		t.Fatalf("state: %v", st)
	}
	_, diff := e.do("GET", "/v1/updates/difference?pts=0&limit=2", b.token, nil)
	evs := list(diff, "events")
	if len(evs) != 2 || diff["has_more"] != true || diff["state"].(map[string]any)["pts"].(float64) != 2 {
		t.Fatalf("first page: %v", diff)
	}
	_, diff = e.do("GET", "/v1/updates/difference?pts=2&limit=2", b.token, nil)
	evs = list(diff, "events")
	if len(evs) != 1 || diff["has_more"] != false || evs[0].(map[string]any)["message"].(map[string]any)["text"] != "m3" {
		t.Fatalf("second page: %v", diff)
	}
	if _, diff = e.do("GET", "/v1/updates/difference?pts=3", b.token, nil); len(list(diff, "events")) != 0 {
		t.Fatalf("up to date client gets nothing: %v", diff)
	}
}

func TestMessagingValidationAndSearch(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	peer := func(id int64) map[string]any { return map[string]any{"type": "user", "id": id} }

	cases := []struct {
		name string
		body map[string]any
		want int
		code string
	}{
		{"self", map[string]any{"peer": peer(a.id), "text": "x", "random_id": 1}, 400, "cannot_message_self"},
		{"unknown user", map[string]any{"peer": peer(999999999), "text": "x", "random_id": 1}, 404, "user_not_found"},
		{"empty text", map[string]any{"peer": peer(b.id), "text": "   ", "random_id": 1}, 400, "invalid_text"},
		{"too long", map[string]any{"peer": peer(b.id), "text": strings.Repeat("x", 4097), "random_id": 1}, 400, "invalid_text"},
		{"no random id", map[string]any{"peer": peer(b.id), "text": "x"}, 400, "invalid_random_id"},
		{"missing group", map[string]any{"peer": map[string]any{"type": "chat", "id": 5}, "text": "x", "random_id": 1}, 404, "chat_not_found"},
		{"bad peer type", map[string]any{"peer": map[string]any{"type": "channel", "id": 5}, "text": "x", "random_id": 1}, 400, "unsupported_peer"},
	}
	for _, c := range cases {
		if st, res := e.do("POST", "/v1/messages", a.token, c.body); st != c.want || errCode(res) != c.code {
			t.Errorf("%s: got %d %v", c.name, st, res)
		}
	}
	if st, _ := e.do("POST", "/v1/messages", "", map[string]any{}); st != 401 {
		t.Errorf("unauthenticated send: %d", st)
	}

	_, found := e.do("GET", "/v1/users/search?q=@BOB", a.token, nil)
	us := list(found, "users")
	if len(us) != 1 || us[0].(map[string]any)["username"] != "bobby_b" {
		t.Fatalf("search: %v", found)
	}
	if _, self := e.do("GET", "/v1/users/search?q=alice", a.token, nil); len(list(self, "users")) != 0 {
		t.Fatalf("search must exclude the caller: %v", self)
	}
	if st, _ := e.do("GET", "/v1/users/search?q=a", a.token, nil); st != 400 {
		t.Fatalf("short query: %d", st)
	}
}

func (e *env) dialWS(token string) *websocket.Conn {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/ws?token="+token, nil)
	if err != nil {
		e.t.Fatalf("ws dial: %v", err)
	}
	e.t.Cleanup(func() { c.CloseNow() })
	return c
}

func readWS(t *testing.T, c *websocket.Conn, wait time.Duration) (map[string]any, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("bad ws json: %v", err)
	}
	return m, true
}

func TestWebSocketDelivery(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	a2Token := e.signIn("a@example.com")["access_token"].(string)

	if st, _ := e.do("GET", "/v1/ws", "", nil); st != 401 {
		t.Fatalf("ws without token: %d", st)
	}
	bConn := e.dialWS(b.token)
	aConn := e.dialWS(a.token)
	a2Conn := e.dialWS(a2Token)
	for _, c := range []*websocket.Conn{bConn, aConn, a2Conn} {
		if hello, ok := readWS(t, c, 2*time.Second); !ok || hello["type"] != "hello" {
			t.Fatalf("expected hello, got %v", hello)
		}
	}

	e.send(a, b, "live", 7)

	got, ok := readWS(t, bConn, 2*time.Second)
	if !ok || got["type"] != "new_message" || got["message"].(map[string]any)["text"] != "live" || got["message"].(map[string]any)["out"] != false {
		t.Fatalf("recipient push: %v", got)
	}
	if users := list(got, "users"); len(users) == 0 {
		t.Fatalf("push should carry the sender's user object: %v", got)
	}
	echo, ok := readWS(t, a2Conn, 2*time.Second)
	if !ok || echo["type"] != "new_message" || echo["message"].(map[string]any)["out"] != true {
		t.Fatalf("sender's other session should see its own message: %v", echo)
	}

	bTop := int(got["message"].(map[string]any)["id"].(float64))
	e.do("POST", "/v1/messages/read", b.token, map[string]any{"peer": map[string]any{"type": "user", "id": a.id}, "max_id": bTop})
	rd, ok := readWS(t, aConn, 2*time.Second)
	// If the originating session had been echoed its own message, that would be the first frame here.
	if !ok || rd["type"] != "read_outbox" || rd["max_id"] == float64(0) {
		t.Fatalf("first frame on the originating session must be the read receipt: %v", rd)
	}
}

func TestConcurrentSendsKeepSequencesContiguous(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")

	const perSide = 15
	var wg sync.WaitGroup
	statuses := make(chan int, perSide*2)
	for i := 0; i < perSide; i++ {
		for _, pair := range [][2]user{{a, b}, {b, a}} {
			wg.Add(1)
			go func(from, to user, id int64) {
				defer wg.Done()
				st, _ := e.do("POST", "/v1/messages", from.token, map[string]any{
					"peer": map[string]any{"type": "user", "id": to.id}, "text": "x", "random_id": id,
				})
				statuses <- st
			}(pair[0], pair[1], int64(i+1))
		}
	}
	wg.Wait()
	close(statuses)
	for st := range statuses {
		if st != 200 {
			t.Fatalf("concurrent send failed with %d", st)
		}
	}
	for _, u := range []user{a, b} {
		_, diff := e.do("GET", "/v1/updates/difference?pts=0&limit=500", u.token, nil)
		evs := list(diff, "events")
		if len(evs) != perSide*2 {
			t.Fatalf("expected %d events, got %d", perSide*2, len(evs))
		}
		for i, ev := range evs {
			if int(ev.(map[string]any)["pts"].(float64)) != i+1 {
				t.Fatalf("pts must be contiguous, event %d has %v", i, ev)
			}
		}
	}
}
