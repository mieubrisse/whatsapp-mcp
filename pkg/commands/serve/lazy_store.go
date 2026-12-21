package serve

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/swade1987/whatsapp-mcp/pkg/draft"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// lazyStore opens WhatsApp's data for a Server on first use and keeps trying until it can. macOS
// checks Full Disk Access each time a file is opened, so a long-running server can read the data as
// soon as the grant is given, without a restart.
type lazyStore struct {
	mu      sync.Mutex
	dir     string
	srv     *Server
	env     draft.Env
	drafter *draft.Drafter
	grant   string // the file that holds the Full Disk Access grant, named in the error
	open    func(string) (*store.Store, error)
}

func newLazyStore(dir, grant string, srv *Server, env draft.Env) *lazyStore { //nolint:gocritic // copied once at startup
	return &lazyStore{dir: dir, srv: srv, env: env, grant: grant, open: store.Open}
}

// Ensure opens the store into srv, and a drafter over it, unless that is already done.
func (l *lazyStore) Ensure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.srv.Store != nil {
		return nil
	}
	st, err := l.open(l.dir)
	if err != nil {
		return explainOpen(err, l.grant)
	}
	l.srv.Store = st
	l.drafter = draft.New(st, l.env)
	return nil
}

// Drafter opens the store if need be and returns the drafter over it, for the draft queue.
func (l *lazyStore) Drafter() (*draft.Drafter, error) {
	if err := l.Ensure(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.drafter, nil
}

// Close closes the store if it was opened. If an open is still in progress, which happens while macOS
// waits for the user to answer a permission prompt, it returns at once rather than waiting: the
// process is stopping, and waiting would hold up launchd until it killed the process.
func (l *lazyStore) Close() {
	if !l.mu.TryLock() {
		return
	}
	defer l.mu.Unlock()
	if l.srv.Store != nil {
		_ = l.srv.Store.Close()
	}
}

// Middleware makes every tool call open the store first, and answers the call with the reason as a
// tool error if it cannot. Taking the lock here also orders the store's assignment before the tool
// handler reads it.
func (l *lazyStore) Middleware() mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				if err := l.Ensure(); err != nil {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
				}
			}
			return next(ctx, method, req)
		}
	}
}

// explainOpen says which file needs Full Disk Access when that is why the open failed. grant is the
// launcher launchd runs, not this process's own binary: the launcher starts the server as a child
// process, and macOS holds the launcher responsible for what the child reads.
func explainOpen(err error, grant string) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return fmt.Errorf("cannot read WhatsApp's data: macOS Full Disk Access is missing. Grant it to %s in System Settings > "+
		"Privacy & Security > Full Disk Access; the next tool call picks it up, with no restart: %w", grant, err)
}
