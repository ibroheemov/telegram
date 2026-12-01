DROP INDEX IF EXISTS messages_sender_random_idx;
DELETE FROM messages WHERE kind = 'service';
ALTER TABLE messages ADD CONSTRAINT messages_sender_id_random_id_key UNIQUE (sender_id, random_id);
ALTER TABLE messages DROP COLUMN IF EXISTS service;
ALTER TABLE messages DROP COLUMN IF EXISTS kind;
ALTER TABLE chat_members DROP COLUMN IF EXISTS left_at;
ALTER TABLE chats DROP COLUMN IF EXISTS version;
