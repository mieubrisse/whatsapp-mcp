package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

// photoFolder names the folder for a chat: its name with path separators made safe, or the number part of
// its JID when the name is empty, or "unknown chat".
func photoFolder(name, jid string) string {
	if f := cleanFolder(name); f != "" {
		return f
	}
	if f := cleanFolder(strings.SplitN(jid, "@", 2)[0]); f != "" {
		return f
	}
	return "unknown chat"
}

func cleanFolder(s string) string {
	s = strings.NewReplacer("/", "-", ":", "-").Replace(s)
	return strings.TrimLeft(strings.TrimSpace(s), ".")
}

// photoName is the file name for a photo: sent time in loc, then the message ID, then the source's extension.
// A sentAt that is NULL or not RFC 3339 gives "unknown-date".
func photoName(id int64, sentAt sql.NullString, src string, loc *time.Location) string {
	stamp := "unknown-date"
	if t, ok := parseSentAt(sentAt); ok {
		stamp = t.In(loc).Format("2006-01-02 15.04.05")
	}
	return fmt.Sprintf("%s %d%s", stamp, id, filepath.Ext(src))
}

func parseSentAt(s sql.NullString) (time.Time, bool) {
	if !s.Valid {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s.String)
	return t, err == nil
}

func cloneFile(src, dst string) error { return unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW) }

// copyFile copies src to dst without ever replacing dst: it returns an error wrapping fs.ErrExist when dst
// exists. It clones the file on APFS and falls back to a byte copy elsewhere. The result is mode 0600.
func copyFile(src, dst string) error { return copyFileWith(src, dst, cloneFile) }

func copyFileWith(src, dst string, clone func(string, string) error) error {
	err := clone(src, dst)
	switch {
	case err == nil:
	case errors.Is(err, unix.EEXIST):
		return fmt.Errorf("copy photo: %w", fs.ErrExist)
	default:
		if err := copyViaTemp(src, dst); err != nil {
			return err
		}
	}
	return os.Chmod(dst, 0o600)
}

// copyViaTemp writes src to a temp file beside dst, then links it to dst (which fails rather than replace).
func copyViaTemp(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open photo: %w", err)
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".photo-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp photo: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("copy photo: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("copy photo: %w", err)
	}
	if err := os.Link(tmp.Name(), dst); err != nil {
		return fmt.Errorf("place photo: %w", err)
	}
	return nil
}

type photoRow struct {
	id        int64
	src       string
	sentAt    sql.NullString
	name, jid sql.NullString
}

// copyPhotos copies each image not yet copied into dir, one folder per chat, and returns how many it newly
// copied. It never fails: a problem is logged and the row is left for the next run. A row whose destination
// already exists is recorded as copied without touching the file.
func (b *Backup) copyPhotos(ctx context.Context, dir string) int {
	rows, err := b.photosToCopy(ctx)
	if err != nil {
		zap.L().Warn("backup: list photos to copy", zap.Error(err))
		return 0
	}
	if len(rows) == 0 {
		return 0
	}
	if !prepareRoot(dir) {
		return 0
	}
	loc := b.photoLoc
	if loc == nil {
		loc = time.Local
	}
	copied := 0
	for _, r := range rows {
		if ctx.Err() != nil {
			break
		}
		if fi, err := os.Lstat(r.src); err != nil || !fi.Mode().IsRegular() {
			continue // missing, or a symlink or other non-file that chmod and chtimes would follow
		}
		folder := filepath.Join(dir, photoFolder(r.name.String, r.jid.String))
		if err := ensureFolder(folder); err != nil {
			zap.L().Warn("backup: create photo folder", zap.Int64("message_id", r.id), zap.NamedError("cause", pathFree(err)))
			continue
		}
		dst := filepath.Join(folder, photoName(r.id, r.sentAt, r.src, loc))
		fresh := true
		if err := copyFile(r.src, dst); err != nil {
			if !errors.Is(err, fs.ErrExist) {
				zap.L().Warn("backup: copy photo", zap.Int64("message_id", r.id), zap.NamedError("cause", pathFree(err)))
				continue
			}
			fresh = false
		}
		if fresh {
			setPhotoTime(&r, dst)
		}
		abs := absPath(dst)
		if _, err := b.db.ExecContext(ctx, `UPDATE messages SET photo_copy_path = ?, photo_copied_at = ?
			WHERE message_id = ? AND photo_copy_path IS NULL`, abs, now(), r.id); err != nil {
			zap.L().Warn("backup: record photo copy", zap.Int64("message_id", r.id), zap.Error(err))
			continue
		}
		if fresh {
			copied++
		}
	}
	return copied
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func setPhotoTime(r *photoRow, dst string) {
	t, ok := parseSentAt(r.sentAt)
	if !ok {
		return
	}
	if err := os.Chtimes(dst, t, t); err != nil {
		zap.L().Warn("backup: set photo time", zap.Int64("message_id", r.id), zap.NamedError("cause", pathFree(err)))
	}
}

func ensureFolder(folder string) error {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	return os.Chmod(folder, 0o700)
}

// prepareRoot creates the photos folder and makes it private, once per run. It returns false, after one
// warning, when the folder cannot be created (an unmounted drive, say), so the run does not warn per photo and
// the rows stay for a later run. A folder that exists but cannot be made 0700, as on some network shares,
// only warns.
func prepareRoot(dir string) bool {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		zap.L().Warn("backup: photos folder unavailable; no photos copied this run", zap.NamedError("cause", pathFree(err)))
		return false
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		zap.L().Warn("backup: could not make the photos folder private", zap.NamedError("cause", pathFree(err)))
	}
	return true
}

func (b *Backup) photosToCopy(ctx context.Context) ([]photoRow, error) {
	q, err := b.db.QueryContext(ctx, `SELECT m.message_id, m.media_path, m.sent_at, c.name, c.jid
		FROM messages m JOIN chats c ON c.chat_id = m.chat_id
		WHERE m.media_type = 'image' AND m.media_path IS NOT NULL AND m.photo_copy_path IS NULL
		ORDER BY m.message_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = q.Close() }()
	var out []photoRow
	for q.Next() {
		var r photoRow
		if err := q.Scan(&r.id, &r.src, &r.sentAt, &r.name, &r.jid); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, q.Err()
}

// pathFree returns err without the file paths that *fs.PathError and *os.LinkError embed, because a path
// under the photos folder carries a chat name and logs must not.
func pathFree(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return errors.New("failed")
}
