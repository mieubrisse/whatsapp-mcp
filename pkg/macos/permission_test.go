package macos

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDraftingPermission(t *testing.T) {
	both := SystemAppProtectionOverride + " (called " + Accessibility + " before macOS 27.3)"
	for _, tc := range []struct {
		version string
		err     error
		want    string
	}{
		{version: "27.3", want: SystemAppProtectionOverride},
		{version: "27.3.1\n", want: SystemAppProtectionOverride},
		{version: "28.0", want: SystemAppProtectionOverride},
		{version: "28", want: SystemAppProtectionOverride},
		{version: "27.2.9", want: Accessibility},
		{version: "26.4", want: Accessibility},
		{version: "garbled", want: both},
		{version: "", want: both},
		{err: errors.New("exit status 1"), want: both},
	} {
		require.Equal(t, tc.want, DraftingPermission(tc.version, tc.err), "%q %v", tc.version, tc.err)
	}
}
