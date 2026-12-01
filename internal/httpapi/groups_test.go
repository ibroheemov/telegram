package httpapi_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func (e *env) createGroup(creator user, title string, members ...user) (chatID int64, res map[string]any) {
	e.t.Helper()
	ids := []int64{}
	for _, m := range members {
		ids = append(ids, m.id)
	}
	st, res := e.do("POST", "/v1/groups", creator.token, map[string]any{"title": title, "user_ids": ids})
	if st != 200 {
		e.t.Fatalf("create group: %d %v", st, res)
	}
	return int64(res["chat"].(map[string]any)["id"].(float64)), res
}

func (e *env) sendGroup(from user, chatID int64, text string, randomID int64) map[string]any {
	e.t.Helper()
	st, res := e.do("POST", "/v1/messages", from.token, map[string]any{
		"peer": map[string]any{"type": "chat", "id": chatID}, "text": text, "random_id": randomID,
	})
	if st != 200 {
		e.t.Fatalf("send to group: %d %v", st, res)
	}
	return res
}

func (e *env) dialogFor(u user, chatID int64) map[string]any {
	e.t.Helper()
	_, res := e.do("GET", "/v1/dialogs", u.token, nil)
	for _, raw := range list(res, "dialogs") {
		d := raw.(map[string]any)
		p := d["peer"].(map[string]any)
		if p["type"] == "chat" && int64(p["id"].(float64)) == chatID {
			return d
		}
	}
	return nil
}

func TestCreateGroupAndChat(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")

	chatID, res := e.createGroup(a, "  Weekend plans  ", b, c, b)
	chat := res["chat"].(map[string]any)
	if chat["title"] != "Weekend plans" || chat["participants_count"].(float64) != 3 || chat["creator_id"].(float64) != float64(a.id) || chat["left"] != false {
		t.Fatalf("chat: %v", chat)
	}
	svc := res["message"].(map[string]any)["service"].(map[string]any)
	if svc["type"] != "chat_create" || len(svc["user_ids"].([]any)) != 3 {
		t.Fatalf("service message: %v", res["message"])
	}
	if len(list(res, "users")) != 3 {
		t.Fatalf("response should carry all member users: %v", res["users"])
	}

	for _, u := range []user{a, b, c} {
		d := e.dialogFor(u, chatID)
		if d == nil {
			t.Fatalf("user %d has no dialog for the new group", u.id)
		}
		if d["unread_count"].(float64) != 0 || d["read_outbox_max_id"].(float64) != 0 {
			t.Fatalf("service messages must not count as unread: %v", d)
		}
	}

	sent := e.sendGroup(a, chatID, "who is in?", 10)
	if sent["message"].(map[string]any)["out"] != true || sent["message"].(map[string]any)["peer"].(map[string]any)["type"] != "chat" {
		t.Fatalf("sender view: %v", sent)
	}
	e.sendGroup(b, chatID, "me!", 11)

	d := e.dialogFor(c, chatID)
	if d["unread_count"].(float64) != 2 || d["top_message"].(map[string]any)["text"] != "me!" || d["top_message"].(map[string]any)["out"] != false {
		t.Fatalf("member dialog after two messages: %v", d)
	}
	_, dl := e.do("GET", "/v1/dialogs", c.token, nil)
	if got := list(dl, "chats"); len(got) != 1 || got[0].(map[string]any)["title"] != "Weekend plans" {
		t.Fatalf("dialogs must include chat objects: %v", dl["chats"])
	}

	_, hist := e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID), c.token, nil)
	msgs := list(hist, "messages")
	if len(msgs) != 3 || msgs[0].(map[string]any)["text"] != "me!" || msgs[2].(map[string]any)["service"] == nil {
		t.Fatalf("group history: %v", msgs)
	}

	if dup := e.sendGroup(a, chatID, "who is in?", 10); dup["duplicate"] != true {
		t.Fatalf("group send must be idempotent: %v", dup)
	}
}

func TestGroupCreationValidation(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	cases := []struct {
		name string
		body map[string]any
		want int
		code string
	}{
		{"no title", map[string]any{"title": " ", "user_ids": []int64{b.id}}, 400, "invalid_title"},
		{"long title", map[string]any{"title": strings.Repeat("x", 129), "user_ids": []int64{b.id}}, 400, "invalid_title"},
		{"nobody else", map[string]any{"title": "solo", "user_ids": []int64{a.id}}, 400, "too_few_users"},
		{"unknown member", map[string]any{"title": "g", "user_ids": []int64{b.id, 999999999}}, 404, "user_not_found"},
	}
	for _, c := range cases {
		if st, res := e.do("POST", "/v1/groups", a.token, c.body); st != c.want || errCode(res) != c.code {
			t.Errorf("%s: got %d %v", c.name, st, res)
		}
	}
	if st, _ := e.do("POST", "/v1/groups", "", map[string]any{}); st != 401 {
		t.Errorf("unauthenticated: %d", st)
	}
}

func TestGroupMembershipRules(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	d := e.newUser("d@example.com", "dave_d")
	chatID, _ := e.createGroup(a, "Team", b)
	base := "/v1/groups/" + itoa(chatID)

	if st, res := e.do("POST", base+"/members", b.token, map[string]any{"user_id": c.id}); st != 200 || res["chat"].(map[string]any)["participants_count"].(float64) != 3 {
		t.Fatalf("any member may add: %d %v", st, res)
	}
	if e.dialogFor(c, chatID) == nil {
		t.Fatal("added member must get the group in their dialogs")
	}
	if st, res := e.do("POST", base+"/members", a.token, map[string]any{"user_id": c.id}); st != 409 || errCode(res) != "already_member" {
		t.Fatalf("duplicate add: %d %v", st, res)
	}
	if st, res := e.do("POST", base+"/members", d.token, map[string]any{"user_id": d.id}); st != 403 || errCode(res) != "not_a_member" {
		t.Fatalf("outsider add: %d %v", st, res)
	}
	if st, res := e.do("POST", base+"/members", a.token, map[string]any{"user_id": 999999999}); st != 404 || errCode(res) != "user_not_found" {
		t.Fatalf("unknown user: %d %v", st, res)
	}
	if st, res := e.do("POST", "/v1/groups/999999/members", a.token, map[string]any{"user_id": d.id}); st != 404 || errCode(res) != "chat_not_found" {
		t.Fatalf("unknown chat: %d %v", st, res)
	}

	if st, res := e.do("DELETE", base+"/members/"+itoa(a.id), b.token, nil); st != 403 || errCode(res) != "forbidden" {
		t.Fatalf("non-creator removing the creator: %d %v", st, res)
	}
	if st, res := e.do("DELETE", base+"/members/"+itoa(d.id), a.token, nil); st != 403 || errCode(res) != "not_a_member" {
		t.Fatalf("removing a non-member: %d %v", st, res)
	}
	st, res := e.do("DELETE", base+"/members/"+itoa(c.id), a.token, nil)
	if st != 200 || res["chat"].(map[string]any)["participants_count"].(float64) != 2 {
		t.Fatalf("creator removes member: %d %v", st, res)
	}

	cd := e.dialogFor(c, chatID)
	top := cd["top_message"].(map[string]any)["service"].(map[string]any)
	if top["type"] != "chat_delete_user" || top["user_id"].(float64) != float64(c.id) {
		t.Fatalf("removed member must see their removal: %v", cd)
	}
	_, cchats := e.do("GET", "/v1/dialogs", c.token, nil)
	if list(cchats, "chats")[0].(map[string]any)["left"] != true {
		t.Fatalf("removed member's chat must be marked left: %v", cchats["chats"])
	}
	if st, res := e.do("POST", "/v1/messages", c.token, map[string]any{"peer": map[string]any{"type": "chat", "id": chatID}, "text": "hello?", "random_id": 1}); st != 403 || errCode(res) != "not_a_member" {
		t.Fatalf("removed member must not send: %d %v", st, res)
	}
	if st, _ := e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID), c.token, nil); st != 200 {
		t.Fatalf("removed member keeps read access to history they received: %d", st)
	}
	e.sendGroup(a, chatID, "after removal", 5)
	if cd2 := e.dialogFor(c, chatID); cd2["top_message"].(map[string]any)["text"] == "after removal" {
		t.Fatal("removed member must not receive later messages")
	}

	if st, _ := e.do("POST", base+"/members", a.token, map[string]any{"user_id": c.id}); st != 200 {
		t.Fatalf("re-adding a former member: %d", st)
	}
	if st, _ := e.do("DELETE", base+"/members/"+itoa(b.id), b.token, nil); st != 200 {
		t.Fatalf("leaving: %d", st)
	}
	if st, res := e.do("GET", base, b.token, nil); st != 403 {
		t.Fatalf("someone who left cannot list members: %d %v", st, res)
	}
	st, res = e.do("GET", base, a.token, nil)
	members := list(res, "members")
	if st != 200 || len(members) != 2 || members[0].(map[string]any)["role"] != "creator" || len(list(res, "users")) != 2 {
		t.Fatalf("members: %d %v", st, res)
	}
}

func TestRenameGroup(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	chatID, res := e.createGroup(a, "Old name", b)
	v1 := res["chat"].(map[string]any)["version"].(float64)

	st, res := e.do("PATCH", "/v1/groups/"+itoa(chatID), b.token, map[string]any{"title": "New name"})
	if st != 200 || res["chat"].(map[string]any)["title"] != "New name" || res["chat"].(map[string]any)["version"].(float64) <= v1 {
		t.Fatalf("rename: %d %v", st, res)
	}
	svc := e.dialogFor(a, chatID)["top_message"].(map[string]any)["service"].(map[string]any)
	if svc["type"] != "chat_edit_title" || svc["title"] != "New name" {
		t.Fatalf("other members see the rename: %v", svc)
	}
	_, fetched := e.do("GET", "/v1/chats?ids="+itoa(chatID)+",424242", a.token, nil)
	if got := list(fetched, "chats"); len(got) != 1 || got[0].(map[string]any)["title"] != "New name" {
		t.Fatalf("chats lookup must return only chats the caller belongs to: %v", fetched)
	}
	if st, res := e.do("PATCH", "/v1/groups/"+itoa(chatID), b.token, map[string]any{"title": ""}); st != 400 || errCode(res) != "invalid_title" {
		t.Fatalf("empty title: %d %v", st, res)
	}
}

func TestGroupReadState(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	chatID, _ := e.createGroup(a, "Readers", b, c)
	e.sendGroup(a, chatID, "one", 1)
	e.sendGroup(a, chatID, "two", 2)

	top := int(e.dialogFor(b, chatID)["top_message"].(map[string]any)["id"].(float64))
	st, rr := e.do("POST", "/v1/messages/read", b.token, map[string]any{"peer": map[string]any{"type": "chat", "id": chatID}, "max_id": top})
	if st != 200 || rr["advanced"] != true {
		t.Fatalf("read: %d %v", st, rr)
	}
	if d := e.dialogFor(b, chatID); d["unread_count"].(float64) != 0 || d["read_inbox_max_id"].(float64) != float64(top) {
		t.Fatalf("reader: %v", d)
	}
	if d := e.dialogFor(c, chatID); d["unread_count"].(float64) != 2 {
		t.Fatalf("other members keep their own unread counts: %v", d)
	}
	if d := e.dialogFor(a, chatID); d["read_outbox_max_id"].(float64) != 0 {
		t.Fatalf("groups have no per-message read receipts: %v", d)
	}
	_, diff := e.do("GET", "/v1/updates/difference?pts=0", b.token, nil)
	evs := list(diff, "events")
	last := evs[len(evs)-1].(map[string]any)
	if last["type"] != "read_inbox" || last["peer"].(map[string]any)["type"] != "chat" || len(list(diff, "chats")) != 1 {
		t.Fatalf("difference should carry the chat read event and the chat object: %v", diff)
	}
}

func TestGroupWebSocketDelivery(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	bConn := e.dialWS(b.token)
	cConn := e.dialWS(c.token)
	readWS(t, bConn, 2*time.Second)
	readWS(t, cConn, 2*time.Second)

	chatID, _ := e.createGroup(a, "Live", b, c)
	got, ok := readWS(t, bConn, 2*time.Second)
	if !ok || got["type"] != "new_message" || got["message"].(map[string]any)["service"].(map[string]any)["type"] != "chat_create" {
		t.Fatalf("member should get the creation message: %v", got)
	}
	if chats := list(got, "chats"); len(chats) != 1 || chats[0].(map[string]any)["title"] != "Live" || len(list(got, "users")) != 3 {
		t.Fatalf("push must carry the chat and its users: %v", got)
	}
	readWS(t, cConn, 2*time.Second)

	e.sendGroup(a, chatID, "hello group", 1)
	for _, conn := range []*websocket.Conn{bConn, cConn} {
		msg, ok := readWS(t, conn, 2*time.Second)
		if !ok || msg["message"].(map[string]any)["text"] != "hello group" || msg["message"].(map[string]any)["peer"].(map[string]any)["type"] != "chat" {
			t.Fatalf("group push: %v", msg)
		}
	}

	e.do("DELETE", "/v1/groups/"+itoa(chatID)+"/members/"+itoa(c.id), a.token, nil)
	removed, ok := readWS(t, cConn, 2*time.Second)
	if !ok || removed["message"].(map[string]any)["service"].(map[string]any)["type"] != "chat_delete_user" || list(removed, "chats")[0].(map[string]any)["left"] != true {
		t.Fatalf("removed member's push: %v", removed)
	}
	stay, ok := readWS(t, bConn, 2*time.Second)
	if !ok || list(stay, "chats")[0].(map[string]any)["left"] != false || list(stay, "chats")[0].(map[string]any)["participants_count"].(float64) != 2 {
		t.Fatalf("remaining member's push: %v", stay)
	}
}

func TestConcurrentGroupSends(t *testing.T) {
	e := setup(t, 15*time.Minute)
	users := []user{e.newUser("a@example.com", "alice_a"), e.newUser("b@example.com", "bobby_b"), e.newUser("c@example.com", "carol_c")}
	chatID, _ := e.createGroup(users[0], "Busy", users[1], users[2])

	const perUser = 12
	var wg sync.WaitGroup
	statuses := make(chan int, perUser*len(users))
	for _, u := range users {
		for i := 0; i < perUser; i++ {
			wg.Add(1)
			go func(u user, id int64) {
				defer wg.Done()
				st, _ := e.do("POST", "/v1/messages", u.token, map[string]any{
					"peer": map[string]any{"type": "chat", "id": chatID}, "text": "x", "random_id": id,
				})
				statuses <- st
			}(u, int64(i+1))
		}
	}
	wg.Wait()
	close(statuses)
	for st := range statuses {
		if st != 200 {
			t.Fatalf("concurrent group send failed with %d", st)
		}
	}
	for _, u := range users {
		_, diff := e.do("GET", "/v1/updates/difference?pts=0&limit=500", u.token, nil)
		evs := list(diff, "events")
		if len(evs) != perUser*len(users)+1 {
			t.Fatalf("expected %d events, got %d", perUser*len(users)+1, len(evs))
		}
		for i, ev := range evs {
			if int(ev.(map[string]any)["pts"].(float64)) != i+1 {
				t.Fatalf("pts must be contiguous, event %d has %v", i, ev)
			}
		}
	}
}
