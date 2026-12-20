// Package serve implements `whatsapp-mcp serve`, the MCP server an MCP client talks to over stdio.
package serve

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/urfave/cli/v2"
	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/draft"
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

// Execute opens the real store, transcriber and drafter and serves over stdio.
// stdout carries the protocol; logs go to stderr. The first Ctrl-C or SIGTERM stops it cleanly; a
// second one ends it at once, in case stopping hangs.
func Execute(c *cli.Context) error {
	ctx, stop := common.SignalContextExitOnSecond(c.Context)
	defer stop()
	st, err := store.Open(c.String("container-dir"))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	state := c.String("state-dir")
	tcfg := transcribe.DefaultConfig()
	tcfg.StateDir = state
	tcfg.Model = filepath.Join(state, "models", "ggml-large-v3-turbo.bin")
	tr, err := transcribe.New(tcfg)
	if err != nil {
		return fmt.Errorf("start transcriber: %w", err)
	}
	defer func() { _ = tr.Close() }()

	env := draft.DefaultEnv()
	env.LockPath = filepath.Join(state, "draft.lock")

	drafter := draft.New(st, env)
	q, err := draft.OpenQueue(state, &env, func() (*draft.Drafter, error) { return drafter, nil })
	if err != nil {
		return err
	}
	defer func() { _ = q.Close() }()
	defer startQueue(ctx, q)()

	s := &Server{Store: st, Voice: tr, Drafts: q}
	return Run(ctx, s, &mcp.StdioTransport{})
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
		Name:        "serve",
		Usage:       "serve WhatsApp tools to an MCP client over stdio",
		Description: "Runs the MCP server. Your MCP client starts this command and talks to it over stdin and stdout.",
		Before:      common.Before,
		Flags: append(common.Flags(),
			&cli.StringFlag{Name: "container-dir", Usage: "WhatsApp's group container directory", Value: store.DefaultContainerDir()},
			&cli.StringFlag{Name: "state-dir", Usage: "where transcripts, models, the draft queue and the draft lock live",
				Value: transcribe.DefaultConfig().StateDir},
		),
		Action: Execute,
	})
}
