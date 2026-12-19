package backup

// schemaVersion is stored in PRAGMA user_version; the full schema is applied when it is 0 and migrations
// bring an older backup up to it.
const schemaVersion = 2

const schema = `
CREATE TABLE chats (
  chat_id INTEGER PRIMARY KEY,
  jid TEXT NOT NULL, name TEXT, type TEXT NOT NULL, archived INTEGER NOT NULL,
  first_seen_at TEXT NOT NULL, updated_at TEXT NOT NULL, gone_from_source_at TEXT);
CREATE TABLE messages (
  message_id INTEGER PRIMARY KEY,
  chat_id INTEGER NOT NULL, from_me INTEGER NOT NULL,
  sender_jid TEXT, sender_name TEXT, sent_at TEXT,
  message_type INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT, stanza_id TEXT,
  media_type TEXT, media_path TEXT, media_title TEXT, media_size INTEGER,
  transcript TEXT, transcribed_at TEXT, photo_copy_path TEXT, photo_copied_at TEXT,
  first_seen_at TEXT NOT NULL, updated_at TEXT NOT NULL, gone_from_source_at TEXT);
CREATE INDEX messages_chat_sent ON messages(chat_id, sent_at);
CREATE INDEX messages_sent ON messages(sent_at);
CREATE TABLE message_text_history (
  message_id INTEGER NOT NULL, text TEXT NOT NULL, replaced_at TEXT NOT NULL);
CREATE TABLE backup_runs (
  run_id INTEGER PRIMARY KEY AUTOINCREMENT, started_at TEXT NOT NULL, finished_at TEXT,
  status TEXT NOT NULL CHECK (status IN ('running','ok','failed')), error TEXT, version TEXT,
  chats_in_source INTEGER, messages_in_source INTEGER, messages_added INTEGER,
  messages_updated INTEGER, messages_gone INTEGER, transcripts_added INTEGER, photos_copied INTEGER);
CREATE TRIGGER messages_never_deleted BEFORE DELETE ON messages
  BEGIN SELECT RAISE(ABORT, 'backup rows are never deleted'); END;
CREATE TRIGGER chats_never_deleted BEFORE DELETE ON chats
  BEGIN SELECT RAISE(ABORT, 'backup rows are never deleted'); END;
CREATE TRIGGER messages_keep_old_text AFTER UPDATE OF text ON messages
  WHEN old.text IS NOT NULL AND old.text <> '' AND new.text IS NOT old.text
  BEGIN INSERT INTO message_text_history VALUES (old.message_id, old.text, new.updated_at); END;
`

// migrateV2 takes a version 1 backup to version 2: it adds the columns that record copied photos.
const migrateV2 = `
ALTER TABLE messages ADD COLUMN photo_copy_path TEXT;
ALTER TABLE messages ADD COLUMN photo_copied_at TEXT;
ALTER TABLE backup_runs ADD COLUMN photos_copied INTEGER;
`
