package backup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/sys/unix"
)

func TestPhotoFolder(t *testing.T) {
	cases := []struct{ name, jid, want string }{
		{"Family", "j", "Family"},
		{"a/b:c", "j", "a-b-c"},
		{".hidden", "j", "hidden"},
		{"  ", "447700900001@s.whatsapp.net", "447700900001"},
		{"..", "1@lid", "1"},
		{"", "", "unknown chat"},
	}
	for _, c := range cases {
		got := photoFolder(c.name, c.jid)
		if got != c.want {
			t.Errorf("photoFolder(%q, %q) = %q, want %q", c.name, c.jid, got, c.want)
		}
		if strings.Contains(got, "/") || got == "." || got == ".." {
			t.Errorf("photoFolder(%q, %q) = %q is unsafe", c.name, c.jid, got)
		}
	}
}

func TestPhotoName(t *testing.T) {
	ts := sql.NullString{String: "2026-12-18T14:03:22Z", Valid: true}
	if got := photoName(42, ts, "/m/x.jpg", time.UTC); got != "2026-12-18 14.03.22 42.jpg" {
		t.Errorf("got %q", got)
	}
	if got := photoName(42, sql.NullString{}, "/m/x.jpg", time.UTC); got != "unknown-date 42.jpg" {
		t.Errorf("got %q", got)
	}
	if got := photoName(42, ts, "/m/x", time.UTC); got != "2026-12-18 14.03.22 42" {
		t.Errorf("got %q", got)
	}
	if got := photoName(42, sql.NullString{String: "garbage", Valid: true}, "/m/x.png", time.UTC); got != "unknown-date 42.png" {
		t.Errorf("got %q", got)
	}
}

func writeSrc(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	// 0644, as WhatsApp writes it, so the copy's 0600 chmod is actually exercised.
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil { //nolint:gosec // see above
		t.Fatal(err)
	}
	return p
}

func addMedia(t *testing.T, b *Backup, id, chat int64, typ, path, sentAt string) {
	t.Helper()
	if _, err := b.exec(`INSERT INTO messages (message_id, chat_id, from_me, sent_at, message_type, kind,
		media_type, media_path, first_seen_at, updated_at)
		VALUES (?,?,0,?,1,'media',?,?,'T0','T0')`, id, chat, sentAt, typ, path); err != nil {
		t.Fatal(err)
	}
}

func addChat(t *testing.T, b *Backup, id int64, name, jid string) {
	t.Helper()
	if _, err := b.exec(`INSERT INTO chats (chat_id, jid, name, type, archived, first_seen_at, updated_at)
		VALUES (?,?,?,'individual',0,'T0','T0')`, id, jid, name); err != nil {
		t.Fatal(err)
	}
}

func copyPath(t *testing.T, b *Backup, id int64) sql.NullString {
	t.Helper()
	var p sql.NullString
	if err := b.row(t, `SELECT photo_copy_path FROM messages WHERE message_id = ?`, id).Scan(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func checkCopies(t *testing.T, want map[string]string) {
	t.Helper()
	for p, content := range want {
		got, err := os.ReadFile(p)
		if err != nil || string(got) != content {
			t.Errorf("%s: %q, %v", p, got, err)
		}
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", p, st.Mode().Perm())
		}
	}
}

func TestCopyPhotosCopiesOncePerChat(t *testing.T) {
	b := openTemp(t)
	b.photoLoc = time.UTC
	addChat(t, b, 1, "Chat A", "a@lid")
	addChat(t, b, 2, "Chat B", "b@lid")
	s1 := writeSrc(t, "1.jpg", "one")
	s2 := writeSrc(t, "2.jpg", "two")
	s3 := writeSrc(t, "3.png", "three")
	addMedia(t, b, 11, 1, "image", s1, "2026-12-18T14:03:22Z")
	addMedia(t, b, 12, 1, "image", s2, "2026-12-18T15:00:00Z")
	addMedia(t, b, 13, 2, "image", s3, "2026-12-19T09:00:00Z")
	addMedia(t, b, 14, 1, "text", writeSrc(t, "t.txt", "x"), "2026-12-18T16:00:00Z")
	addMedia(t, b, 15, 1, "video", writeSrc(t, "v.mp4", "x"), "2026-12-18T16:00:00Z")

	dir := filepath.Join(t.TempDir(), "pics")
	if err := os.Mkdir(dir, 0o755); err != nil { // setup creates it; the run makes it 0700
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 3 {
		t.Fatalf("copied %d, want 3", n)
	}
	want := map[string]string{
		filepath.Join(dir, "Chat A", "2026-12-18 14.03.22 11.jpg"): "one",
		filepath.Join(dir, "Chat A", "2026-12-18 15.00.00 12.jpg"): "two",
		filepath.Join(dir, "Chat B", "2026-12-19 09.00.00 13.png"): "three",
	}
	checkCopies(t, want)
	st, err := os.Stat(filepath.Join(dir, "Chat A", "2026-12-18 14.03.22 11.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(time.Date(2026, 12, 18, 14, 3, 22, 0, time.UTC)) {
		t.Errorf("mtime %v", st.ModTime())
	}
	for _, d := range []string{dir, filepath.Join(dir, "Chat A")} {
		st, err := os.Stat(d)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o700 {
			t.Errorf("%s mode %v", d, st.Mode().Perm())
		}
	}
	for _, id := range []int64{11, 12, 13} {
		if !copyPath(t, b, id).Valid {
			t.Errorf("row %d has no photo_copy_path", id)
		}
		var at sql.NullString
		_ = b.row(t, `SELECT photo_copied_at FROM messages WHERE message_id = ?`, id).Scan(&at)
		if !at.Valid {
			t.Errorf("row %d has no photo_copied_at", id)
		}
	}
	if copyPath(t, b, 15).Valid || copyPath(t, b, 14).Valid {
		t.Error("non-image row recorded")
	}
	checkNoRecopy(t, b, dir)
}

func checkNoRecopy(t *testing.T, b *Backup, dir string) {
	t.Helper()
	if n := b.copyPhotos(context.Background(), dir); n != 0 {
		t.Errorf("second call copied %d", n)
	}
	gone := filepath.Join(dir, "Chat A", "2026-12-18 14.03.22 11.jpg")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 0 {
		t.Errorf("third call copied %d", n)
	}
	if _, err := os.Stat(gone); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("deleted file recreated: %v", err)
	}
}

func TestCopyPhotosRecordsExistingDestination(t *testing.T) {
	b := openTemp(t)
	b.photoLoc = time.UTC
	addChat(t, b, 1, "Chat A", "a@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "new"), "2026-12-18T14:03:22Z")
	dir := t.TempDir()
	dst := filepath.Join(dir, "Chat A", "2026-12-18 14.03.22 11.jpg")
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 0 {
		t.Errorf("copied %d", n)
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, []byte("old")) {
		t.Errorf("overwritten: %q", got)
	}
	if !copyPath(t, b, 11).Valid {
		t.Error("photo_copy_path not set")
	}
}

func TestCopyPhotosSkipsMissingSource(t *testing.T) {
	b := openTemp(t)
	addChat(t, b, 1, "Chat A", "a@lid")
	addMedia(t, b, 11, 1, "image", filepath.Join(t.TempDir(), "absent.jpg"), "2026-12-18T14:03:22Z")
	if n := b.copyPhotos(context.Background(), t.TempDir()); n != 0 {
		t.Errorf("copied %d", n)
	}
	if copyPath(t, b, 11).Valid {
		t.Error("photo_copy_path set")
	}
}

func TestCopyFileFallsBack(t *testing.T) {
	src := writeSrc(t, "s.jpg", "bytes")
	dstDir := t.TempDir()
	dst := filepath.Join(dstDir, "d.jpg")
	err := copyFileWith(src, dst, func(string, string) error { return unix.ENOTSUP })
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "bytes" {
		t.Errorf("got %q", got)
	}
	ents, _ := os.ReadDir(dstDir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left: %s", e.Name())
		}
	}
	err = copyFileWith(src, filepath.Join(dstDir, "e.jpg"), func(string, string) error { return unix.EEXIST })
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("err = %v", err)
	}
	// The fallback must not replace an existing file either.
	err = copyFileWith(src, dst, func(string, string) error { return unix.ENOTSUP })
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("fallback over existing: %v", err)
	}
}

func TestCopyPhotosSkipsSymlinkSource(t *testing.T) {
	b := openTemp(t)
	addChat(t, b, 1, "Chat A", "a@lid")
	target := writeSrc(t, "t.jpg", "target")
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "l.jpg")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	addMedia(t, b, 11, 1, "image", link, "2026-12-18T14:03:22Z")
	if n := b.copyPhotos(context.Background(), t.TempDir()); n != 0 {
		t.Errorf("copied %d", n)
	}
	if copyPath(t, b, 11).Valid {
		t.Error("photo_copy_path set")
	}
	st, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o644 || !st.ModTime().Equal(old) {
		t.Errorf("target changed: %v %v", st.Mode().Perm(), st.ModTime())
	}
}

func logText(e *observer.LoggedEntry) string {
	all := e.Message
	for _, f := range e.Context {
		all += " " + f.Key + " " + f.String
		if f.Interface != nil {
			all += " " + fmt.Sprint(f.Interface)
		}
	}
	return all
}

func TestCopyPhotosWarnsOnceWhenRootUnusable(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	b := openTemp(t)
	addChat(t, b, 1, "Secret Chat", "a@lid")
	addChat(t, b, 2, "Other Chat", "b@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	addMedia(t, b, 12, 2, "image", writeSrc(t, "2.jpg", "two"), "2026-12-18T14:03:23Z")
	// A path under a regular file cannot be opened.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(blocker, "Pictures")
	if n := b.copyPhotos(context.Background(), dir); n != 0 {
		t.Errorf("copied %d", n)
	}
	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("want exactly one warning, got %d: %v", len(entries), entries)
	}
	if got := logText(&entries[0]); strings.Contains(got, "Secret") || strings.Contains(got, "Other") || strings.Contains(got, blocker) {
		t.Errorf("log leaks a path or name: %q", got)
	}
	for _, id := range []int64{11, 12} {
		if copyPath(t, b, id).Valid {
			t.Errorf("row %d recorded as copied", id)
		}
	}

	// The folder becomes available: the next call copies the rows.
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 2 {
		t.Errorf("after the root became available copied %d, want 2", n)
	}
}

func TestCopyPhotosLogsNoChatName(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	restore := zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(restore)
	b := openTemp(t)
	addChat(t, b, 1, "Secret Chat", "a@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	dir := t.TempDir()
	// A regular file where the chat folder belongs makes creating the folder fail with a path error.
	if err := os.WriteFile(filepath.Join(dir, "Secret Chat"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 0 {
		t.Errorf("copied %d", n)
	}
	entries := logs.All()
	if len(entries) == 0 {
		t.Fatal("no warning logged, so the check proves nothing")
	}
	for _, e := range entries {
		all := logText(&e)
		if strings.Contains(all, "Secret") || strings.Contains(all, dir) {
			t.Errorf("log leaks a path or name: %q", all)
		}
	}
}

func TestPhotoFolderFitsTheNameLimit(t *testing.T) {
	for _, name := range []string{
		strings.Repeat("a", 300),
		strings.Repeat("é", 200),      // 2 bytes each
		strings.Repeat("中", 100),      // 3 bytes each
		strings.Repeat("😀", 70),       // 4 bytes each
		"a" + strings.Repeat("😀", 70), // a cut that would fall inside a 4-byte rune
	} {
		got := photoFolder(name, "j")
		if len(got) > maxFolderBytes || !utf8.ValidString(got) {
			t.Errorf("photoFolder of a %d-byte name = %d bytes, valid UTF-8 %v", len(name), len(got), utf8.ValidString(got))
		}
		if !strings.HasPrefix(name, got) {
			t.Errorf("photoFolder of a %d-byte name is not a prefix of it", len(name))
		}
	}
	if got := photoFolder(strings.Repeat("a", 255), "j"); len(got) != 255 {
		t.Errorf("a 255-byte name was cut to %d bytes", len(got))
	}
}

func TestCopyPhotosDoesNotCreateAMissingRoot(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	b := openTemp(t)
	addChat(t, b, 1, "Secret Chat", "a@lid")
	addChat(t, b, 2, "Other Chat", "b@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	addMedia(t, b, 12, 2, "image", writeSrc(t, "2.jpg", "two"), "2026-12-18T14:03:23Z")
	// The folder of a drive that is not connected: its mount point exists but the folder does not.
	dir := filepath.Join(t.TempDir(), "Drive", "WhatsApp")
	if n := b.copyPhotos(context.Background(), dir); n != 0 {
		t.Errorf("copied %d", n)
	}
	if _, err := os.Stat(filepath.Dir(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the run created part of the photos folder's path: %v", err)
	}
	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("want exactly one warning, got %d: %v", len(entries), entries)
	}
	got := logText(&entries[0])
	if entries[0].Message != "backup: photos folder missing; no photos copied this run" {
		t.Errorf("message %q", entries[0].Message)
	}
	if !strings.Contains(got, "--backup-photos") || !strings.Contains(got, "drive") {
		t.Errorf("the warning does not say how to fix it: %q", got)
	}
	if strings.Contains(got, "Secret") || strings.Contains(got, "Other") || strings.Contains(got, dir) {
		t.Errorf("log leaks a path or name: %q", got)
	}
	for _, id := range []int64{11, 12} {
		if copyPath(t, b, id).Valid {
			t.Errorf("row %d recorded as copied", id)
		}
	}

	// The drive is connected again: the rows are copied, and the chat folders inside it are created.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 2 {
		t.Errorf("after the folder came back copied %d, want 2", n)
	}
}

func TestCopyPhotosRemovesStaleTempFiles(t *testing.T) {
	b := openTemp(t)
	addChat(t, b, 1, "Chat A", "a@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	dir := t.TempDir()
	chat := filepath.Join(dir, "Chat A")
	elsewhere := t.TempDir()
	for _, d := range []string{chat, elsewhere} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "Linked")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	file := func(p string, mtime time.Time) string {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := file(filepath.Join(chat, ".photo-123.tmp"), old)
	keep := []string{
		file(filepath.Join(chat, ".photo-456.tmp"), time.Now()),     // a copy in progress
		file(filepath.Join(chat, "2020-01-01 00.00.00 9.jpg"), old), // a photo
		file(filepath.Join(chat, "photo-1.tmp"), old),               // not the backup's temp name
		file(filepath.Join(dir, ".photo-789.tmp"), old),             // not in a chat folder
		file(filepath.Join(elsewhere, ".photo-321.tmp"), old),       // behind a symlinked folder
	}
	b.copyPhotos(context.Background(), dir)
	if _, err := os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale temp file kept: %v", err)
	}
	for _, p := range keep {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s removed: %v", filepath.Base(p), err)
		}
	}
}

func TestCopyPhotosRefusesARootThatIsAFile(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	b := openTemp(t)
	addChat(t, b, 1, "Chat A", "a@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	root := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), root); n != 0 {
		t.Errorf("copied %d", n)
	}
	if entries := logs.All(); len(entries) != 1 || entries[0].Message != "backup: photos folder unavailable; no photos copied this run" {
		t.Errorf("warnings %v", entries)
	}
}

// recopyStatement is the statement docs/backup.md gives for copying every photo again. Keep the two the same.
const recopyStatement = `UPDATE messages SET photo_copy_path = NULL, photo_copied_at = NULL WHERE photo_copy_path IS NOT NULL;`

func TestTheRecopyStatementCopiesOnlyWhatIsMissing(t *testing.T) {
	b := openTemp(t)
	b.photoLoc = time.UTC
	addChat(t, b, 1, "Chat A", "a@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	addMedia(t, b, 12, 1, "image", writeSrc(t, "2.jpg", "two"), "2026-12-18T15:00:00Z")
	dir := t.TempDir()
	if n := b.copyPhotos(context.Background(), dir); n != 2 {
		t.Fatalf("copied %d", n)
	}
	gone := filepath.Join(dir, "Chat A", "2026-12-18 14.03.22 11.jpg")
	kept := filepath.Join(dir, "Chat A", "2026-12-18 15.00.00 12.jpg")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept, []byte("edited by the user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.exec(recopyStatement); err != nil {
		t.Fatal(err)
	}
	if n := b.copyPhotos(context.Background(), dir); n != 1 {
		t.Errorf("after the statement copied %d, want 1", n)
	}
	if got, _ := os.ReadFile(gone); string(got) != "one" {
		t.Errorf("deleted photo not copied again: %q", got)
	}
	if got, _ := os.ReadFile(kept); string(got) != "edited by the user" {
		t.Errorf("a photo still in the folder was overwritten: %q", got)
	}
	for _, id := range []int64{11, 12} {
		if !copyPath(t, b, id).Valid {
			t.Errorf("row %d not recorded again", id)
		}
	}
}

func TestCopyPhotosRecreatesARootWhoseParentExists(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	t.Cleanup(zap.ReplaceGlobals(zap.New(core)))
	b := openTemp(t)
	addChat(t, b, 1, "Chat A", "a@lid")
	addMedia(t, b, 11, 1, "image", writeSrc(t, "1.jpg", "one"), "2026-12-18T14:03:22Z")
	// A folder in the home directory that was deleted, or that a 1.2.0 setup never created.
	dir := filepath.Join(t.TempDir(), "WhatsApp")
	if n := b.copyPhotos(context.Background(), dir); n != 1 {
		t.Errorf("copied %d, want 1", n)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if entries := logs.All(); len(entries) != 0 {
		t.Errorf("warnings %v", entries)
	}
}

func TestBackupGuideGivesTheRecopyStatement(t *testing.T) {
	// The repository path docs/backup.md in this call makes .github/scripts/docs-only.sh treat the page as code.
	data, err := os.ReadFile("../../docs/backup.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), strings.TrimSuffix(recopyStatement, ";")) {
		t.Errorf("docs/backup.md does not give the statement %q", recopyStatement)
	}
}
