-- Secrets the server creates for itself on first start (the JWT signing key when JWT_SECRET is not set).
CREATE TABLE server_secrets (
    name       TEXT PRIMARY KEY,
    value      TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
