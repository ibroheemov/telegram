ALTER TABLE media DROP CONSTRAINT media_kind_check;
ALTER TABLE media ADD CONSTRAINT media_kind_check CHECK (kind IN ('photo', 'video', 'document'));
ALTER TABLE media ADD COLUMN file_name TEXT NOT NULL DEFAULT '';
ALTER TABLE media ADD COLUMN duration INT NOT NULL DEFAULT 0;
ALTER TABLE media ADD COLUMN thumb_id BIGINT REFERENCES media (id) ON DELETE SET NULL;
