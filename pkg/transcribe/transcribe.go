// Package transcribe turns WhatsApp voice notes into text with local ffmpeg and whisper.cpp,
// caching each transcript so a note is transcribed once.
package transcribe

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

const (
	defaultMaxPerCall = 5
	modelFile         = "ggml-large-v3-turbo.bin"
	maxReasonRunes    = 300
)

// Status is the outcome of transcribing one voice note.
type Status string

const (
	// StatusDone means Text holds the transcript.
	StatusDone Status = "done"
	// StatusPending means the per-call cap was reached; read again to transcribe it.
	StatusPending Status = "pending"
	// StatusNotDownloaded means the audio is not on disk.
	StatusNotDownloaded Status = "not_downloaded"
	// StatusUnavailable means transcription failed or a tool is missing; Reason says why.
	StatusUnavailable Status = "unavailable"
)

// Result is the transcription outcome for one message.
type Result struct {
	Status Status
	Text   string
	Reason string
}

// Config locates the state directory, the model and the external tools.
type Config struct {
	StateDir, Model, FFmpeg, Whisper string
	MaxPerCall                       int
}

// waitDelay is how long run waits for a canceled tool's output to close.
const waitDelay = time.Second

// ModelPath returns where the Whisper model lives inside stateDir.
func ModelPath(stateDir string) string {
	return filepath.Join(stateDir, "models", modelFile)
}

// DefaultConfig returns the standard locations; FFmpeg and Whisper are empty if not on PATH.
func DefaultConfig() Config {
	state := localhttp.DefaultStateDir()
	ffmpeg, _ := exec.LookPath("ffmpeg")
	whisper, _ := exec.LookPath("whisper-cli")
	return Config{
		StateDir:   state,
		Model:      ModelPath(state),
		FFmpeg:     ffmpeg,
		Whisper:    whisper,
		MaxPerCall: defaultMaxPerCall,
	}
}

// Transcriber transcribes voice notes and caches the results.
type Transcriber struct {
	cfg   Config
	cache *sql.DB
}

// New creates the state directory (mode 0700) and opens the transcript cache (mode 0600).
func New(cfg Config) (*Transcriber, error) {
	if cfg.MaxPerCall <= 0 {
		cfg.MaxPerCall = defaultMaxPerCall
	}
	// MkdirAll leaves an existing directory's mode alone, so tighten it too:
	// the cache holds transcripts of the user's messages.
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("create state dir: %w", err)
	}
	if err := os.Chmod(cfg.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("make state dir private: %w", err)
	}
	db, err := openCache(filepath.Join(cfg.StateDir, "transcripts.sqlite"))
	if err != nil {
		return nil, err
	}
	return &Transcriber{cfg: cfg, cache: db}, nil
}

// Close closes the cache.
func (t *Transcriber) Close() error { return t.cache.Close() }

// Annotate returns a result for every voice message in msgs, keyed by message ID. At most
// MaxPerCall uncached notes are transcribed per call; the rest are pending. A failure on one
// note never affects the others.
func (t *Transcriber) Annotate(ctx context.Context, msgs []store.Message) map[int64]Result {
	out := map[int64]Result{}
	fresh := 0
	for _, m := range msgs {
		if m.Kind != store.KindVoice {
			continue
		}
		info, err := os.Stat(m.MediaPath)
		if !m.MediaOnDisk || m.MediaPath == "" || err != nil {
			out[m.ID] = Result{Status: StatusNotDownloaded}
			continue
		}
		text, ok, err := cacheGet(ctx, t.cache, m.ID, m.MediaPath, info.Size())
		if err != nil {
			zap.L().Warn("transcript cache read failed; treating as a miss", zap.Int64("message_id", m.ID), zap.Error(err))
		} else if ok {
			out[m.ID] = Result{Status: StatusDone, Text: text}
			continue
		}
		if reason := t.missingTool(); reason != "" {
			out[m.ID] = Result{Status: StatusUnavailable, Reason: reason}
			continue
		}
		if fresh >= t.cfg.MaxPerCall {
			out[m.ID] = Result{Status: StatusPending}
			continue
		}
		fresh++
		text, err = t.transcribe(ctx, m.MediaPath)
		if err != nil {
			out[m.ID] = Result{Status: StatusUnavailable, Reason: err.Error()}
			continue
		}
		// A cache write failure costs a repeat transcription later, not this result.
		if err := cachePut(ctx, t.cache, m.ID, m.MediaPath, info.Size(), text); err != nil {
			zap.L().Warn("transcript cache write failed; note will be re-transcribed", zap.Int64("message_id", m.ID), zap.Error(err))
		}
		out[m.ID] = Result{Status: StatusDone, Text: text}
	}
	return out
}

func (t *Transcriber) missingTool() string {
	for _, c := range []struct{ name, path string }{
		{"ffmpeg", t.cfg.FFmpeg}, {"whisper-cli", t.cfg.Whisper}, {"whisper model", t.cfg.Model},
	} {
		if c.path == "" {
			return c.name + " not found"
		}
		if _, err := os.Stat(c.path); err != nil {
			return fmt.Sprintf("%s not found at %s", c.name, c.path)
		}
	}
	return ""
}

func (t *Transcriber) transcribe(ctx context.Context, audio string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "wamcp-")
	if err != nil {
		return "", fmt.Errorf("temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	wav := filepath.Join(dir, "audio.wav")

	if _, err := run(ctx, t.cfg.FFmpeg, "-nostdin", "-i", audio, "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", wav); err != nil {
		return "", fmt.Errorf("ffmpeg: %w", err)
	}
	// -mc 0: no previous window's text as the prompt, or one repeated phrase can loop to the end.
	stdout, err := run(ctx, t.cfg.Whisper, "-m", t.cfg.Model, "-f", wav, "-l", "auto", "-nt", "-np", "-mc", "0")
	if err != nil {
		return "", fmt.Errorf("whisper-cli: %w", err)
	}
	text := strings.TrimSpace(stdout)
	if text == "" {
		return "", errors.New("whisper-cli produced no text")
	}
	return text, nil
}

// run executes a command, capturing both streams so nothing reaches this process's stdout. The command
// runs in its own process group, and canceling ctx kills that whole group, so nothing it started keeps
// running. run then waits at most waitDelay for the output to close, in case a descendant escaped the
// group and still holds it.
func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: %s", err, tail(stderr.String()))
	}
	return stdout.String(), nil
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxReasonRunes {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-maxReasonRunes:])
}
