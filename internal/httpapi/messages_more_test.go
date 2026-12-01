package httpapi_test

import (
	"fmt"
	"testing"
	"time"
)

func msgID(res map[string]any) int {
	return int(res["message"].(map[string]any)["id"].(float64))
}

func num(v any) int {
	f, _ := v.(float64)
	return int(f)
}

func userPeer(u user) map[string]any { return map[string]any{"type": "user", "id": u.id} }

func TestReplyIsShownUnderEachViewersID(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")

	e.send(a, b, "filler so the ids differ", 1)
	e.send(b, a, "question?", 2)
	_, bh := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", a.id), b.token, nil)
	bQuestion := num(list(bh, "messages")[0].(map[string]any)["id"])
	_, ah := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", b.id), a.token, nil)
	aQuestion := num(list(ah, "messages")[0].(map[string]any)["id"])

	st, res := e.do("POST", "/v1/messages", a.token, map[string]any{"peer": userPeer(b), "text": "answer", "random_id": 3, "reply_to": aQuestion})
	if st != 200 || num(res["message"].(map[string]any)["reply_to"]) != aQuestion {
		t.Fatalf("sender view of reply: %d %v", st, res)
	}
	_, bh = e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", a.id), b.token, nil)
	if got := num(list(bh, "messages")[0].(map[string]any)["reply_to"]); got != bQuestion {
		t.Fatalf("recipient sees reply_to %d, want their own id %d", got, bQuestion)
	}

	// A reply to an id the sender does not hold is sent as a plain message.
	_, res = e.do("POST", "/v1/messages", a.token, map[string]any{"peer": userPeer(b), "text": "x", "random_id": 4, "reply_to": 9999})
	if _, has := res["message"].(map[string]any)["reply_to"]; has {
		t.Fatalf("unknown reply target must be dropped: %v", res)
	}
}

func TestForwardKeepsOriginalAuthor(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")

	e.send(b, a, "worth sharing", 1)
	_, ah := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", b.id), a.token, nil)
	src := num(list(ah, "messages")[0].(map[string]any)["id"])

	body := map[string]any{"from_peer": userPeer(b), "ids": []int{src}, "random_ids": []int64{77}, "to_peer": userPeer(c)}
	st, res := e.do("POST", "/v1/messages/forward", a.token, body)
	if st != 200 || len(list(res, "results")) != 1 {
		t.Fatalf("forward: %d %v", st, res)
	}
	fwd := list(res, "results")[0].(map[string]any)["message"].(map[string]any)
	if fwd["text"] != "worth sharing" || int64(fwd["fwd_from"].(map[string]any)["from_id"].(float64)) != b.id {
		t.Fatalf("forwarded copy: %v", fwd)
	}
	// Retrying with the same random id does not create a second copy.
	if _, again := e.do("POST", "/v1/messages/forward", a.token, body); num(list(again, "results")[0].(map[string]any)["message"].(map[string]any)["id"]) != num(fwd["id"]) {
		t.Fatalf("repeated forward created a new message: %v", again)
	}
	_, ch := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", a.id), c.token, nil)
	if msgs := list(ch, "messages"); len(msgs) != 1 || int64(msgs[0].(map[string]any)["fwd_from"].(map[string]any)["from_id"].(float64)) != b.id {
		t.Fatalf("recipient history: %v", ch)
	}
	foundB := false
	for _, u := range list(ch, "users") {
		foundB = foundB || int64(u.(map[string]any)["id"].(float64)) == b.id
	}
	if !foundB {
		t.Fatalf("history must include the original author: %v", ch)
	}

	// Forwarding the forward still names b; drop_author sends a plain copy.
	_, ch2 := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", a.id), c.token, nil)
	cMsg := num(list(ch2, "messages")[0].(map[string]any)["id"])
	_, res = e.do("POST", "/v1/messages/forward", c.token, map[string]any{"from_peer": userPeer(a), "ids": []int{cMsg}, "random_ids": []int64{78}, "to_peer": userPeer(b)})
	if int64(list(res, "results")[0].(map[string]any)["message"].(map[string]any)["fwd_from"].(map[string]any)["from_id"].(float64)) != b.id {
		t.Fatalf("forward of forward: %v", res)
	}
	_, res = e.do("POST", "/v1/messages/forward", c.token, map[string]any{"from_peer": userPeer(a), "ids": []int{cMsg}, "random_ids": []int64{79}, "to_peer": userPeer(b), "drop_author": true})
	if _, has := list(res, "results")[0].(map[string]any)["message"].(map[string]any)["fwd_from"]; has {
		t.Fatalf("drop_author must not name the author: %v", res)
	}

	// Without from_peer the id alone picks the message, as the Telegram client sends it.
	_, res = e.do("POST", "/v1/messages/forward", a.token, map[string]any{"ids": []int{src}, "random_ids": []int64{81}, "to_peer": userPeer(c)})
	if r := list(res, "results"); len(r) != 1 || r[0].(map[string]any)["message"].(map[string]any)["text"] != "worth sharing" {
		t.Fatalf("forward without from_peer: %v", res)
	}

	// Ids from another chat are rejected.
	if st, _ := e.do("POST", "/v1/messages/forward", a.token, map[string]any{"from_peer": userPeer(c), "ids": []int{src}, "random_ids": []int64{80}, "to_peer": userPeer(c)}); st != 404 {
		t.Fatalf("forward of a message from the wrong chat: %d", st)
	}
}

func TestMessagesByIDsAndSearch(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")

	first := msgID(e.send(a, b, "Lunch at noon?", 1))
	e.send(a, b, "never mind", 2)
	e.send(a, c, "lunch with Bob", 3)
	e.send(a, b, "100% sure", 4)

	_, res := e.do("GET", fmt.Sprintf("/v1/messages/by-ids?ids=%d,9999", first), a.token, nil)
	if msgs := list(res, "messages"); len(msgs) != 1 || msgs[0].(map[string]any)["text"] != "Lunch at noon?" {
		t.Fatalf("by-ids: %v", res)
	}

	_, res = e.do("GET", fmt.Sprintf("/v1/messages/search?q=LUNCH&peer_type=user&peer_id=%d", b.id), a.token, nil)
	if msgs := list(res, "messages"); len(msgs) != 1 || num(res["count"]) != 1 {
		t.Fatalf("search in chat: %v", res)
	}
	_, res = e.do("GET", "/v1/messages/search?q=lunch", a.token, nil)
	if num(res["count"]) != 2 {
		t.Fatalf("global search: %v", res)
	}
	// LIKE wildcards in the query are matched literally.
	_, res = e.do("GET", "/v1/messages/search?q=0%25", a.token, nil)
	if num(res["count"]) != 1 {
		t.Fatalf("search for a literal %%: %v", res)
	}
	if st, _ := e.do("GET", "/v1/messages/search", a.token, nil); st != 400 {
		t.Fatalf("global search without q: %d", st)
	}
	if st, _ := e.do("GET", "/v1/messages/search?q=x&filter=nope", a.token, nil); st != 400 {
		t.Fatalf("unknown filter: %d", st)
	}
	// Paging: limit 1 then continue below the first hit.
	_, p1 := e.do("GET", "/v1/messages/search?q=lunch&limit=1", a.token, nil)
	id1 := num(list(p1, "messages")[0].(map[string]any)["id"])
	_, p2 := e.do("GET", fmt.Sprintf("/v1/messages/search?q=lunch&limit=1&offset_id=%d", id1), a.token, nil)
	if len(list(p2, "messages")) != 1 || num(list(p2, "messages")[0].(map[string]any)["id"]) >= id1 {
		t.Fatalf("second page: %v", p2)
	}
}

func TestDeleteHistory(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")

	e.send(a, b, "one", 1)
	e.send(b, a, "two", 2)

	// Clearing just for yourself leaves the other side untouched.
	st, res := e.do("POST", "/v1/messages/delete-history", a.token, map[string]any{"peer": userPeer(b)})
	if st != 200 || len(list(res, "events")) != 1 {
		t.Fatalf("clear: %d %v", st, res)
	}
	if ev := list(res, "events")[0].(map[string]any); ev["type"] != "delete_messages" || len(ev["ids"].([]any)) != 2 {
		t.Fatalf("clear event: %v", ev)
	}
	_, ad := e.do("GET", "/v1/dialogs", a.token, nil)
	_, bd := e.do("GET", "/v1/dialogs", b.token, nil)
	if len(list(ad, "dialogs")) != 0 || len(list(bd, "dialogs")) != 1 {
		t.Fatalf("after clear: a=%v b=%v", ad, bd)
	}

	// Revoking removes the chat for both sides.
	e.send(a, b, "three", 3)
	if st, _ := e.do("POST", "/v1/messages/delete-history", a.token, map[string]any{"peer": userPeer(b), "revoke": true}); st != 200 {
		t.Fatalf("revoke: %d", st)
	}
	_, bd = e.do("GET", "/v1/dialogs", b.token, nil)
	if len(list(bd, "dialogs")) != 0 {
		t.Fatalf("revoked chat still shown to b: %v", bd)
	}
	_, diff := e.do("GET", "/v1/updates/difference?pts=0", b.token, nil)
	last := list(diff, "events")[len(list(diff, "events"))-1].(map[string]any)
	if last["type"] != "delete_messages" || len(last["ids"].([]any)) != 3 {
		t.Fatalf("b's difference must end with the deletion of all three: %v", last)
	}
}

func TestPinnedMessages(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	chatID, _ := e.createGroup(a, "Team", b, c)
	group := map[string]any{"type": "chat", "id": chatID}

	pinMe := msgID(e.sendGroup(b, chatID, "meeting at 5", 1))
	st, res := e.do("POST", "/v1/messages/pin", b.token, map[string]any{"peer": group, "id": pinMe})
	if st != 200 {
		t.Fatalf("pin: %d %v", st, res)
	}
	evs := list(res, "events")
	if len(evs) != 2 || evs[0].(map[string]any)["type"] != "pinned_messages" || evs[1].(map[string]any)["type"] != "new_message" {
		t.Fatalf("pin events: %v", res)
	}
	svc := evs[1].(map[string]any)["message"].(map[string]any)
	if svc["service"].(map[string]any)["type"] != "pin_message" || num(svc["reply_to"]) != pinMe {
		t.Fatalf("pin service message: %v", svc)
	}

	// c sees the pin under their own ids, live in the difference and through the pinned filter.
	_, diff := e.do("GET", "/v1/updates/difference?pts=0", c.token, nil)
	var pinEv map[string]any
	for _, raw := range list(diff, "events") {
		if ev := raw.(map[string]any); ev["type"] == "pinned_messages" {
			pinEv = ev
		}
	}
	_, pinned := e.do("GET", fmt.Sprintf("/v1/messages/search?peer_type=chat&peer_id=%d&filter=pinned", chatID), c.token, nil)
	if pinEv == nil || pinEv["pinned"] != true || len(list(pinned, "messages")) != 1 {
		t.Fatalf("c's view: diff=%v pinned=%v", diff, pinned)
	}
	cPinned := list(pinned, "messages")[0].(map[string]any)
	if cPinned["pinned"] != true || num(pinEv["ids"].([]any)[0]) != num(cPinned["id"]) {
		t.Fatalf("pin ids for c: %v %v", pinEv, cPinned)
	}

	// Pinning again changes nothing; unpin all clears it.
	if _, again := e.do("POST", "/v1/messages/pin", b.token, map[string]any{"peer": group, "id": pinMe}); len(list(again, "events")) != 0 {
		t.Fatalf("second pin must be a no-op: %v", again)
	}
	_, res = e.do("POST", "/v1/messages/unpin-all", a.token, map[string]any{"peer": group})
	if evs := list(res, "events"); len(evs) != 1 || evs[0].(map[string]any)["pinned"] == true {
		t.Fatalf("unpin all: %v", res)
	}
	_, pinned = e.do("GET", fmt.Sprintf("/v1/messages/search?peer_type=chat&peer_id=%d&filter=pinned", chatID), c.token, nil)
	if len(list(pinned, "messages")) != 0 {
		t.Fatalf("still pinned: %v", pinned)
	}

	// Outsiders cannot pin.
	d := e.newUser("d@example.com", "dave_d")
	if st, _ := e.do("POST", "/v1/messages/pin", d.token, map[string]any{"peer": group, "id": 1}); st != 403 {
		t.Fatalf("outsider pin: %d", st)
	}
}
