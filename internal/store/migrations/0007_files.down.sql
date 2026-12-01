ALTER TABLE media DROP COLUMN thumb_id;
ALTER TABLE media DROP COLUMN duration;
ALTER TABLE media DROP COLUMN file_name;
ALTER TABLE media DROP CONSTRAINT media_kind_check;
ALTER TABLE media ADD CONSTRAINT media_kind_check CHECK (kind IN ('photo'));
