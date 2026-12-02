DROP TABLE link_previews;
ALTER TABLE messages DROP COLUMN webpage;
ALTER TABLE media DROP COLUMN attrs;
DELETE FROM media WHERE kind = 'audio';
ALTER TABLE media DROP CONSTRAINT media_kind_check;
ALTER TABLE media ADD CONSTRAINT media_kind_check CHECK (kind IN ('photo', 'video', 'document'));
