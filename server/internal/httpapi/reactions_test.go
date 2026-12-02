package httpapi_test

import (
	"testing"
	"time"
)

func reactionsOf(msg map[string]any) map[string][2]any {
	out := map[string][2]any{}
	for _, raw := range list(msg, "reactions") {
		r := raw.(map[string]any)
		out[r["emoji"].(string)] = [2]any{r["count"], r["chosen"]}
	}
	return out
}

func TestReactionsInPrivateChat(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	sent := e.send(a, b, "hi", 1)["message"].(map[string]any)
	aBox := itoa(int64(sent["id"].(float64)))
	_, bd := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
	bBox := itoa(int64(list(bd, "messages")[0].(map[string]any)["id"].(float64)))

	wsA := e.dialWS(a.token)
	defer wsA.CloseNow()

	if st, r := e.do("PUT", "/v1/messages/"+bBox+"/reaction", b.token, map[string]any{"emoji": "🦄"}); st != 400 || errCode(r) != "invalid_reaction" {
		t.Fatalf("unsupported emoji: %d %v", st, r)
	}
	if st, _ := e.do("PUT", "/v1/messages/9999/reaction", b.token, map[string]any{"emoji": "👍"}); st != 404 {
		t.Fatalf("unknown message: %d", st)
	}

	st, res := e.do("PUT", "/v1/messages/"+bBox+"/reaction", b.token, map[string]any{"emoji": "👍"})
	if st != 200 {
		t.Fatalf("react: %d %v", st, res)
	}
	if got := reactionsOf(res["message"].(map[string]any))["👍"]; got[0] != float64(1) || got[1] != true {
		t.Fatalf("reactor's view: %v", res)
	}

	// The sender sees the reaction live, as not chosen by them, and again in history and difference.
	var live map[string]any
	for i := 0; i < 4 && live == nil; i++ {
		ev, ok := readWS(t, wsA, 3*time.Second)
		if !ok {
			break
		}
		if ev["type"] == "message_reactions" {
			live = ev
		}
	}
	if live == nil {
		t.Fatal("sender did not get the reaction over the websocket")
	}
	if got := reactionsOf(live["message"].(map[string]any))["👍"]; got[0] != float64(1) || got[1] != false {
		t.Fatalf("sender's live view: %v", live)
	}
	_, ah := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(b.id), a.token, nil)
	if got := reactionsOf(list(ah, "messages")[0].(map[string]any))["👍"]; got[0] != float64(1) || got[1] != false {
		t.Fatalf("history: %v", ah)
	}
	_, dl := e.do("GET", "/v1/dialogs", a.token, nil)
	if got := reactionsOf(list(dl, "dialogs")[0].(map[string]any)["top_message"].(map[string]any))["👍"]; got[0] != float64(1) {
		t.Fatalf("dialog top message: %v", dl)
	}
	_, diff := e.do("GET", "/v1/updates/difference?pts=1", a.token, nil)
	if !containsText(diff, "\"reactions\"") {
		t.Fatalf("difference lacks the reaction: %v", diff)
	}

	// Both can react; changing replaces, repeating changes nothing, removing clears.
	if st, _ := e.do("PUT", "/v1/messages/"+aBox+"/reaction", a.token, map[string]any{"emoji": "👍"}); st != 200 {
		t.Fatalf("sender reacts: %d", st)
	}
	_, res = e.do("PUT", "/v1/messages/"+bBox+"/reaction", b.token, map[string]any{"emoji": "❤"})
	got := reactionsOf(res["message"].(map[string]any))
	if got["👍"][0] != float64(1) || got["👍"][1] != false || got["❤"][1] != true {
		t.Fatalf("after switching: %v", got)
	}
	if _, res = e.do("PUT", "/v1/messages/"+bBox+"/reaction", b.token, map[string]any{"emoji": "❤"}); res["unchanged"] != true {
		t.Fatalf("repeat: %v", res)
	}
	_, res = e.do("DELETE", "/v1/messages/"+bBox+"/reaction", b.token, nil)
	if got := reactionsOf(res["message"].(map[string]any)); len(got) != 1 || got["👍"][0] != float64(1) {
		t.Fatalf("after removing: %v", got)
	}
	if _, res = e.do("DELETE", "/v1/messages/"+bBox+"/reaction", b.token, nil); res["unchanged"] != true {
		t.Fatalf("removing nothing: %v", res)
	}
}

func TestReactionsInGroupAndPermissions(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	d := e.newUser("d@example.com", "dave_d")
	chatID, _ := e.createGroup(a, "team", b, c)
	sent := e.sendGroup(a, chatID, "hello all", 1)["message"].(map[string]any)
	_ = sent

	box := func(u user) string {
		_, h := e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID), u.token, nil)
		ms := list(h, "messages")
		return itoa(int64(ms[0].(map[string]any)["id"].(float64)))
	}
	for _, u := range []user{b, c} {
		if st, r := e.do("PUT", "/v1/messages/"+box(u)+"/reaction", u.token, map[string]any{"emoji": "🔥"}); st != 200 {
			t.Fatalf("member reacts: %d %v", st, r)
		}
	}
	_, h := e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID), a.token, nil)
	if got := reactionsOf(list(h, "messages")[0].(map[string]any))["🔥"]; got[0] != float64(2) || got[1] != false {
		t.Fatalf("group count: %v", h)
	}

	// Someone outside the chat cannot use another user's mailbox id; service messages take no reactions.
	if st, _ := e.do("PUT", "/v1/messages/"+box(a)+"/reaction", d.token, map[string]any{"emoji": "👍"}); st != 404 {
		t.Fatalf("outsider: %d", st)
	}
	_, hist := e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID)+"&limit=10", a.token, nil)
	for _, raw := range list(hist, "messages") {
		m := raw.(map[string]any)
		if m["service"] != nil {
			if st, _ := e.do("PUT", "/v1/messages/"+itoa(int64(m["id"].(float64)))+"/reaction", a.token, map[string]any{"emoji": "👍"}); st != 403 {
				t.Fatalf("reacting to a service message: %d", st)
			}
		}
	}
}

func containsText(m map[string]any, s string) bool {
	return len(s) > 0 && bytesContains(mustJSON(m), s)
}
