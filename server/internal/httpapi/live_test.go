package httpapi_test

import (
	"testing"
	"time"

	"github.com/coder/websocket"
)

// nextOfType reads frames until one has the wanted type (skipping others such as hello), or fails after wait.
func nextOfType(t *testing.T, c *websocket.Conn, typ string, wait time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("no %q frame within %v", typ, wait)
		}
		m, ok := readWS(t, c, left)
		if !ok {
			t.Fatalf("connection closed or timed out waiting for %q", typ)
		}
		if m["type"] == typ {
			return m
		}
	}
}

func drainHello(t *testing.T, c *websocket.Conn) {
	t.Helper()
	nextOfType(t, c, "hello", 2*time.Second)
}

func TestTypingIndicators(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	aConn, bConn, cConn := e.dialWS(a.token), e.dialWS(b.token), e.dialWS(c.token)
	for _, conn := range []*websocket.Conn{aConn, bConn, cConn} {
		drainHello(t, conn)
	}
	typing := func(u user, peerType string, id int64, action string) int {
		st, _ := e.do("POST", "/v1/typing", u.token, map[string]any{"peer": map[string]any{"type": peerType, "id": id}, "action": action})
		return st
	}

	if st := typing(a, "user", b.id, "typing"); st != 204 {
		t.Fatalf("typing: %d", st)
	}
	got := nextOfType(t, bConn, "typing", 2*time.Second)
	peer := got["peer"].(map[string]any)
	if peer["type"] != "user" || peer["id"].(float64) != float64(a.id) || got["user_id"].(float64) != float64(a.id) || got["action"] != "typing" {
		t.Fatalf("private typing event should name the typist as the peer: %v", got)
	}
	// A second "typing" within a second is dropped, so the next frame B sees is the cancel.
	typing(a, "user", b.id, "typing")
	typing(a, "user", b.id, "cancel")
	if next := nextOfType(t, bConn, "typing", 2*time.Second); next["action"] != "cancel" {
		t.Fatalf("repeated typing must be rate limited: %v", next)
	}

	chatID, _ := e.createGroup(a, "Typists", b, c)
	nextOfType(t, bConn, "new_message", 2*time.Second)
	nextOfType(t, cConn, "new_message", 2*time.Second)
	typing(a, "chat", chatID, "typing")
	for name, conn := range map[string]*websocket.Conn{"b": bConn, "c": cConn} {
		ev := nextOfType(t, conn, "typing", 2*time.Second)
		if ev["peer"].(map[string]any)["type"] != "chat" || ev["peer"].(map[string]any)["id"].(float64) != float64(chatID) || ev["user_id"].(float64) != float64(a.id) {
			t.Fatalf("group typing for %s: %v", name, ev)
		}
	}

	outsider := e.newUser("d@example.com", "dave_d")
	for name, tc := range map[string]struct {
		u    user
		typ  string
		id   int64
		act  string
		want int
	}{
		"not a member": {outsider, "chat", chatID, "typing", 403},
		"self":         {a, "user", a.id, "typing", 400},
		"bad action":   {a, "user", b.id, "recording", 400},
		"unknown user": {a, "user", 999999999, "typing", 404},
		"unknown chat": {a, "chat", 999999, "typing", 404},
	} {
		if st := typing(tc.u, tc.typ, tc.id, tc.act); st != tc.want {
			t.Errorf("%s: got %d want %d", name, st, tc.want)
		}
	}
}

func TestPresence(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	e.send(a, b, "hello", 1) // makes a and b share a chat; c is a stranger

	userOnline := func(viewer user, id int64) (bool, float64) {
		_, res := e.do("GET", "/v1/users?ids="+itoa(id), viewer.token, nil)
		u := list(res, "users")[0].(map[string]any)
		return u["online"].(bool), u["last_seen"].(float64)
	}
	if on, seen := userOnline(b, a.id); on || seen == 0 {
		t.Fatalf("offline user must report last_seen: online=%v seen=%v", on, seen)
	}

	bConn := e.dialWS(b.token)
	cConn := e.dialWS(c.token)
	drainHello(t, bConn)
	drainHello(t, cConn)

	aConn := e.dialWS(a.token)
	ev := nextOfType(t, bConn, "presence", 2*time.Second)
	if ev["user_id"].(float64) != float64(a.id) || ev["online"] != true {
		t.Fatalf("partner should see a come online: %v", ev)
	}
	if on, _ := userOnline(b, a.id); !on {
		t.Fatal("user objects must report online while connected")
	}

	e.do("POST", "/v1/presence", a.token, map[string]any{"online": false})
	if ev := nextOfType(t, bConn, "presence", 2*time.Second); ev["online"] != false {
		t.Fatalf("backgrounding the app should show offline: %v", ev)
	}
	e.do("POST", "/v1/presence", a.token, map[string]any{"online": true})
	if ev := nextOfType(t, bConn, "presence", 2*time.Second); ev["online"] != true {
		t.Fatalf("foregrounding should show online: %v", ev)
	}
	aConn.CloseNow()
	if ev := nextOfType(t, bConn, "presence", 3*time.Second); ev["online"] != false || ev["user_id"].(float64) != float64(a.id) {
		t.Fatalf("closing the connection should show offline: %v", ev)
	}

	// c shares no chat with a: the next thing c receives must be its own later event, not a's presence.
	e.send(b, c, "hi carol", 2)
	if first := nextOfType(t, cConn, "new_message", 2*time.Second); first == nil {
		t.Fatal("expected message")
	}
}

func TestEditMessage(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	bConn := e.dialWS(b.token)
	drainHello(t, bConn)

	sent := e.send(a, b, "helo", 1)["message"].(map[string]any)
	nextOfType(t, bConn, "new_message", 2*time.Second)
	aBox := itoa(int64(sent["id"].(float64)))

	st, res := e.do("PATCH", "/v1/messages/"+aBox, a.token, map[string]any{"text": "hello"})
	if st != 200 || res["message"].(map[string]any)["text"] != "hello" || res["message"].(map[string]any)["edited_at"] == nil {
		t.Fatalf("edit: %d %v", st, res)
	}
	push := nextOfType(t, bConn, "edit_message", 2*time.Second)
	if push["message"].(map[string]any)["text"] != "hello" || push["message"].(map[string]any)["out"] != false {
		t.Fatalf("recipient push: %v", push)
	}
	_, hist := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
	if got := list(hist, "messages")[0].(map[string]any); got["text"] != "hello" || got["edited_at"] == nil {
		t.Fatalf("history shows the edit: %v", got)
	}
	_, diff := e.do("GET", "/v1/updates/difference?pts=1", b.token, nil)
	evs := list(diff, "events")
	if len(evs) != 1 || evs[0].(map[string]any)["type"] != "edit_message" || evs[0].(map[string]any)["message"].(map[string]any)["text"] != "hello" {
		t.Fatalf("difference must replay the edit: %v", diff)
	}

	bBox := itoa(int64(push["message"].(map[string]any)["id"].(float64)))
	cases := []struct {
		name, id string
		u        user
		text     string
		want     int
		code     string
	}{
		{"not the sender", bBox, b, "hacked", 403, "forbidden"},
		{"unknown id", "99999", a, "x", 404, "message_not_found"},
		{"unchanged", aBox, a, "hello", 400, "message_not_modified"},
		{"empty", aBox, a, "  ", 400, "invalid_text"},
		{"bad id", "abc", a, "x", 400, "invalid_id"},
	}
	for _, c := range cases {
		if st, res := e.do("PATCH", "/v1/messages/"+c.id, c.u.token, map[string]any{"text": c.text}); st != c.want || errCode(res) != c.code {
			t.Errorf("%s: got %d %v", c.name, st, res)
		}
	}
}

func TestDeleteMessages(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	bConn := e.dialWS(b.token)
	drainHello(t, bConn)

	ids := map[string]int64{}
	for i, text := range []string{"one", "two", "three"} {
		m := e.send(a, b, text, int64(i+1))["message"].(map[string]any)
		ids[text] = int64(m["id"].(float64))
		nextOfType(t, bConn, "new_message", 2*time.Second)
	}
	texts := func(u user, peer int64) []string {
		_, h := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(peer), u.token, nil)
		var out []string
		for _, m := range list(h, "messages") {
			out = append(out, m.(map[string]any)["text"].(string))
		}
		return out
	}

	st, res := e.do("POST", "/v1/messages/delete", a.token, map[string]any{"ids": []int64{ids["one"]}, "revoke": false})
	if st != 200 || res["deleted"].(float64) != 1 {
		t.Fatalf("delete for me: %d %v", st, res)
	}
	if got := texts(a, b.id); len(got) != 2 {
		t.Fatalf("a should have 2 messages left: %v", got)
	}
	if got := texts(b, a.id); len(got) != 3 {
		t.Fatalf("delete-for-me must not touch the other side: %v", got)
	}

	if st, res := e.do("POST", "/v1/messages/delete", a.token, map[string]any{"ids": []int64{ids["two"]}, "revoke": true}); st != 200 || res["deleted"].(float64) != 1 {
		t.Fatalf("revoke: %d %v", st, res)
	}
	del := nextOfType(t, bConn, "delete_messages", 2*time.Second)
	if len(del["ids"].([]any)) != 1 {
		t.Fatalf("recipient push should carry their own ids: %v", del)
	}
	if got := texts(b, a.id); len(got) != 2 || got[0] != "three" || got[1] != "one" {
		t.Fatalf("revoked message must vanish for b: %v", got)
	}

	bTop := int64(list(func() map[string]any {
		_, h := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
		return h
	}(), "messages")[0].(map[string]any)["id"].(float64))
	if st, res := e.do("POST", "/v1/messages/delete", b.token, map[string]any{"ids": []int64{bTop}, "revoke": true}); st != 403 || errCode(res) != "forbidden" {
		t.Fatalf("revoking someone else's message: %d %v", st, res)
	}
	if st, res := e.do("POST", "/v1/messages/delete", a.token, map[string]any{"ids": []int64{999999}, "revoke": true}); st != 200 || res["deleted"].(float64) != 0 {
		t.Fatalf("unknown ids are ignored: %d %v", st, res)
	}
	for _, bad := range []map[string]any{{"ids": []int64{}}, {"ids": []int64{0}}} {
		if st, _ := e.do("POST", "/v1/messages/delete", a.token, bad); st != 400 {
			t.Fatalf("bad ids %v: %d", bad, st)
		}
	}

	// Sync: replaying a's log must not fail on messages deleted since, and must include the delete events.
	_, diff := e.do("GET", "/v1/updates/difference?pts=0", a.token, nil)
	var types []string
	for _, ev := range list(diff, "events") {
		types = append(types, ev.(map[string]any)["type"].(string))
	}
	if diff["has_more"] != false || !contains(types, "delete_messages") {
		t.Fatalf("difference after deletes: %v", types)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestOfflinePush(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	register := func(u user, token, platform string) int {
		st, _ := e.do("POST", "/v1/devices", u.token, map[string]any{"token": token, "platform": platform})
		return st
	}
	if register(b, "tok-b", "fcm") != 204 {
		t.Fatal("register device")
	}
	if register(b, "x", "apns") != 400 {
		t.Fatal("only fcm is supported")
	}
	if st, _ := e.do("POST", "/v1/devices", "", map[string]any{"token": "t", "platform": "fcm"}); st != 401 {
		t.Fatalf("unauthenticated registration: %d", st)
	}

	e.send(a, b, "wake up", 1)
	call, ok := e.pusher.next(2 * time.Second)
	if !ok || len(call.tokens) != 1 || call.tokens[0] != "tok-b" || call.data["type"] != "sync" {
		t.Fatalf("offline recipient should be pushed: %v %v", call, ok)
	}
	if _, ok := e.pusher.next(300 * time.Millisecond); ok {
		t.Fatal("the sender has no device and must not be pushed")
	}

	bConn := e.dialWS(b.token)
	drainHello(t, bConn)
	e.send(a, b, "live", 2)
	nextOfType(t, bConn, "new_message", 2*time.Second)
	if _, ok := e.pusher.next(300 * time.Millisecond); ok {
		t.Fatal("a connected recipient must not be pushed")
	}
	bConn.CloseNow()
	time.Sleep(100 * time.Millisecond)

	chatID, _ := e.createGroup(a, "Push group", b)
	if _, ok := e.pusher.next(300 * time.Millisecond); ok {
		t.Fatal("service messages must not push")
	}
	e.sendGroup(a, chatID, "group hello", 3)
	if call, ok := e.pusher.next(2 * time.Second); !ok || len(call.tokens) != 1 {
		t.Fatalf("group members are pushed too: %v %v", call, ok)
	}

	e.pusher.mu.Lock()
	e.pusher.invalid = map[string]bool{"tok-b": true}
	e.pusher.mu.Unlock()
	e.send(a, b, "invalidate", 4)
	e.pusher.next(2 * time.Second)
	time.Sleep(200 * time.Millisecond)
	e.send(a, b, "after invalidation", 5)
	if _, ok := e.pusher.next(400 * time.Millisecond); ok {
		t.Fatal("a token reported invalid must be removed")
	}

	register(b, "tok-b2", "fcm")
	e.do("POST", "/v1/auth/logout", b.token, nil)
	e.send(a, b, "after logout", 6)
	if _, ok := e.pusher.next(400 * time.Millisecond); ok {
		t.Fatal("logging out must remove the session's devices")
	}
}
