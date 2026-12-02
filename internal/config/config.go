package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

type SMTP struct {
	Host string
	Port int
	User string
	Pass string
	From string
}

type Config struct {
	Env         string
	HTTPAddr    string
	DatabaseURL string
	JWTSecret   string
	// AdminPassword sets the admin sign-in password; unset, the server generates one and logs it once.
	AdminPassword string
	// AdminReset makes the server generate (and log) a new admin password on start.
	AdminReset     bool
	DevFixedCode   string
	FCMCredentials string
	MaxUploadBytes int64
	AllowLogMailer bool // outside dev, print login codes to the log instead of emailing them
	TURNHost       string
	TURNPort       int
	TURNSecret     string
	StorageDriver  string // "local" or "s3"
	MediaDir       string
	S3Endpoint     string
	S3AccessKey    string
	S3SecretKey    string
	S3Bucket       string
	S3UseSSL       bool
	AccessTTL      time.Duration
	RefreshTTL     time.Duration
	CodeTTL        time.Duration
	SMTP           SMTP
}

func (c Config) IsDev() bool { return c.Env == "dev" }

func Load() (Config, error) {
	c := Config{
		Env:            getenv("JAMGRAM_ENV", "dev"),
		HTTPAddr:       getenv("HTTP_ADDR", ":8080"),
		DatabaseURL:    os.Getenv("DATABASE_URL"),
		FCMCredentials: os.Getenv("FCM_CREDENTIALS_FILE"),
		MaxUploadBytes: int64(getenvInt("MAX_UPLOAD_MB", 100)) << 20,
		AllowLogMailer: os.Getenv("ALLOW_LOG_MAILER") == "true",
		TURNHost:       os.Getenv("TURN_HOST"),
		TURNPort:       getenvInt("TURN_PORT", 3478),
		TURNSecret:     os.Getenv("TURN_SECRET"),
		StorageDriver:  getenv("STORAGE_DRIVER", "local"),
		MediaDir:       getenv("MEDIA_DIR", "./data/media"),
		S3Endpoint:     os.Getenv("S3_ENDPOINT"),
		S3AccessKey:    os.Getenv("S3_ACCESS_KEY"),
		S3SecretKey:    os.Getenv("S3_SECRET_KEY"),
		S3Bucket:       getenv("S3_BUCKET", "jamgram-media"),
		S3UseSSL:       os.Getenv("S3_USE_SSL") == "true",
		JWTSecret:      os.Getenv("JWT_SECRET"),
		AdminPassword:  os.Getenv("ADMIN_PASSWORD"),
		AdminReset:     os.Getenv("ADMIN_PASSWORD_RESET") == "true",
		AccessTTL:      15 * time.Minute,
		RefreshTTL:     90 * 24 * time.Hour,
		CodeTTL:        10 * time.Minute,
		SMTP: SMTP{
			Host: os.Getenv("SMTP_HOST"),
			User: os.Getenv("SMTP_USER"),
			Pass: os.Getenv("SMTP_PASS"),
			From: os.Getenv("SMTP_FROM"),
		},
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if c.AdminPassword != "" && len(c.AdminPassword) < 12 {
		return c, errors.New("ADMIN_PASSWORD must be at least 12 characters (or leave it unset to use a generated one)")
	}
	if c.TURNHost != "" && c.TURNSecret == "" {
		return c, errors.New("TURN_SECRET is required when TURN_HOST is set")
	}
	switch c.StorageDriver {
	case "local":
	case "s3":
		if c.S3Endpoint == "" || c.S3AccessKey == "" || c.S3SecretKey == "" {
			return c, errors.New("S3_ENDPOINT, S3_ACCESS_KEY and S3_SECRET_KEY are required when STORAGE_DRIVER=s3")
		}
	default:
		return c, fmt.Errorf("STORAGE_DRIVER must be local or s3, got %q", c.StorageDriver)
	}
	if p := os.Getenv("SMTP_PORT"); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil {
			return c, fmt.Errorf("invalid SMTP_PORT: %w", err)
		}
		c.SMTP.Port = port
	} else {
		c.SMTP.Port = 587
	}
	if c.IsDev() {
		c.DevFixedCode = os.Getenv("DEV_FIXED_CODE")
		if c.JWTSecret == "" {
			c.JWTSecret = "dev-only-insecure-secret-change-me-0123456789"
		}
		return c, nil
	}
	// Without JWT_SECRET the server creates a signing key on first start and keeps it in the database.
	if c.JWTSecret != "" && len(c.JWTSecret) < 32 {
		return c, errors.New("JWT_SECRET must be at least 32 characters outside dev (or leave it unset to use a generated one)")
	}
	if (c.SMTP.Host == "" || c.SMTP.From == "") && !c.AllowLogMailer {
		return c, errors.New("SMTP_HOST and SMTP_FROM are required outside dev (or set ALLOW_LOG_MAILER=true to read login codes from the server log)")
	}
	return c, nil
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getenvInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}
