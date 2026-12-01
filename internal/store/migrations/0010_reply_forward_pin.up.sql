-- Replies point at the global message; each viewer sees it under their own mailbox id.
ALTER TABLE messages ADD COLUMN reply_to_id BIGINT REFERENCES messages (id) ON DELETE SET NULL;
-- Forwarded messages keep who wrote the original and when.
ALTER TABLE messages ADD COLUMN fwd_from_id BIGINT REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE messages ADD COLUMN fwd_date TIMESTAMPTZ;
-- Pins are shared by everyone in the chat.
ALTER TABLE messages ADD COLUMN pinned BOOLEAN NOT NULL DEFAULT false;
CREATE INDEX messages_pinned_idx ON messages (chat_id) WHERE pinned;
