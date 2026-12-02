CREATE TABLE media (
    id           BIGSERIAL PRIMARY KEY,
    owner_id     BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind         TEXT        NOT NULL CHECK (kind IN ('photo')),
    content_type TEXT        NOT NULL,
    size         BIGINT      NOT NULL,
    width        INT         NOT NULL,
    height       INT         NOT NULL,
    storage_key  TEXT        NOT NULL UNIQUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX media_owner_idx ON media (owner_id);

ALTER TABLE messages ADD COLUMN media_id BIGINT REFERENCES media (id) ON DELETE SET NULL;
CREATE INDEX messages_media_idx ON messages (media_id) WHERE media_id IS NOT NULL;
