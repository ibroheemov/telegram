package config

import "testing"

func env(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"JAMGRAM_ENV", "DATABASE_URL", "JWT_SECRET", "SMTP_HOST", "SMTP_FROM", "ALLOW_LOG_MAILER", "TURN_HOST", "TURN_SECRET", "ADMIN_PASSWORD", "ADMIN_PASSWORD_RESET"} {
		t.Setenv(k, "")
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestProductionRequiresMailUnlessLoggingIsAllowed(t *testing.T) {
	base := map[string]string{"JAMGRAM_ENV": "prod", "DATABASE_URL": "postgres://x", "JWT_SECRET": "0123456789abcdef0123456789abcdef"}
	env(t, base)
	if _, err := Load(); err == nil {
		t.Fatal("production without SMTP must be refused")
	}
	env(t, map[string]string{"JAMGRAM_ENV": "prod", "DATABASE_URL": "postgres://x", "JWT_SECRET": base["JWT_SECRET"], "ALLOW_LOG_MAILER": "true"})
	if c, err := Load(); err != nil || c.DevFixedCode != "" {
		t.Fatalf("log mailer opt-in: %v %+v", err, c)
	}
	env(t, map[string]string{"JAMGRAM_ENV": "prod", "DATABASE_URL": "postgres://x", "JWT_SECRET": "short", "ALLOW_LOG_MAILER": "true"})
	if _, err := Load(); err == nil {
		t.Fatal("a short JWT secret must be refused")
	}
	env(t, map[string]string{"JAMGRAM_ENV": "prod", "DATABASE_URL": "postgres://x", "ALLOW_LOG_MAILER": "true"})
	if c, err := Load(); err != nil || c.JWTSecret != "" {
		t.Fatalf("an unset JWT secret is left to the database: %v %q", err, c.JWTSecret)
	}
}

func TestTurnNeedsASecret(t *testing.T) {
	env(t, map[string]string{"DATABASE_URL": "postgres://x", "TURN_HOST": "1.2.3.4"})
	if _, err := Load(); err == nil {
		t.Fatal("TURN_HOST without TURN_SECRET must be refused")
	}
}

func TestAdminPasswordLength(t *testing.T) {
	env(t, map[string]string{"JAMGRAM_ENV": "prod", "DATABASE_URL": "postgres://x", "ALLOW_LOG_MAILER": "true", "ADMIN_PASSWORD": "short"})
	if _, err := Load(); err == nil {
		t.Fatal("a short ADMIN_PASSWORD must be refused")
	}
	env(t, map[string]string{"JAMGRAM_ENV": "prod", "DATABASE_URL": "postgres://x", "ALLOW_LOG_MAILER": "true", "ADMIN_PASSWORD": "long-enough-password", "ADMIN_PASSWORD_RESET": "true"})
	if c, err := Load(); err != nil || c.AdminPassword == "" || !c.AdminReset {
		t.Fatalf("admin settings: %v %+v", err, c)
	}
}
