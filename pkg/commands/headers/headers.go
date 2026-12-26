// Package headers implements `whatsapp-mcp headers`, which prints the HTTP Authorization header
// that Claude Code's headersHelper sends to `whatsapp-mcp serve --http`. It never opens WhatsApp's
// data, needs no macOS permission, and never creates a token.
package headers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/commands/serve"
	"github.com/swade1987/whatsapp-mcp/pkg/common"
	"github.com/swade1987/whatsapp-mcp/pkg/transcribe"
)

// Print writes {"Authorization":"Bearer <token>"} and a newline to w, using the token in stateDir.
// It writes nothing if the token cannot be read.
func Print(w io.Writer, stateDir string) error {
	tok, err := serve.ReadToken(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no HTTP token in %s: run `whatsapp-mcp setup` to create one: %w", stateDir, err)
	}
	if err != nil {
		return err
	}
	b, err := json.Marshal(map[string]string{"Authorization": "Bearer " + tok})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", b)
	return err
}

func init() {
	common.RegisterCommand(&cli.Command{
		Name:        "headers",
		Usage:       "print the HTTP Authorization header for Claude Code's headersHelper",
		Description: "Reads the token that `whatsapp-mcp setup` created; it never creates one and never opens WhatsApp's data.",
		Before:      common.Before,
		Flags: append(common.Flags(),
			&cli.StringFlag{Name: "state-dir", Usage: "where the HTTP token lives", Value: transcribe.DefaultConfig().StateDir},
		),
		Action: func(c *cli.Context) error { return Print(c.App.Writer, c.String("state-dir")) },
	})
}
