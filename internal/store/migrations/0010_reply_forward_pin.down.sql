DROP INDEX messages_pinned_idx;
ALTER TABLE messages DROP COLUMN pinned;
ALTER TABLE messages DROP COLUMN fwd_date;
ALTER TABLE messages DROP COLUMN fwd_from_id;
ALTER TABLE messages DROP COLUMN reply_to_id;
