ALTER TABLE chats ADD COLUMN version INT NOT NULL DEFAULT 1;
ALTER TABLE chat_members ADD COLUMN left_at TIMESTAMPTZ;

-- Service messages ("X created the group", "X added Y") are stored as messages so they sync like any other.
ALTER TABLE messages ADD COLUMN kind TEXT NOT NULL DEFAULT 'text' CHECK (kind IN ('text', 'service'));
ALTER TABLE messages ADD COLUMN service JSONB;
ALTER TABLE messages DROP CONSTRAINT messages_sender_id_random_id_key;
CREATE UNIQUE INDEX messages_sender_random_idx ON messages (sender_id, random_id) WHERE kind = 'text';
