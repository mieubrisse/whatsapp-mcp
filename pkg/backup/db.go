// Package backup keeps a private, append-only copy of WhatsApp messages in its own SQLite file.
package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	// Registers the "sqlite" driver.
	_ "modernc.org/sqlite"
)

// busyTimeout is how long a query waits for another process's lock before failing with SQLITE_BUSY.
const busyTimeout = "30000" // milliseconds

// Backup is the backup database.
type Backup struct {
	db   *sql.DB
	path string
	// photoLoc is the zone photo file names use; nil means time.Local. Tests set it.
	photoLoc *time.Location
	// photosDir is where Run copies photos; "" means it copies none.
	photosDir string
}

// Open opens, creating if needed, the backup database at path: the directory is 0700, the file 0600,
// and the schema is applied if the file is new. Opening an existing backup is harmless.
func Open(path string) (*Backup, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create backup directory: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make backup directory private: %w", err)
	}
	// SQLite creates the file with the umask's mode (usually 0644); create it first so it never is.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create backup database: %w", err)
	}
	if err := errors.Join(f.Chmod(0o600), f.Close()); err != nil {
		return nil, fmt.Errorf("make backup database private: %w", err)
	}
	// A rollback journal, not WAL: a closed WAL file cannot be opened by a read-only reader (sqlite3 -readonly,
	// mode=ro) because it would have to create -wal and -shm. Setting the pragma also converts an old WAL backup.
	q := url.Values{"_pragma": {"busy_timeout(" + busyTimeout + ")", "journal_mode(DELETE)"}}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open backup database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := applySchema(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Backup{db: db, path: path}, nil
}

// applySchema creates the tables when user_version is 0 and migrates an older backup, in one transaction.
// A backup newer than this binary is refused, so an older binary never writes to it.
func applySchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin backup schema: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read backup schema version: %w", err)
	}
	switch {
	case version == schemaVersion:
		return nil
	case version > schemaVersion:
		return fmt.Errorf("backup database is schema version %d, newer than this build's version %d; update whatsapp-mcp", version, schemaVersion)
	case version == 0:
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("create backup schema: %w", err)
		}
	case version == 1:
		if _, err := tx.ExecContext(ctx, migrateV2); err != nil {
			return fmt.Errorf("migrate backup schema to version 2: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		return fmt.Errorf("set backup schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit backup schema: %w", err)
	}
	return nil
}

// Close closes the database.
func (b *Backup) Close() error { return b.db.Close() }

// DB returns the underlying handle, for tests and the command's verification logging only.
func (b *Backup) DB() *sql.DB { return b.db }
