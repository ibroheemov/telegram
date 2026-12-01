CREATE TABLE chats (
    id         BIGSERIAL PRIMARY KEY,
    type       TEXT        NOT NULL CHECK (type IN ('private', 'group')),
    title      TEXT        NOT NULL DEFAULT '',
    created_by BIGINT      REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE chat_members (
    chat_id         BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    user_id         BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    joined_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    read_message_id BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (chat_id, user_id)
);
CREATE INDEX chat_members_user_idx ON chat_members (user_id);

CREATE TABLE private_chats (
    user_lo BIGINT NOT NULL,
    user_hi BIGINT NOT NULL,
    chat_id BIGINT NOT NULL UNIQUE REFERENCES chats (id) ON DELETE CASCADE,
    PRIMARY KEY (user_lo, user_hi),
    CHECK (user_lo < user_hi)
);

CREATE TABLE messages (
    id         BIGSERIAL PRIMARY KEY,
    chat_id    BIGINT      NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    sender_id  BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    random_id  BIGINT      NOT NULL,
    body       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    edited_at  TIMESTAMPTZ,
    UNIQUE (sender_id, random_id)
);
CREATE INDEX messages_chat_idx ON messages (chat_id, id DESC);

-- One counter per user: it numbers the user's mailbox entries and their update events.
CREATE TABLE user_state (
    user_id BIGINT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    pts     INT    NOT NULL DEFAULT 0
);

CREATE TABLE mailbox (
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    box_id     INT    NOT NULL,
    message_id BIGINT NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    chat_id    BIGINT NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, box_id),
    UNIQUE (user_id, message_id)
);
CREATE INDEX mailbox_chat_idx ON mailbox (user_id, chat_id, box_id DESC);

CREATE TABLE update_log (
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    pts        INT         NOT NULL,
    kind       TEXT        NOT NULL,
    payload    JSONB       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, pts)
);
