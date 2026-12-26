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

	backupcmd "github.com/swade1987/whatsapp-mcp/pkg/commands/backup"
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
	if c.Duration("backup-every") > 0 {
		return cli.Exit("whatsapp-mcp serve: --backup-every only works with --http", 1)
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

	env := sendEnv(c.String("state-dir"), permissionHint(macos.CurrentDraftingPermission(ctx), nil))
	sender := draft.New(st, env)
	q, err := draft.OpenQueue(c.String("state-dir"), &env, func() (*draft.Sender, error) { return sender, nil })
	if err != nil {
		return err
	}
	defer func() { _ = q.Close() }()
	defer startQueue(ctx, q)()

	s := &Server{Store: st, Voice: tr, Outbox: q}
	return Run(ctx, s, &mcp.StdioTransport{})
}

// executeHTTP serves over HTTP. Unlike stdio, it does not open WhatsApp's data until the first tool
// call, and starts even when that data cannot be read yet: run as a LaunchAgent, it must stay up so
// its Full Disk Access can be granted. Opening the data at startup would also be wrong, because
// without a grant macOS can hold the open while it asks the user, and nothing would be served until
// they answered. Each tool call tries to open the data again until it can (see lazyStore).
func executeHTTP(ctx context.Context, c *cli.Context) error {
	addr, proxyAddr, state := c.String("http"), c.String("proxy-http"), c.String("state-dir")
	if err := CheckLoopback("--http", addr); err != nil {
		return cli.Exit("whatsapp-mcp serve: "+err.Error(), 1)
	}
	proxyHosts, err := CheckProxy("--http", addr, "--proxy-http", proxyAddr, c.StringSlice("allow-host"))
	if err != nil {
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
	var proxyLn net.Listener
	if proxyAddr != "" {
		if proxyLn, err = (&net.ListenConfig{}).Listen(ctx, "tcp", proxyAddr); err != nil {
			return fmt.Errorf("listen on %s: %w", proxyAddr, err)
		}
		defer func() { _ = proxyLn.Close() }()
	}
	tr, err := newTranscriber(state)
	if err != nil {
		return err
	}
	defer func() { _ = tr.Close() }()

	s := &Server{Voice: tr}
	holder := holderFor(state, os.Getppid())
	env := sendEnv(state, permissionHint(macos.CurrentDraftingPermission(ctx), holder))
	lazy := newLazyStore(c.String("container-dir"), holder.path, s, env)
	defer lazy.Close()
	q, err := draft.OpenQueue(state, &env, lazy.Sender)
	if err != nil {
		return err
	}
	defer func() { _ = q.Close() }()
	defer startQueue(ctx, q)()
	s.Outbox = q
	if every := c.Duration("backup-every"); every > 0 {
		go backupLoop(ctx, every, &backupcmd.Config{
			ContainerDir:      c.String("container-dir"),
			StateDir:          state,
			MaxTranscriptions: c.Int("backup-max-transcriptions"),
			Version:           common.AppVersion.Summary,
			GrantHolder:       holder.path,
		})
	}
	if proxyLn == nil {
		return ServeHTTP(ctx, s, ln, token, lazy.Middleware())
	}
	acc := &ProxyAccess{Hosts: proxyHosts, ClientsDir: ClientsDir(state)}
	return ServeWithProxy(ctx, s, ln, proxyLn, token, acc, lazy.Middleware())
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

// sendEnv is the sending environment for state. A message macOS does not permit waits with hint as its reason.
func sendEnv(state, hint string) draft.Env {
	env := draft.DefaultEnv()
	env.LockPath = filepath.Join(state, "draft.lock")
	env.PermissionHint = hint
	return env
}

// queueStopWait bounds how long serve waits, once stopping, for the send queue's worker to finish
// what it is doing. Sending stops at its next check of ctx, but then takes its text back out of the
// message box and, with WhatsApp in front, opens the user's chat again: about 13 s at the very longest.
// launchd kills a job 20 s after asking it to stop.
const queueStopWait = 15 * time.Second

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
			zap.L().Warn("send queue worker did not stop in time")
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
			&cli.StringFlag{Name: "state-dir", Usage: "where transcripts, models, the send queue and its locks live",
				Value: transcribe.DefaultConfig().StateDir},
			&cli.StringFlag{Name: "http", Usage: "serve over streamable HTTP on this loopback host:port (for example " +
				DefaultHTTPAddr + ") instead of stdio; every request must carry the bearer token"},
			&cli.StringFlag{Name: "proxy-http", Usage: "with --http, also listen on this second loopback host:port for a " +
				"reverse proxy on this Mac, such as `tailscale serve`, to forward other machines' requests to; it admits only " +
				"client tokens (`whatsapp-mcp http client add`), never the server's own. Needs --allow-host"},
			&cli.StringSliceFlag{Name: "allow-host", Usage: "with --proxy-http, a Host (name:port) the proxy forwards its " +
				"clients' requests with, the only Hosts that listener admits. Repeatable"},
			&cli.DurationFlag{Name: "backup-every", Usage: "with --http, also run the backup in this process this often " +
				"(for example 1h); 0 means never"},
			&cli.IntFlag{Name: "backup-max-transcriptions", Usage: "with --backup-every, most voice notes each backup " +
				"transcribes; 0, the default, transcribes none in the background"},
		),
		Action: Execute,
	})
}
