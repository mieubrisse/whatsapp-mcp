package draft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// acquire takes an exclusive flock on path, creating it and its directory if
// needed, and returns the function that releases it. flock locks belong to the
// open file, so two drafts in one process exclude each other just as two
// server processes do. It gives up after wait, with an error wrapping ErrBusy,
// or when ctx ends. what names the lock's holder in that error.
func acquire(ctx context.Context, path string, wait, poll time.Duration, what string) (func(), error) {
	if path == "" {
		return nil, fmt.Errorf("no %s lock path is configured", what)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create the draft lock's directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the draft lock: %w", err)
	}
	if poll <= 0 {
		poll = 10 * time.Millisecond
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("take the draft lock: %w", err)
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, mark(ErrBusy, fmt.Errorf("another %s has been in progress for over %s; try again shortly", what, wait))
		}
		if err := sleep(ctx, poll); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
}
