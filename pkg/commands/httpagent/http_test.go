package httpagent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"github.com/swade1987/whatsapp-mcp/pkg/commands/serve"
	"github.com/swade1987/whatsapp-mcp/pkg/macos"
	pkgsetup "github.com/swade1987/whatsapp-mcp/pkg/setup"
)

// TestPrintedRegistrationIsValid runs the printed `claude mcp add-json` line through a shell, with
// echo in place of claude, and checks the JSON argument it would receive.
func TestPrintedRegistrationIsValid(t *testing.T) {
	var out bytes.Buffer
	bin := "/Users/someone/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp"
	printInstalled(&out, &pkgsetup.ServeAgentResult{Bin: bin, Plist: "/p", BinCopied: true}, "127.0.0.1:47613", "/s", macos.Accessibility)
	var line string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, "claude mcp add-json") {
			line = strings.TrimSpace(l)
		}
	}
	require.NotEmpty(t, line, out.String())
	arg := strings.TrimPrefix(line, "claude mcp add-json --scope user whatsapp ")
	// Running the printed line through a shell is the point of the test.
	got, err := exec.CommandContext(context.Background(), "/bin/sh", "-c", "printf '%s\\n' "+arg).Output() //nolint:gosec // see above
	require.NoError(t, err)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal(got, &cfg), string(got))
	require.Equal(t, map[string]string{
		"type":          "http",
		"url":           "http://127.0.0.1:47613/mcp",
		"headersHelper": `"` + bin + `" http headers`,
	}, cfg)
	require.Contains(t, out.String(), "Full Disk Access: "+bin)
}

func TestHelperCommandQuotesOddPaths(t *testing.T) {
	require.Equal(t, `'/a/$b'\''/c' http headers`, helperCommand(`/a/$b'/c`))
}

func TestPrintedInPlaceInstallNamesTheBinaryWhereItIs(t *testing.T) {
	var out bytes.Buffer
	bin := "/Users/someone/app/whatsapp-mcp/whatsapp-mcp"
	stale := "/Users/someone/Library/Application Support/whatsapp-mcp/bin/whatsapp-mcp"
	res := &pkgsetup.ServeAgentResult{Bin: bin, Plist: "/p", InPlace: true, RemovedCopy: stale}
	printInstalled(&out, res, "127.0.0.1:47613", "/s", macos.Accessibility)
	s := out.String()
	require.Contains(t, s, "Full Disk Access: "+bin)
	require.Contains(t, s, "Accessibility: "+bin)
	require.Contains(t, s, "Removed "+stale)
	require.Contains(t, s, `\"`+bin+`\" http headers`)
	require.NotContains(t, s, "copied in")
}

// runClientAdd runs `client add --state-dir <state> box` with stdin and returns its error.
func runClientAdd(t *testing.T, state string, stdin io.Reader) error {
	t.Helper()
	app := &cli.App{
		Reader: stdin, Writer: io.Discard, ErrWriter: io.Discard,
		ExitErrHandler: func(*cli.Context, error) {},
		Commands:       []*cli.Command{{Name: "add", Flags: []cli.Flag{stateDirFlag()}, Action: clientAdd}},
	}
	return app.Run([]string{"whatsapp-mcp", "add", "--state-dir", state, "box"})
}

func TestClientAddRefusesLongInputInsteadOfCuttingIt(t *testing.T) {
	state := t.TempDir()
	err := runClientAdd(t, state, strings.NewReader(strings.Repeat("a", maxTokenInput+1)))
	require.ErrorContains(t, err, "longer than")
	names, err := serve.ListClients(state)
	require.NoError(t, err)
	require.Empty(t, names)

	require.NoError(t, runClientAdd(t, state, strings.NewReader(strings.Repeat("a1", 20)+"\n")))
	names, err = serve.ListClients(state)
	require.NoError(t, err)
	require.Equal(t, []string{"box"}, names)
}

// TestHeadersWithoutATokenNamesHTTPInstall: following setup's advice here would install a second server.
func TestHeadersWithoutATokenNamesHTTPInstall(t *testing.T) {
	var out bytes.Buffer
	err := printHeaders(&out, t.TempDir())
	require.ErrorContains(t, err, "whatsapp-mcp http install")
	require.NotContains(t, err.Error(), "setup")
	require.Empty(t, out.String())
}
