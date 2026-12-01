CREATE TABLE calls (
    id              BIGSERIAL PRIMARY KEY,
    caller_id       BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    callee_id       BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    state           TEXT        NOT NULL CHECK (state IN ('requested', 'accepted', 'confirmed', 'discarded')),
    video           BOOLEAN     NOT NULL DEFAULT false,
    g_a_hash        BYTEA       NOT NULL,
    g_b             BYTEA,
    g_a             BYTEA,
    key_fingerprint BIGINT,
    protocol        JSONB       NOT NULL,
    received_at     TIMESTAMPTZ,
    reason          TEXT        NOT NULL DEFAULT '',
    duration        INT         NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    accepted_at     TIMESTAMPTZ,
    confirmed_at    TIMESTAMPTZ,
    ended_at        TIMESTAMPTZ
);
CREATE INDEX calls_caller_active_idx ON calls (caller_id) WHERE state <> 'discarded';
CREATE INDEX calls_callee_active_idx ON calls (callee_id) WHERE state <> 'discarded';
