ALTER TABLE media DROP CONSTRAINT media_kind_check;
ALTER TABLE media ADD CONSTRAINT media_kind_check CHECK (kind IN ('photo', 'video', 'document', 'audio'));
-- Kind-specific details the client shows: voice and round flags, the voice waveform, a song's title and artist.
ALTER TABLE media ADD COLUMN attrs JSONB NOT NULL DEFAULT '{}';

-- The link preview a text message was sent with.
ALTER TABLE messages ADD COLUMN webpage JSONB;

-- Previews by URL, shared by everyone; data is '{}' when the page has none.
CREATE TABLE link_previews (
    url        TEXT PRIMARY KEY,
    data       JSONB       NOT NULL,
    photo_id   BIGINT      REFERENCES media (id) ON DELETE SET NULL, -- readable by everyone
    fetched_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
