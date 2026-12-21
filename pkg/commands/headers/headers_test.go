package headers

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/swade1987/whatsapp-mcp/pkg/commands/serve"
)

func TestPrintWritesTheAuthorizationHeader(t *testing.T) {
	dir := t.TempDir()
	tok, err := serve.LoadOrCreateToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Print(&out, dir); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(out.String(), "\n") {
		t.Errorf("output %q does not end in a newline", out.String())
	}
	var got map[string]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("output is not a JSON object of strings: %v", err)
	}
	if len(got) != 1 || got["Authorization"] != "Bearer "+tok {
		t.Errorf("got %v, want only Authorization: Bearer <token>", got)
	}
}

func TestPrintWithNoTokenPointsToSetupAndCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	err := Print(&out, dir)
	if err == nil || !strings.Contains(err.Error(), "whatsapp-mcp setup") {
		t.Fatalf("error = %v, want one naming `whatsapp-mcp setup`", err)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q on failure", out.String())
	}
	if _, serr := os.Stat(serve.TokenPath(dir)); !os.IsNotExist(serr) {
		t.Errorf("the token file was created (stat error %v)", serr)
	}
}

func TestPrintRefusesATokenOthersCanRead(t *testing.T) {
	dir := t.TempDir()
	if _, err := serve.LoadOrCreateToken(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(serve.TokenPath(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Print(&out, dir); err == nil {
		t.Fatal("expected a refusal")
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q on failure", out.String())
	}
}
