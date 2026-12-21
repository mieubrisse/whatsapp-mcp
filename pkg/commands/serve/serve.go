// Package serve implements `whatsapp-mcp serve`, the MCP server an MCP client talks to over stdio,
// or over HTTP on a loopback address with --http.
package serve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/urfave/cli/v2"
	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/draft"
	"github.com/swade1987/whatsapp-mcp/pkg/localhttp"
	"github.com/swade1987/whatsapp-mcp/pkg/macos"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

// Run serves s on transport until the client disconnects or ctx ends. ctx ending is a clean stop,
// not an error: it is how Ctrl-C and SIGTERM (from an MCP client or launchd) shut serve down.
func Run(ctx context.Context, s *Server, transport mcp.Transport) error {
	srv := s.New()
	srv.AddReceivingMiddleware(cancelWith(ctx))
	err := srv.Run(ctx, transport)
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// cancelWith cancels each request's context when stop ends. The SDK does not: when the server stops,
// it waits for requests in progress, so a long transcription would otherwise hold up Ctrl-C or SIGTERM
// until it finished.
func cancelWith(stop context.Context) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			defer context.AfterFunc(stop, cancel)()
			return next(ctx, method, req)
		}
	}
}

// Execute serves over stdio, or over HTTP when --http is given. Over stdio, stdout carries the
// protocol; logs go to stderr either way. The first Ctrl-C or SIGTERM stops it cleanly; a second one
// ends it at once, in case stopping hangs.
func Execute(c *cli.Context) error {
	ctx, stop := common.SignalContextExitOnSecond(c.Context)
	defer stop()
	if c.String("http") != "" {
		return executeHTTP(ctx, c)
	}
	st, err := store.Open(c.String("container-dir"))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	tr, err := newTranscriber(c.String("state-dir"))
	if err != nil {
		return err
	}
	defer func() { _ = tr.Close() }()

	env := draftEnv(c.String("state-dir"), permissionHint(macos.CurrentDraftingPermission(ctx), ""))
	drafter := draft.New(st, env)
	q, err := draft.OpenQueue(c.String("state-dir"), &env, func() (*draft.Drafter, error) { return drafter, nil })
	if err != nil {
		return err
	}
	defer func() { _ = q.Close() }()
	defer startQueue(ctx, q)()

	s := &Server{Store: st, Voice: tr, Drafts: q}
	return Run(ctx, s, &mcp.StdioTransport{})
}

// executeHTTP serves over HTTP. Unlike stdio, it does not open WhatsApp's data until the first tool
// call, and starts even when that data cannot be read yet: run as a LaunchAgent, it must stay up so
// its Full Disk Access can be granted. Opening the data at startup would also be wrong, because
// without a grant macOS can hold the open while it asks the user, and nothing would be served until
// they answered. Each tool call tries to open the data again until it can (see lazyStore).
func executeHTTP(ctx context.Context, c *cli.Context) error {
	addr, state := c.String("http"), c.String("state-dir")
	if err := CheckLoopback("--http", addr); err != nil {
		return cli.Exit("whatsapp-mcp serve: "+err.Error(), 1)
	}
	token, err := LoadOrCreateToken(state)
	if err != nil {
		return cli.Exit("whatsapp-mcp serve: "+err.Error(), 1)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	defer func() { _ = ln.Close() }()
	tr, err := newTranscriber(state)
	if err != nil {
		return err
	}
	defer func() { _ = tr.Close() }()

	s := &Server{Voice: tr}
	env := draftEnv(state, permissionHint(macos.CurrentDraftingPermission(ctx), LauncherPath(state)))
	lazy := newLazyStore(c.String("container-dir"), LauncherPath(state), s, env)
	defer lazy.Close()
	q, err := draft.OpenQueue(state, &env, lazy.Drafter)
	if err != nil {
		return err
	}
	defer func() { _ = q.Close() }()
	defer startQueue(ctx, q)()
	s.Drafts = q
	return ServeHTTP(ctx, s, ln, token, lazy.Middleware())
}

// LauncherName is [localhttp.LauncherName].
const LauncherName = localhttp.LauncherName

// LauncherPath is [localhttp.LauncherPath].
func LauncherPath(stateDir string) string { return localhttp.LauncherPath(stateDir) }

func newTranscriber(state string) (*transcribe.Transcriber, error) {
	tcfg := transcribe.DefaultConfig()
	tcfg.StateDir = state
	tcfg.Model = filepath.Join(state, "models", "ggml-large-v3-turbo.bin")
	tr, err := transcribe.New(tcfg)
	if err != nil {
		return nil, fmt.Errorf("start transcriber: %w", err)
	}
	return tr, nil
}

// draftEnv is the drafting environment for state, refusing a draft macOS does not permit with hint.
func draftEnv(state, hint string) draft.Env {
	env := draft.DefaultEnv()
	env.LockPath = filepath.Join(state, "draft.lock")
	env.PermissionHint = hint
	return env
}

// permissionHint is what a draft is refused with when macOS does not let the server use the drafting
// permission, which this macOS calls permission. launcher is the server launcher that holds the
// permission over HTTP, or "" over stdio, where the app running the client holds it.
func permissionHint(permission, launcher string) string {
	if launcher == "" {
		return fmt.Sprintf("this server may not use %[1]s: grant %[1]s to the app that runs your MCP client "+
			"(System Settings > Privacy & Security > %[1]s), restart it, then try again", permission)
	}
	return fmt.Sprintf("this server may not use %[1]s: grant %[1]s to the server launcher %[2]s "+
		"(System Settings > Privacy & Security > %[1]s), then try again. If it still fails, restart the server with "+
		"`launchctl kickstart -k gui/%[3]d/%[4]s`", permission, launcher, os.Getuid(), localhttp.ServerLabel)
}

// queueStopWait bounds how long serve waits, once stopping, for the draft queue's worker to finish
// what it is doing. Drafting stops at its next check of ctx, which is well within this.
const queueStopWait = 10 * time.Second

// startQueue runs q's worker until ctx ends or serve returns, and returns the function that stops it
// and waits for it, so the queue and the store are closed only after it.
func startQueue(ctx context.Context, q *draft.Queue) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		q.Run(ctx)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(queueStopWait):
			zap.L().Warn("draft queue worker did not stop in time")
		}
	}
}

func init() {
	common.RegisterCommand(&cli.Command{
		Name:  "serve",
		Usage: "serve WhatsApp tools to an MCP client over stdio, or over HTTP with --http",
		Description: "Runs the MCP server. By default your MCP client starts this command and talks to it over stdin and stdout. " +
			"With --http it listens on a loopback address instead, for clients that connect over HTTP with the bearer token " +
			"in <state-dir>/" + TokenFile + " (created on first run, mode 0600).",
		Before: common.Before,
		Flags: append(common.Flags(),
			&cli.StringFlag{Name: "container-dir", Usage: "WhatsApp's group container directory", Value: store.DefaultContainerDir()},
			&cli.StringFlag{Name: "state-dir", Usage: "where transcripts, models, the draft queue and the draft lock live",
				Value: transcribe.DefaultConfig().StateDir},
			&cli.StringFlag{Name: "http", Usage: "serve over streamable HTTP on this loopback host:port (for example " +
				DefaultHTTPAddr + ") instead of stdio; every request must carry the bearer token"},
		),
		Action: Execute,
	})
}
