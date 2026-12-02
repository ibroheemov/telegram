package httpapi_test

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// nextCallEvent waits for a "call" push on the connection, skipping other events.
func nextCallEvent(t *testing.T, ws interface{}, read func() (map[string]any, bool)) map[string]any {
	t.Helper()
	for i := 0; i < 8; i++ {
		ev, ok := read()
		if !ok {
			break
		}
		if ev["type"] == "call" {
			return ev["call"].(map[string]any)
		}
	}
	t.Fatal("no call event arrived")
	return nil
}

func TestCallHandshake(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	wsA := e.dialWS(a.token)
	defer wsA.CloseNow()
	wsB := e.dialWS(b.token)
	defer wsB.CloseNow()
	readA := func() (map[string]any, bool) { return readWS(t, wsA, 3*time.Second) }
	readB := func() (map[string]any, bool) { return readWS(t, wsB, 3*time.Second) }

	st, cfg := e.do("GET", "/v1/calls/config", a.token, nil)
	if st != 200 || cfg["g"].(float64) != 3 || len(cfg["p"].(string)) < 300 || len(cfg["random"].(string)) < 300 {
		t.Fatalf("call config: %d %v", st, cfg)
	}

	gaHash := base64.StdEncoding.EncodeToString(sha256.New().Sum([]byte("g_a")))
	if st, r := e.do("POST", "/v1/calls", a.token, map[string]any{"user_id": a.id, "g_a_hash": gaHash}); st != 400 && st != 422 {
		t.Fatalf("calling yourself: %d %v", st, r)
	}
	st, res := e.do("POST", "/v1/calls", a.token, map[string]any{"user_id": b.id, "g_a_hash": gaHash, "protocol": map[string]any{"udp_p2p": true, "min_layer": 65, "max_layer": 92, "library_versions": []string{"2.7.7", "9.0.0", "5.0.0"}}})
	if st != 200 {
		t.Fatalf("start call: %d %v", st, res)
	}
	call := res["call"].(map[string]any)
	id := itoa(int64(call["id"].(float64)))
	if call["state"] != "requested" || call["caller_id"].(float64) != float64(a.id) || call["callee_id"].(float64) != float64(b.id) {
		t.Fatalf("created call: %v", call)
	}
	ring := nextCallEvent(t, wsB, readB)
	if ring["state"] != "requested" || ring["g_a_hash"] != gaHash || ring["g_b"] != nil || ring["protocol"].(map[string]any)["udp_p2p"] != true {
		t.Fatalf("ring event: %v", ring)
	}

	// Only the callee can answer, only the caller can confirm; outsiders do not see the call at all.
	if st, _ := e.do("POST", "/v1/calls/"+id+"/accept", a.token, map[string]any{"g_b": b64("gb")}); st != 409 {
		t.Fatalf("caller accepting own call: %d", st)
	}
	if st, _ := e.do("POST", "/v1/calls/"+id+"/received", c.token, nil); st != 404 {
		t.Fatalf("outsider: %d", st)
	}
	if st, _ := e.do("GET", "/v1/calls/"+id, c.token, nil); st != 404 {
		t.Fatalf("outsider get: %d", st)
	}
	if st, _ := e.do("POST", "/v1/calls/"+id+"/confirm", a.token, map[string]any{"g_a": b64("ga"), "key_fingerprint": 5}); st != 409 {
		t.Fatalf("confirm before accept: %d", st)
	}

	if st, _ := e.do("POST", "/v1/calls/"+id+"/received", b.token, nil); st != 200 {
		t.Fatalf("received: %d", st)
	}
	if got := nextCallEvent(t, wsA, readA); got["state"] != "requested" || got["receive_date"] == nil {
		t.Fatalf("caller should see ringing: %v", got)
	}

	// While they are in a call, others get busy instead of ringing.
	st, res = e.do("POST", "/v1/calls", c.token, map[string]any{"user_id": b.id, "g_a_hash": gaHash})
	if st != 200 || res["call"].(map[string]any)["state"] != "discarded" || res["call"].(map[string]any)["reason"] != "busy" {
		t.Fatalf("busy: %d %v", st, res)
	}

	st, res = e.do("POST", "/v1/calls/"+id+"/accept", b.token, map[string]any{"g_b": b64("gb"), "protocol": map[string]any{"udp_p2p": true, "min_layer": 70, "max_layer": 100, "library_versions": []string{"9.0.0", "5.0.0", "13.0.0"}}})
	if st != 200 || res["call"].(map[string]any)["state"] != "accepted" || res["call"].(map[string]any)["g_b"] != nil {
		t.Fatalf("accept: %d %v", st, res)
	}
	agreed := res["call"].(map[string]any)["protocol"].(map[string]any)
	if v := agreed["library_versions"].([]any); len(v) != 1 || v[0] != "5.0.0" || agreed["min_layer"].(float64) != 70 || agreed["max_layer"].(float64) != 92 {
		t.Fatalf("agreed protocol: %v", agreed)
	}
	acc := nextCallEvent(t, wsA, readA)
	if acc["state"] != "accepted" || acc["g_b"] != b64("gb") {
		t.Fatalf("caller should get g_b: %v", acc)
	}

	st, res = e.do("POST", "/v1/calls/"+id+"/confirm", a.token, map[string]any{"g_a": b64("ga"), "key_fingerprint": int64(-1234567890123), "protocol": map[string]any{"udp_p2p": true}})
	if st != 200 {
		t.Fatalf("confirm: %d %v", st, res)
	}
	mine := res["call"].(map[string]any)
	if mine["state"] != "confirmed" || mine["g_a"] != nil || len(mine["connections"].([]any)) != 1 {
		t.Fatalf("caller's confirmed view: %v", mine)
	}
	conn := mine["connections"].([]any)[0].(map[string]any)
	if conn["host"] != "turn.test" || conn["turn"] != true || !strings.Contains(conn["username"].(string), ":") || conn["password"] == "" {
		t.Fatalf("turn connection: %v", conn)
	}
	theirs := nextCallEvent(t, wsB, readB)
	if theirs["state"] != "confirmed" || theirs["g_a"] != b64("ga") || theirs["key_fingerprint"].(float64) != -1234567890123 || len(theirs["connections"].([]any)) != 1 {
		t.Fatalf("callee's confirmed view: %v", theirs)
	}
	if theirs["connections"].([]any)[0].(map[string]any)["username"] == conn["username"] {
		t.Fatal("relay credentials must be per user")
	}

	// Signaling data goes to the other side only, and only while the call is live.
	if st, _ := e.do("POST", "/v1/calls/"+id+"/signal", a.token, map[string]any{"data": b64("offer")}); st != 204 {
		t.Fatalf("signal: %d", st)
	}
	sig := func() map[string]any {
		for i := 0; i < 8; i++ {
			ev, ok := readB()
			if !ok {
				break
			}
			if ev["type"] == "call_signal" {
				return ev
			}
		}
		return nil
	}()
	if sig == nil || sig["data"] != b64("offer") || sig["call_id"].(float64) != mine["id"].(float64) {
		t.Fatalf("callee did not get the signal: %v", sig)
	}
	if st, _ := e.do("POST", "/v1/calls/"+id+"/signal", c.token, map[string]any{"data": b64("x")}); st != 404 {
		t.Fatalf("outsider signal: %d", st)
	}

	// Hanging up ends it for both, is idempotent, and leaves a call message in the chat.
	st, res = e.do("POST", "/v1/calls/"+id+"/discard", a.token, map[string]any{"reason": "hangup", "duration": 42})
	if st != 200 || res["call"].(map[string]any)["state"] != "discarded" {
		t.Fatalf("discard: %d %v", st, res)
	}
	if got := nextCallEvent(t, wsB, readB); got["state"] != "discarded" || got["reason"] != "hangup" || got["duration"].(float64) != 42 {
		t.Fatalf("callee should see the end: %v", got)
	}
	if st, res = e.do("POST", "/v1/calls/"+id+"/discard", b.token, map[string]any{"reason": "busy", "duration": 1}); st != 200 || res["call"].(map[string]any)["reason"] != "hangup" {
		t.Fatalf("second discard must not rewrite the outcome: %d %v", st, res)
	}
	_, hist := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
	var svc map[string]any
	for _, raw := range list(hist, "messages") {
		if m := raw.(map[string]any); m["service"] != nil && m["service"].(map[string]any)["type"] == "phone_call" {
			svc = m["service"].(map[string]any)
		}
	}
	if svc == nil || svc["reason"] != "hangup" || svc["duration"].(float64) != 42 {
		t.Fatalf("call message missing from the chat: %v", hist)
	}
	// The call is over, so the callee is free again.
	if _, res = e.do("POST", "/v1/calls", c.token, map[string]any{"user_id": b.id, "g_a_hash": gaHash}); res["call"].(map[string]any)["state"] != "requested" {
		t.Fatalf("callee still busy after the call ended: %v", res)
	}
}

func TestRingingCallReachesLateConnection(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	gaHash := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if st, r := e.do("POST", "/v1/calls", a.token, map[string]any{"user_id": b.id, "g_a_hash": gaHash}); st != 200 {
		t.Fatalf("start: %d %v", st, r)
	}
	ws := e.dialWS(b.token)
	defer ws.CloseNow()
	got := nextCallEvent(t, ws, func() (map[string]any, bool) { return readWS(t, ws, 3*time.Second) })
	if got["state"] != "requested" || got["caller_id"].(float64) != float64(a.id) {
		t.Fatalf("late connection did not ring: %v", got)
	}

	// The caller cancelling before an answer is a missed call for the callee.
	id := itoa(int64(got["id"].(float64)))
	if st, _ := e.do("POST", "/v1/calls/"+id+"/discard", a.token, map[string]any{"reason": "missed"}); st != 200 {
		t.Fatalf("cancel: %d", st)
	}
	_, hist := e.do("GET", "/v1/dialogs", b.token, nil)
	top := list(hist, "dialogs")[0].(map[string]any)["top_message"].(map[string]any)
	if top["service"] == nil || top["service"].(map[string]any)["reason"] != "missed" {
		t.Fatalf("callee's dialog should end with the missed call: %v", top)
	}
}
