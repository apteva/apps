-- Attachments: what the file is, and the WhatsApp sub-message (URL, keys,
-- hashes, preview) needed to download it later. Bytes are cached on disk.
ALTER TABLE messages ADD COLUMN media_type TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN media_mime TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN media_name TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN media_size INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN media_proto BLOB NOT NULL DEFAULT x'';
