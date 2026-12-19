//go:build darwin

package ax

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// fakeLsappinfo answers like lsappinfo and records the arguments of each run.
func fakeLsappinfo(front, info string, frontErr, infoErr error, calls *[]string) func(args ...string) ([]byte, error) {
	return func(args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		if args[0] == "front" {
			return []byte(front), frontErr
		}
		return []byte(info), infoErr
	}
}

// sampleInfo has the shape of `lsappinfo info` output, including the trailing spaces it prints on two lines.
const sampleInfo = "[ NULL ]  ASN:0x0-0x257257: (in front) \n" +
	"    bundleID=\"com.example.terminal\"\n" +
	"    bundle path=[ NULL ] \n"

func TestActiveBundleID(t *testing.T) {
	var calls []string
	got := activeBundleID(fakeLsappinfo("ASN:0x0-0x257257:\n", sampleInfo, nil, nil, &calls))
	assert.Equal(t, "com.example.terminal", got)
	assert.Equal(t, []string{"front", "info -only bundleid ASN:0x0-0x257257:"}, calls)
}

// TestActiveBundleIDMacOS26 covers the shape `lsappinfo info -only bundleid` prints on macOS 26.
func TestActiveBundleIDMacOS26(t *testing.T) {
	got := activeBundleID(fakeLsappinfo("ASN:0x0-0x1:\n", `"CFBundleIdentifier"="com.example.terminal"`+"\n", nil, nil, new([]string)))
	assert.Equal(t, "com.example.terminal", got)
}

func TestActiveBundleIDUnknownIsEmpty(t *testing.T) {
	fail := errors.New("boom")
	cases := map[string]func(args ...string) ([]byte, error){
		"front fails":            fakeLsappinfo("", sampleInfo, fail, nil, new([]string)),
		"front garbage":          fakeLsappinfo("nothing in front\n", sampleInfo, nil, nil, new([]string)),
		"info fails":             fakeLsappinfo("ASN:0x0-0x1:\n", sampleInfo, nil, fail, new([]string)),
		"null bundle":            fakeLsappinfo("ASN:0x0-0x1:\n", `    bundleID=[ NULL ]`, nil, nil, new([]string)),
		"empty bundle":           fakeLsappinfo("ASN:0x0-0x1:\n", `    bundleID=""`, nil, nil, new([]string)),
		"null bundle, macOS 26":  fakeLsappinfo("ASN:0x0-0x1:\n", `"CFBundleIdentifier"=[ NULL ]`, nil, nil, new([]string)),
		"empty bundle, macOS 26": fakeLsappinfo("ASN:0x0-0x1:\n", `"CFBundleIdentifier"=""`, nil, nil, new([]string)),
	}
	for name, run := range cases {
		assert.Empty(t, activeBundleID(run), name)
	}
}
