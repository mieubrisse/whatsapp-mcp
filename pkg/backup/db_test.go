package backup

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestOpenCreatesPrivateFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "backup.sqlite")
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if m := mode(t, dir); m != 0o700 {
		t.Errorf("dir mode = %o", m)
	}
	if m := mode(t, path); m != 0o600 {
		t.Errorf("file mode = %o", m)
	}
}

func TestOpenTightensExistingFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup.sqlite")
	if err := os.WriteFile(path, nil, 0o644); err != nil { //nolint:gosec // deliberately loose, to prove Open tightens it
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if m := mode(t, dir); m != 0o700 {
		t.Errorf("dir mode = %o", m)
	}
	if m := mode(t, path); m != 0o600 {
		t.Errorf("file mode = %o", m)
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.sqlite")
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var v int
	if err := b.row(t, `PRAGMA user_version`).Scan(&v); err != nil || v != schemaVersion {
		t.Fatalf("user_version = %d, err %v", v, err)
	}
	for _, tbl := range []string{"chats", "messages", "message_text_history", "backup_runs"} {
		var n int
		if err := b.row(t, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s missing (n=%d, err=%v)", tbl, n, err)
		}
	}
}

func openTemp(t *testing.T) *Backup {
	t.Helper()
	b, err := Open(filepath.Join(t.TempDir(), "backup.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func insertMinimal(t *testing.T, b *Backup, text any) {
	t.Helper()
	if _, err := b.exec(`INSERT INTO chats (chat_id, jid, type, archived, first_seen_at, updated_at)
		VALUES (1,'j','individual',0,'T0','T0')`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.exec(`INSERT INTO messages (message_id, chat_id, from_me, message_type, kind, text, first_seen_at, updated_at)
		VALUES (10,1,0,0,'text',?,'T0','T0')`, text); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteIsRefused(t *testing.T) {
	b := openTemp(t)
	insertMinimal(t, b, "a")
	for _, tbl := range []string{"messages", "chats"} {
		_, err := b.exec(`DELETE FROM ` + tbl)
		if err == nil || !strings.Contains(err.Error(), "never deleted") {
			t.Errorf("delete from %s: err = %v", tbl, err)
		}
		var n int
		if err := b.row(t, `SELECT count(*) FROM `+tbl).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s rows = %d, err %v", tbl, n, err)
		}
	}
}

func TestTextChangeIsKeptInHistory(t *testing.T) {
	b := openTemp(t)
	insertMinimal(t, b, "a")
	if _, err := b.exec(`UPDATE messages SET text='b', updated_at='T' WHERE message_id=10`); err != nil {
		t.Fatal(err)
	}
	var id int
	var text, at string
	if err := b.row(t, `SELECT message_id, text, replaced_at FROM message_text_history`).Scan(&id, &text, &at); err != nil {
		t.Fatal(err)
	}
	if id != 10 || text != "a" || at != "T" {
		t.Errorf("history = %d %q %q", id, text, at)
	}

	if _, err := b.exec(`INSERT INTO messages (message_id, chat_id, from_me, message_type, kind, text, first_seen_at, updated_at)
		VALUES (11,1,0,0,'text',NULL,'T0','T0')`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.exec(`UPDATE messages SET text='x', updated_at='T2' WHERE message_id=11`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.row(t, `SELECT count(*) FROM message_text_history`).Scan(&n); err != nil || n != 1 {
		t.Errorf("history rows = %d, err %v", n, err)
	}
}

func (b *Backup) exec(q string, args ...any) (sql.Result, error) {
	return b.DB().ExecContext(context.Background(), q, args...)
}

func (b *Backup) row(_ *testing.T, q string, args ...any) *sql.Row {
	return b.DB().QueryRowContext(context.Background(), q, args...)
}

// readOnlyCount opens path the way docs/backup.md tells a reader to (mode=ro) and counts chats. The pure-Go
// driver quietly recreates -wal/-shm for a read-only reader, so it cannot see the failure on its own: the file
// must be in rollback-journal mode, and the sqlite3 CLI (which refuses a WAL file without them) must read it first.
func readOnlyCount(t *testing.T, path string) int {
	t.Helper()
	if cli, err := exec.LookPath("sqlite3"); err == nil {
		out, err := exec.CommandContext(context.Background(), cli, "-readonly", "file:"+path+"?mode=ro", "SELECT count(*) FROM chats").
			CombinedOutput()
		if err != nil {
			t.Errorf("sqlite3 -readonly: %v: %s", err, out)
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var jm string
	if err := db.QueryRowContext(context.Background(), `PRAGMA journal_mode`).Scan(&jm); err != nil {
		t.Fatal(err)
	}
	if jm != "delete" {
		t.Errorf("journal_mode = %q, want delete", jm)
	}
	var n int
	if err := db.QueryRowContext(context.Background(), `SELECT count(*) FROM chats`).Scan(&n); err != nil {
		t.Fatalf("read-only query after Close: %v", err)
	}
	return n
}

func TestClosedBackupOpensReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.sqlite")
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	insertMinimal(t, b, "a")
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if n := readOnlyCount(t, path); n != 1 {
		t.Errorf("chats = %d", n)
	}
}

func TestOpenConvertsWALBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.sqlite")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(context.Background(), `CREATE TABLE legacy (x)`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if n := readOnlyCount(t, path); n != 0 {
		t.Errorf("chats = %d", n)
	}
}

// schemaV1 is the version 1 schema as shipped, kept to test the migration from it.
const schemaV1 = `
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
  transcript TEXT, transcribed_at TEXT,
  first_seen_at TEXT NOT NULL, updated_at TEXT NOT NULL, gone_from_source_at TEXT);
CREATE INDEX messages_chat_sent ON messages(chat_id, sent_at);
CREATE INDEX messages_sent ON messages(sent_at);
CREATE TABLE message_text_history (
  message_id INTEGER NOT NULL, text TEXT NOT NULL, replaced_at TEXT NOT NULL);
CREATE TABLE backup_runs (
  run_id INTEGER PRIMARY KEY AUTOINCREMENT, started_at TEXT NOT NULL, finished_at TEXT,
  status TEXT NOT NULL CHECK (status IN ('running','ok','failed')), error TEXT, version TEXT,
  chats_in_source INTEGER, messages_in_source INTEGER, messages_added INTEGER,
  messages_updated INTEGER, messages_gone INTEGER, transcripts_added INTEGER);
CREATE TRIGGER messages_never_deleted BEFORE DELETE ON messages
  BEGIN SELECT RAISE(ABORT, 'backup rows are never deleted'); END;
CREATE TRIGGER chats_never_deleted BEFORE DELETE ON chats
  BEGIN SELECT RAISE(ABORT, 'backup rows are never deleted'); END;
CREATE TRIGGER messages_keep_old_text AFTER UPDATE OF text ON messages
  WHEN old.text IS NOT NULL AND old.text <> '' AND new.text IS NOT old.text
  BEGIN INSERT INTO message_text_history VALUES (old.message_id, old.text, new.updated_at); END;
`

func TestNewBackupHasPhotoColumns(t *testing.T) {
	b := openTemp(t)
	var v int
	if err := b.row(t, `PRAGMA user_version`).Scan(&v); err != nil || v != 2 {
		t.Fatalf("user_version = %d, err %v; want 2", v, err)
	}
	if _, err := b.exec(`INSERT INTO chats (chat_id, jid, type, archived, first_seen_at, updated_at)
		VALUES (1,'j','individual',0,'T0','T0')`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.exec(`INSERT INTO messages (message_id, chat_id, from_me, message_type, kind, first_seen_at, updated_at,
		photo_copy_path, photo_copied_at)
		VALUES (10,1,0,1,'image','T0','T0','chat/p.jpg','T1')`); err != nil {
		t.Fatalf("insert photo columns: %v", err)
	}
	if _, err := b.exec(`INSERT INTO backup_runs (started_at, status) VALUES ('T0','ok')`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.exec(`UPDATE backup_runs SET photos_copied = 1`); err != nil {
		t.Fatalf("update photos_copied: %v", err)
	}
}

func TestOpenMigratesVersion1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.sqlite")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		schemaV1,
		`INSERT INTO chats (chat_id, jid, type, archived, first_seen_at, updated_at) VALUES (1,'j','individual',0,'T0','T0')`,
		`INSERT INTO messages (message_id, chat_id, from_me, message_type, kind, text, first_seen_at, updated_at)
			VALUES (10,1,0,0,'text','hello','T0','T0')`,
		`PRAGMA user_version = 1`,
	} {
		if _, err := old.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var v int
	if err := b.row(t, `PRAGMA user_version`).Scan(&v); err != nil || v != 2 {
		t.Fatalf("user_version = %d, err %v; want 2", v, err)
	}
	var text string
	var copyPath sql.NullString
	if err := b.row(t, `SELECT text, photo_copy_path FROM messages WHERE message_id = 10`).Scan(&text, &copyPath); err != nil {
		t.Fatal(err)
	}
	if text != "hello" || copyPath.Valid {
		t.Errorf("text = %q, photo_copy_path = %v; want hello, NULL", text, copyPath)
	}
	if _, err := b.exec(`DELETE FROM messages`); err == nil || !strings.Contains(err.Error(), "never deleted") {
		t.Errorf("delete after migration: err = %v", err)
	}
}

func TestOpenRefusesNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.sqlite")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(context.Background(), `PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	_, err = Open(path)
	if err == nil || !strings.Contains(err.Error(), "3") || !strings.Contains(err.Error(), "2") {
		t.Errorf("err = %v; want one naming versions 3 and 2", err)
	}
}
