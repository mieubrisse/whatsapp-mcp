package backup

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"time"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

// Source is a snapshot of WhatsApp's data; *store.Store satisfies it.
type Source interface {
	AllChats(ctx context.Context) ([]store.Chat, error)
	EachMessage(ctx context.Context, fn func(store.Record) error) error
}

// Transcriber turns voice notes into text; *transcribe.Transcriber satisfies it.
type Transcriber interface {
	Annotate(ctx context.Context, msgs []store.Message) map[int64]transcribe.Result
}

// Report is what one run found and changed.
type Report struct {
	RunID                                        int64
	ChatsInSource, MessagesInSource              int
	MessagesAdded, MessagesUpdated, MessagesGone int
	TranscriptsAdded                             int
	PhotosCopied                                 int
}

// Upserts write a row only when something in it would change, so a repeat run writes nothing.
// Never-blank columns keep their stored value when the source's is NULL or empty.
const upsertChat = `INSERT INTO chats (chat_id, jid, name, type, archived, first_seen_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(chat_id) DO UPDATE SET
  jid = excluded.jid, name = COALESCE(NULLIF(excluded.name, ''), chats.name), type = excluded.type,
  archived = excluded.archived, updated_at = excluded.updated_at, gone_from_source_at = NULL
WHERE chats.jid IS NOT excluded.jid
  OR chats.name IS NOT COALESCE(NULLIF(excluded.name, ''), chats.name)
  OR chats.type IS NOT excluded.type
  OR chats.archived IS NOT excluded.archived
  OR chats.gone_from_source_at IS NOT NULL`

const upsertMessage = `INSERT INTO messages (message_id, chat_id, from_me, sender_jid, sender_name, sent_at, message_type, kind,
  text, stanza_id, media_type, media_path, media_title, media_size, first_seen_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(message_id) DO UPDATE SET
  chat_id = excluded.chat_id, from_me = excluded.from_me, sender_jid = excluded.sender_jid,
  sender_name = COALESCE(NULLIF(excluded.sender_name, ''), messages.sender_name),
  sent_at = COALESCE(excluded.sent_at, messages.sent_at), message_type = excluded.message_type, kind = excluded.kind,
  text = COALESCE(NULLIF(excluded.text, ''), messages.text),
  stanza_id = excluded.stanza_id,
  media_type = COALESCE(NULLIF(excluded.media_type, ''), messages.media_type),
  media_path = COALESCE(NULLIF(excluded.media_path, ''), messages.media_path),
  media_title = COALESCE(NULLIF(excluded.media_title, ''), messages.media_title),
  media_size = excluded.media_size,
  updated_at = excluded.updated_at, gone_from_source_at = NULL
WHERE messages.chat_id IS NOT excluded.chat_id
  OR messages.from_me IS NOT excluded.from_me
  OR messages.sender_jid IS NOT excluded.sender_jid
  OR messages.sender_name IS NOT COALESCE(NULLIF(excluded.sender_name, ''), messages.sender_name)
  OR messages.sent_at IS NOT COALESCE(excluded.sent_at, messages.sent_at)
  OR messages.message_type IS NOT excluded.message_type
  OR messages.kind IS NOT excluded.kind
  OR messages.text IS NOT COALESCE(NULLIF(excluded.text, ''), messages.text)
  OR messages.stanza_id IS NOT excluded.stanza_id
  OR messages.media_type IS NOT COALESCE(NULLIF(excluded.media_type, ''), messages.media_type)
  OR messages.media_path IS NOT COALESCE(NULLIF(excluded.media_path, ''), messages.media_path)
  OR messages.media_title IS NOT COALESCE(NULLIF(excluded.media_title, ''), messages.media_title)
  OR messages.media_size IS NOT excluded.media_size
  OR messages.gone_from_source_at IS NOT NULL`

const (
	markMessagesGone = `UPDATE messages SET gone_from_source_at = ?
WHERE gone_from_source_at IS NULL AND message_id NOT IN (SELECT id FROM temp.seen_messages)`
	markChatsGone = `UPDATE chats SET gone_from_source_at = ?
WHERE gone_from_source_at IS NULL AND chat_id NOT IN (SELECT id FROM temp.seen_chats)`
)

// Run syncs one snapshot of src into the backup, then fills missing transcripts with tr (nil skips that).
// The sync is one IMMEDIATE transaction: on any error nothing is written but a failed backup_runs row.
func (b *Backup) Run(ctx context.Context, src Source, tr Transcriber, version string) (Report, error) {
	var rep Report
	// A run killed before it finished (a second Ctrl-C, a crash) left its row as running. The caller
	// holds the backup lock (see Lock), so no other run is in progress: close those rows, so running
	// only ever means the run in progress.
	if _, err := b.db.ExecContext(ctx, `UPDATE backup_runs SET status = 'failed', finished_at = ?, error = 'interrupted'
		WHERE status = 'running'`, now()); err != nil {
		return rep, fmt.Errorf("close interrupted backup runs: %w", err)
	}
	res, err := b.db.ExecContext(ctx, `INSERT INTO backup_runs (started_at, status, version) VALUES (?, 'running', ?)`,
		now(), version)
	if err != nil {
		return rep, fmt.Errorf("record backup run: %w", err)
	}
	if rep.RunID, err = res.LastInsertId(); err != nil {
		return rep, fmt.Errorf("record backup run: %w", err)
	}
	if err := b.sync(ctx, src, &rep); err != nil {
		return rep, errors.Join(err, b.finishFailed(context.WithoutCancel(ctx), rep.RunID, err))
	}
	if b.photosDir != "" {
		rep.PhotosCopied = b.copyPhotos(ctx, b.photosDir)
	}
	if tr != nil {
		rep.TranscriptsAdded = b.transcribe(ctx, tr)
	}
	// The copy is committed: record it even if ctx was canceled (e.g. SIGTERM) during transcription.
	// error is cleared in case a run that did not hold the backup lock marked this one interrupted.
	_, err = b.db.ExecContext(context.WithoutCancel(ctx), `UPDATE backup_runs SET status = 'ok', error = NULL, finished_at = ?,
		chats_in_source = ?, messages_in_source = ?, messages_added = ?, messages_updated = ?, messages_gone = ?,
		transcripts_added = ?, photos_copied = ?
		WHERE run_id = ?`, now(), rep.ChatsInSource, rep.MessagesInSource, rep.MessagesAdded, rep.MessagesUpdated,
		rep.MessagesGone, rep.TranscriptsAdded, rep.PhotosCopied, rep.RunID)
	if err != nil {
		return rep, fmt.Errorf("finish backup run: %w", err)
	}
	return rep, nil
}

// RecordFailure logs a run that failed before Run could start (e.g. WhatsApp's database unreadable).
func (b *Backup) RecordFailure(version string, cause error) error {
	t := now()
	_, err := b.db.ExecContext(context.Background(), `INSERT INTO backup_runs (started_at, finished_at, status, error, version)
		VALUES (?, ?, 'failed', ?, ?)`, t, t, cause.Error(), version)
	if err != nil {
		return fmt.Errorf("record failed backup run: %w", err)
	}
	return nil
}

func (b *Backup) finishFailed(ctx context.Context, runID int64, cause error) error {
	_, err := b.db.ExecContext(ctx, `UPDATE backup_runs SET status = 'failed', finished_at = ?, error = ? WHERE run_id = ?`,
		now(), cause.Error(), runID)
	if err != nil {
		return fmt.Errorf("record backup run failure: %w", err)
	}
	return nil
}

// sync holds the pool's only connection for the whole transaction; nothing may use b.db until it returns.
func (b *Backup) sync(ctx context.Context, src Source, rep *Report) error {
	conn, err := b.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("backup connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// database/sql cannot begin an IMMEDIATE transaction, so it is driven by hand on this one connection.
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return fmt.Errorf("begin backup: %w", err)
	}
	if err := syncTx(ctx, conn, src, rep); err != nil {
		if rbErr := rollback(ctx, conn); rbErr != nil {
			return errors.Join(err, rbErr)
		}
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		_ = rollback(ctx, conn)
		return fmt.Errorf("commit backup: %w", err)
	}
	return nil
}

// rollback ends conn's transaction. If that fails the connection may still be inside it, so it is
// discarded rather than returned to the pool, where the next statement would run in that transaction.
func rollback(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`); err != nil {
		discard(conn)
		return fmt.Errorf("roll back backup: %w", err)
	}
	return nil
}

// discard makes the pool close conn when it is released instead of reusing it.
func discard(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
}

func syncTx(ctx context.Context, conn *sql.Conn, src Source, rep *Report) error {
	t := now()
	if _, err := conn.ExecContext(ctx, `DROP TABLE IF EXISTS temp.seen_messages; DROP TABLE IF EXISTS temp.seen_chats;
		CREATE TEMP TABLE seen_messages (id INTEGER PRIMARY KEY); CREATE TEMP TABLE seen_chats (id INTEGER PRIMARY KEY);`); err != nil {
		return fmt.Errorf("create seen tables: %w", err)
	}
	before, err := countMessages(ctx, conn)
	if err != nil {
		return err
	}
	chats, err := src.AllChats(ctx)
	if err != nil {
		return fmt.Errorf("read chats: %w", err)
	}
	rep.ChatsInSource = len(chats)
	if err := syncChats(ctx, conn, chats, t); err != nil {
		return err
	}
	affected, err := syncMessages(ctx, conn, src, t, rep)
	if err != nil {
		return err
	}
	after, err := countMessages(ctx, conn)
	if err != nil {
		return err
	}
	rep.MessagesAdded = after - before
	rep.MessagesUpdated = int(affected) - rep.MessagesAdded
	if rep.MessagesGone, err = execCount(ctx, conn, markMessagesGone, t); err != nil {
		return fmt.Errorf("mark messages gone: %w", err)
	}
	if _, err := execCount(ctx, conn, markChatsGone, t); err != nil {
		return fmt.Errorf("mark chats gone: %w", err)
	}
	return nil
}

func syncChats(ctx context.Context, conn *sql.Conn, chats []store.Chat, t string) error {
	upsert, err := conn.PrepareContext(ctx, upsertChat)
	if err != nil {
		return fmt.Errorf("prepare chat upsert: %w", err)
	}
	defer func() { _ = upsert.Close() }()
	seen, err := conn.PrepareContext(ctx, `INSERT OR IGNORE INTO temp.seen_chats (id) VALUES (?)`)
	if err != nil {
		return fmt.Errorf("prepare seen chats: %w", err)
	}
	defer func() { _ = seen.Close() }()
	for i := range chats {
		c := &chats[i]
		if _, err := upsert.ExecContext(ctx, c.ID, c.JID, nullIfEmpty(c.Name), string(c.Type), c.Archived, t, t); err != nil {
			return fmt.Errorf("back up chat %d: %w", c.ID, err)
		}
		if _, err := seen.ExecContext(ctx, c.ID); err != nil {
			return fmt.Errorf("mark chat %d seen: %w", c.ID, err)
		}
	}
	return nil
}

// syncMessages upserts every record and returns the summed rows affected (inserts plus real updates).
func syncMessages(ctx context.Context, conn *sql.Conn, src Source, t string, rep *Report) (int64, error) {
	upsert, err := conn.PrepareContext(ctx, upsertMessage)
	if err != nil {
		return 0, fmt.Errorf("prepare message upsert: %w", err)
	}
	defer func() { _ = upsert.Close() }()
	seen, err := conn.PrepareContext(ctx, `INSERT OR IGNORE INTO temp.seen_messages (id) VALUES (?)`)
	if err != nil {
		return 0, fmt.Errorf("prepare seen messages: %w", err)
	}
	defer func() { _ = seen.Close() }()
	var affected int64
	err = src.EachMessage(ctx, func(r store.Record) error {
		rep.MessagesInSource++
		res, err := upsert.ExecContext(ctx, r.ID, r.ChatID, r.FromMe, nullIfEmpty(r.SenderJID), nullIfEmpty(r.Sender),
			timeText(r.Time), r.MessageType, r.Kind, nullIfEmpty(r.Text), nullIfEmpty(r.StanzaID),
			nullIfEmpty(MediaType(r.MessageType, r.MediaPath)), nullIfEmpty(r.MediaPath), nullIfEmpty(r.MediaTitle),
			nullIfZero(r.MediaSize), t, t)
		if err != nil {
			return fmt.Errorf("back up message %d: %w", r.ID, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		affected += n
		if _, err := seen.ExecContext(ctx, r.ID); err != nil {
			return fmt.Errorf("mark message %d seen: %w", r.ID, err)
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("read messages: %w", err)
	}
	return affected, nil
}

func countMessages(ctx context.Context, conn *sql.Conn) (int, error) {
	var n int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM messages`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count backed-up messages: %w", err)
	}
	return n, nil
}

func execCount(ctx context.Context, conn *sql.Conn, q string, args ...any) (int, error) {
	res, err := conn.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// transcribe fills transcripts for voice notes that have none, never overwriting one. It never
// fails the run: problems are logged and the notes are left for the next run.
func (b *Backup) transcribe(ctx context.Context, tr Transcriber) int {
	msgs, err := b.untranscribed(ctx)
	if err != nil {
		zap.L().Warn("backup: list voice notes to transcribe", zap.Error(err))
		return 0
	}
	if len(msgs) == 0 {
		return 0
	}
	results := tr.Annotate(ctx, msgs)
	added, warned := 0, false
	for _, m := range msgs {
		r := results[m.ID]
		switch {
		case r.Status == transcribe.StatusDone && r.Text != "":
			res, err := b.db.ExecContext(ctx, `UPDATE messages SET transcript = ?, transcribed_at = ?
				WHERE message_id = ? AND transcript IS NULL`, r.Text, now(), m.ID)
			if err != nil {
				zap.L().Warn("backup: store transcript", zap.Int64("message_id", m.ID), zap.Error(err))
				continue
			}
			if n, err := res.RowsAffected(); err == nil {
				added += int(n)
			}
		case r.Status == transcribe.StatusUnavailable && !warned:
			warned = true
			zap.L().Warn("backup: transcription unavailable", zap.String("reason", r.Reason))
		}
	}
	return added
}

func (b *Backup) untranscribed(ctx context.Context) ([]store.Message, error) {
	rows, err := b.db.QueryContext(ctx, `SELECT message_id, media_path FROM messages
		WHERE kind = 'voice' AND transcript IS NULL AND media_path IS NOT NULL ORDER BY message_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var msgs []store.Message
	for rows.Next() {
		m := store.Message{Kind: store.KindVoice}
		if err := rows.Scan(&m.ID, &m.MediaPath); err != nil {
			return nil, err
		}
		_, statErr := os.Stat(m.MediaPath)
		m.MediaOnDisk = statErr == nil
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// now is the current time as stored in the backup: UTC, RFC 3339, whole seconds.
func now() string { return time.Now().UTC().Format(time.RFC3339) }

// timeText stores an unknown (zero) time as NULL.
func timeText(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullIfZero(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}
