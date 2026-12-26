package setup

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRegisterJSONClientRemovesTempFileWhenRenameFails makes the final rename fail by marking the
// config immutable (chflags uchg), then checks the original is intact and no temporary file is left.
func TestRegisterJSONClientRemovesTempFileWhenRenameFails(t *testing.T) {
	body := `{"mcpServers": {}}`
	path := writeConfig(t, body)
	require.NoError(t, syscall.Chflags(path, 0x2)) // UF_IMMUTABLE
	t.Cleanup(func() { _ = syscall.Chflags(path, 0) })

	_, _, err := RegisterJSONClient(path, testBin, Stdio)
	require.ErrorContains(t, err, path)
	require.Equal(t, body, readFile(t, path))
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	for _, e := range entries {
		require.False(t, strings.HasSuffix(e.Name(), ".tmp"), "temporary file left behind: %s", e.Name())
	}
}
