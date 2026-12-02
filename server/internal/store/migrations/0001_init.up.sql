CREATE SEQUENCE users_id_seq START 1000001;

CREATE TABLE users (
    id           BIGINT PRIMARY KEY DEFAULT nextval('users_id_seq'),
    email        TEXT        NOT NULL UNIQUE,
    first_name   TEXT        NOT NULL DEFAULT '',
    last_name    TEXT        NOT NULL DEFAULT '',
    username     TEXT        NOT NULL DEFAULT '',
    bio          TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER SEQUENCE users_id_seq OWNED BY users.id;

CREATE UNIQUE INDEX users_username_lower_idx ON users (lower(username)) WHERE username <> '';

CREATE TABLE email_codes (
    id          BIGSERIAL PRIMARY KEY,
    email       TEXT        NOT NULL,
    code_hash   BYTEA       NOT NULL,
    attempts    INT         NOT NULL DEFAULT 0,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX email_codes_email_created_idx ON email_codes (email, created_at DESC);

CREATE TABLE sessions (
    id           UUID PRIMARY KEY,
    user_id      BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    refresh_hash BYTEA       NOT NULL UNIQUE,
    device       TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL,
    revoked_at   TIMESTAMPTZ
);
CREATE INDEX sessions_user_idx ON sessions (user_id);
