package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/config"
	"github.com/ibroheemov/jamgram-server/internal/httpapi"
	"github.com/ibroheemov/jamgram-server/internal/push"
	"github.com/ibroheemov/jamgram-server/internal/realtime"
	"github.com/ibroheemov/jamgram-server/internal/storage"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func randomSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

const adminSecretName = "admin_password_bcrypt"

// adminPasswordHash returns the bcrypt hash of the admin password: ADMIN_PASSWORD when set, otherwise one the
// server generated on its first start (or on a start with ADMIN_PASSWORD_RESET=true). A generated password is
// written to the log exactly once, when it is created; only its hash is stored.
func adminPasswordHash(ctx context.Context, cfg config.Config, st *store.Store, log *slog.Logger) ([]byte, error) {
	if cfg.AdminPassword != "" {
		return auth.HashAdminPassword(cfg.AdminPassword)
	}
	password, hash, err := auth.NewAdminPassword()
	if err != nil {
		return nil, err
	}
	created := true
	stored := string(hash)
	if cfg.AdminReset {
		err = st.ReplaceSecret(ctx, adminSecretName, stored)
	} else {
		stored, created, err = st.StoreSecretOnce(ctx, adminSecretName, stored)
	}
	if err != nil {
		return nil, err
	}
	if created {
		log.Warn("ADMIN PASSWORD (shown only this once, copy it now; set ADMIN_PASSWORD_RESET=true for a new one)", "password", password)
	}
	return []byte(stored), nil
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if err := store.Migrate(cfg.DatabaseURL); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	if cfg.JWTSecret == "" {
		if cfg.JWTSecret, err = st.ServerSecret(ctx, "jwt", randomSecret); err != nil {
			return err
		}
		log.Info("JWT_SECRET is not set: signing sessions with the key stored in the database")
	}

	var mailer auth.Mailer = auth.LogMailer{Log: log}
	if cfg.SMTP.Host != "" {
		mailer = auth.SMTPMailer{Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, User: cfg.SMTP.User, Pass: cfg.SMTP.Pass, From: cfg.SMTP.From}
	} else if !cfg.IsDev() {
		log.Warn("no SMTP configured: login codes are only written to this log, so only the operator can sign anyone in")
	}
	adminHash, err := adminPasswordHash(ctx, cfg, st, log)
	if err != nil {
		return err
	}
	svc := auth.NewService(st, mailer, auth.Options{
		Secret: []byte(cfg.JWTSecret), AccessTTL: cfg.AccessTTL, RefreshTTL: cfg.RefreshTTL,
		CodeTTL: cfg.CodeTTL, DevFixedCode: cfg.DevFixedCode, AdminPasswordHash: adminHash,
	})

	var media storage.Store = storage.Local{Dir: cfg.MediaDir}
	if cfg.StorageDriver == "s3" {
		s3, err := storage.NewS3(ctx, cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3UseSSL)
		if err != nil {
			return err
		}
		media = s3
	}

	var pusher push.Sender = push.Log{Log: log}
	if cfg.FCMCredentials != "" {
		fcm, err := push.NewFCMFromFile(cfg.FCMCredentials)
		if err != nil {
			return err
		}
		pusher = fcm
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           httpapi.New(svc, st, realtime.NewHub(), pusher, media, cfg.MaxUploadBytes, log, cfg.CodeTTL, httpapi.WithTURN(httpapi.TURNConfig{Host: cfg.TURNHost, Port: cfg.TURNPort, Secret: cfg.TURNSecret})),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// Read and write deadlines are set per request (httpapi), because uploads, downloads and WebSockets need longer ones.
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr, "env", cfg.Env)
		errCh <- srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
	return nil
}
