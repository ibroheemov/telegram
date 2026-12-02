package httpapi_test

import (
	"testing"
	"time"
)

func TestAdminPasswordSignIn(t *testing.T) {
	e := setup(t, 15*time.Minute)

	if st, res := e.do("POST", "/v1/auth/admin-sign-in", "", map[string]string{"password": "nope"}); st != 401 || errCode(res) != "invalid_password" {
		t.Fatalf("wrong password: %d %v", st, res)
	}
	st, res := e.do("POST", "/v1/auth/admin-sign-in", "", map[string]string{"password": testAdminPassword, "device": "test"})
	if st != 200 || res["access_token"] == nil || res["refresh_token"] == nil {
		t.Fatalf("admin sign-in: %d %v", st, res)
	}
	user := res["user"].(map[string]any)
	if user["email"] != "admin@jamgram.local" || res["is_new"] != true {
		t.Fatalf("admin account: %v", res)
	}
	token := res["access_token"].(string)
	if st, me := e.do("GET", "/v1/me", token, nil); st != 200 || me["id"] != user["id"] {
		t.Fatalf("admin session: %d %v", st, me)
	}
	// Signing in again reuses the same account.
	_, again := e.do("POST", "/v1/auth/admin-sign-in", "", map[string]string{"password": testAdminPassword})
	if again["user"].(map[string]any)["id"] != user["id"] || again["is_new"] != false {
		t.Fatalf("second sign-in: %v", again)
	}
	// Five wrong passwords lock admin sign-in, even for the right one.
	for i := 0; i < 5; i++ {
		e.do("POST", "/v1/auth/admin-sign-in", "", map[string]string{"password": "guess"})
	}
	if st, res := e.do("POST", "/v1/auth/admin-sign-in", "", map[string]string{"password": testAdminPassword}); st != 429 || errCode(res) != "too_many_attempts" {
		t.Fatalf("locked: %d %v", st, res)
	}
}
