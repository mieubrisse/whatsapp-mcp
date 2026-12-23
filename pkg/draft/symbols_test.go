package draft

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// allowedSymbols are the only symbols package ax's compiled code may import, by what provides them.
// They are the symbols it imports today. A name scan of the source cannot stop a call reached
// through dlsym, an __asm label, the Objective-C runtime or CFBundleGetFunctionPointerForName,
// but each of those imports a symbol (dlsym, the label's target, objc_msgSend,
// CFBundleGetFunctionPointerForName) that is not here. Adding one is a change to the safety model
// in docs/safety.md and needs the same review.
var allowedSymbols = map[string][]string{
	// Read WhatsApp's UI, plus the two calls the bound functions make (see restrictedCalls).
	"Accessibility": {
		"_AXIsProcessTrusted", "_AXUIElementCopyActionNames", "_AXUIElementCopyAttributeValue",
		"_AXUIElementCreateApplication", "_AXUIElementCreateSystemWide", "_AXUIElementPerformAction",
		"_AXUIElementSetAttributeValue", "_AXUIElementSetMessagingTimeout",
	},
	// Read whether any process is recording (wa_mic_in_use). Neither opens a device.
	"CoreAudio": {"_AudioObjectGetPropertyData", "_AudioObjectGetPropertyDataSize"},
	// Strings, arrays and the bundle lookup that finds WhatsApp's process.
	"Core Foundation": {
		"_CFArrayContainsValue", "_CFArrayGetCount", "_CFArrayGetTypeID", "_CFArrayGetValueAtIndex",
		"_CFBooleanGetTypeID", "_CFBooleanGetValue",
		"_CFBundleCreate", "_CFBundleGetIdentifier", "_CFEqual", "_CFGetTypeID", "_CFRelease", "_CFRetain",
		"_CFStringCreateMutableCopy", "_CFStringCreateWithBytes", "_CFStringCreateWithCString",
		"_CFStringCreateWithCharacters", "_CFStringFindAndReplace", "_CFStringGetCString", "_CFStringGetLength",
		"_CFStringGetMaximumSizeForEncoding", "_CFStringGetTypeID", "_CFStringTrimWhitespace",
		"_CFURLCreateFromFileSystemRepresentation", "_kCFAllocatorDefault",
	},
	"C library and system": {
		"_calloc", "_free", "_malloc", "_strchr", "_strdup", "_strlen", "_strstr",
		"_proc_listallpids", "_proc_pidpath", "_dispatch_once",
	},
	// Emitted by the compiler or cgo, not called by name: CFSTR, stack checks (spelled
	// ___chkstk_darwin on arm64 and ____chkstk_darwin on amd64), dispatch_once's block, and cgo's glue.
	"compiler and cgo": {
		"___CFConstantStringClassReference", "___chkstk_darwin", "____chkstk_darwin", "___stack_chk_fail",
		"___stack_chk_guard", "__NSConcreteStackBlock", "__cgo_topofstack",
	},
}

// axImportPath is the one package in the repository allowed to use cgo, so the only one whose
// compiled code is checked.
const axImportPath = "github.com/swade1987/whatsapp-mcp/pkg/draft/ax"

// buildEnv is the environment of a plain go build, or of the release build in .goreleaser.yml,
// for arch. TestImportedSymbols checks .goreleaser.yml still sets the release values.
func buildEnv(arch string, release bool) []string {
	env := []string{"CGO_ENABLED=1", "GOOS=darwin", "GOARCH=" + arch}
	if !release {
		return env
	}
	env = append(env, "MACOSX_DEPLOYMENT_TARGET=13.0")
	if arch == "amd64" {
		return append(env, "CC=clang", "CGO_CFLAGS=-arch x86_64 -mmacosx-version-min=13.0",
			"CGO_LDFLAGS=-arch x86_64 -mmacosx-version-min=13.0")
	}
	return append(env, "CGO_CFLAGS=-mmacosx-version-min=13.0", "CGO_LDFLAGS=-mmacosx-version-min=13.0")
}

// importedSymbols builds the package at pkg in module directory dir with env added, and returns
// the symbols its objects import: undefined in one of its C or cgo objects and defined in none.
// The package archive holds an object for each C file and for cgo's glue, which is where a call
// from Go to C lands, so C reached from Go is covered too.
func importedSymbols(t *testing.T, dir, pkg string, env []string) []string {
	t.Helper()
	out := t.TempDir()
	archive := filepath.Join(out, "pkg.a")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", archive, pkg)
	build.Dir, build.Env = dir, append(os.Environ(), env...)
	b, err := build.CombinedOutput()
	require.NoError(t, err, "go build %s with %v: %s", pkg, env, b)
	extract := exec.CommandContext(t.Context(), "ar", "x", archive)
	extract.Dir = out
	b, err = extract.CombinedOutput()
	require.NoError(t, err, "ar x: %s", b)
	objects, err := filepath.Glob(filepath.Join(out, "*.o"))
	require.NoError(t, err)
	undefined, defined := map[string]bool{}, map[string]bool{}
	checked := 0
	for _, o := range objects {
		if filepath.Base(o) == "_go_.o" { // Go's own object, which nm cannot read; Go calls C only through cgo's glue
			continue
		}
		checked++
		for flag, into := range map[string]map[string]bool{"-u": undefined, "-gUj": defined} {
			b, err := exec.CommandContext(t.Context(), "nm", flag, o).Output()
			require.NoError(t, err, "nm %s %s", flag, o)
			for _, s := range strings.Fields(string(b)) {
				into[s] = true
			}
		}
	}
	require.NotZero(t, checked, "no C or cgo objects in the archive of %s", pkg)
	var imported []string
	for s := range undefined {
		if !defined[s] {
			imported = append(imported, s)
		}
	}
	slices.Sort(imported)
	return imported
}

// cgoViolations reports each package in the repository other than package ax that uses cgo, as
// only package ax's compiled code is checked.
func cgoViolations(pkgs []listedPackage) []string {
	var out []string
	seen := map[string]bool{} // go list runs once per architecture, so a package appears more than once
	for i := range pkgs {
		p := &pkgs[i]
		if p.InRepo && len(p.CgoFiles) > 0 && p.ImportPath != axImportPath && !seen[p.ImportPath] {
			seen[p.ImportPath] = true
			out = append(out, p.ImportPath+" uses cgo; only "+axImportPath+" may, as only its compiled code is checked")
		}
	}
	return out
}

// symbolViolations reports each imported symbol not in allowedSymbols.
func symbolViolations(imported []string) []string {
	var out []string
	for _, s := range imported {
		if !slices.ContainsFunc(slicesOf(allowedSymbols), func(group []string) bool { return slices.Contains(group, s) }) {
			out = append(out, axImportPath+" imports "+s+", which is not on the symbol allowlist")
		}
	}
	return out
}

// staleSymbols reports each allowed symbol that no build imported, so the list cannot grow past
// what the code needs.
func staleSymbols(used map[string]bool) []string {
	var out []string
	for _, group := range slicesOf(allowedSymbols) {
		for _, s := range group {
			if !used[s] {
				out = append(out, "allowed symbol "+s+" is not imported by any build; remove it")
			}
		}
	}
	slices.Sort(out)
	return out
}

func slicesOf(m map[string][]string) [][]string {
	var out [][]string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// TestImportedSymbols builds package ax as a plain go build and as the release build, for each
// release architecture, and fails on any symbol its compiled code imports that is not allowed.
func TestImportedSymbols(t *testing.T) {
	root := repoRoot(t)
	goreleaser, err := os.ReadFile(filepath.Join(root, ".goreleaser.yml"))
	require.NoError(t, err)
	for _, arch := range releaseArchs {
		for _, kv := range buildEnv(arch, true)[3:] {
			require.Contains(t, string(goreleaser), kv, "the release build no longer sets %s; update buildEnv", kv)
		}
	}
	require.Empty(t, cgoViolations(goList(t, root)))

	used := map[string]bool{}
	for _, arch := range releaseArchs {
		for _, release := range []bool{false, true} {
			imported := importedSymbols(t, root, "./pkg/draft/ax", buildEnv(arch, release))
			require.Empty(t, symbolViolations(imported), "%s, release build %v", arch, release)
			for _, s := range imported {
				used[s] = true
			}
		}
	}
	require.Empty(t, staleSymbols(used))
}

// plantC is the C file each C plant is written to.
const plantC = "plant.c"

// symbolPlants each reach a call that could send input without naming it where a source scan
// looks, and must each be caught by the symbol they import. They are compiled, never run.
var symbolPlants = []struct {
	name, file, src string
	want            []string
}{
	{"dlsym with a split string", plantC,
		"#include <dlfcn.h>\nvoid *plant(void) { return dlsym(RTLD_DEFAULT, \"C\" \"GEventTapPostEvent\"); }\n",
		[]string{"_dlsym"}},
	{"an __asm label", plantC, `#include <ApplicationServices/ApplicationServices.h>
extern AXError post_key(AXUIElementRef, CGCharCode, CGKeyCode, Boolean) __asm("_AXUIElementPostKeyboardEvent");
AXError plant(AXUIElementRef app) { return post_key(app, 0, 36, true); }
`, []string{"_AXUIElementPostKeyboardEvent"}},
	{"dlsym of a private input call", plantC,
		"#include <dlfcn.h>\nvoid *plant(void) { return dlsym(RTLD_DEFAULT, \"SLEventPost\"); }\n",
		[]string{"_dlsym"}},
	{"the Objective-C runtime", plantC, `#include <objc/runtime.h>
#include <objc/message.h>
void plant(void) { ((void (*)(id, SEL))objc_msgSend)((id)objc_getClass("NSEvent"), sel_registerName("x")); }
`, []string{"_objc_msgSend", "_objc_getClass", "_sel_registerName"}},
	{"CFBundleGetFunctionPointerForName", plantC, `#include <CoreFoundation/CoreFoundation.h>
void *plant(CFBundleRef b) { return CFBundleGetFunctionPointerForName(b, CFSTR("CGEventPost")); }
`, []string{"_CFBundleGetFunctionPointerForName"}},
	{"AXUIElementPostKeyboardEvent", plantC, `#include <ApplicationServices/ApplicationServices.h>
AXError plant(AXUIElementRef app) { return AXUIElementPostKeyboardEvent(app, 0, 36, true); }
`, []string{"_AXUIElementPostKeyboardEvent"}},
	{"CGPostKeyboardEvent", plantC, `#include <ApplicationServices/ApplicationServices.h>
CGError plant(void) { return CGPostKeyboardEvent(0, 36, true); }
`, []string{"_CGPostKeyboardEvent"}},
	{"CGEventCreate with CGEventTapPostEvent", plantC, `#include <ApplicationServices/ApplicationServices.h>
void plant(CGEventTapProxy proxy) { CGEventTapPostEvent(proxy, CGEventCreate(NULL)); }
`, []string{"_CGEventCreate", "_CGEventTapPostEvent"}},
	{"IOHIDPostEvent, named in no list", plantC, `#include <IOKit/hidsystem/IOHIDLib.h>
kern_return_t plant(io_connect_t c, NXEventData *d) { return IOHIDPostEvent(c, NX_KEYDOWN, (IOGPoint){0, 0}, d, 1, 0, 0); }
`, []string{"_IOHIDPostEvent"}},
	{"a call from Go through cgo", "plant.go", `package ax

// #include <CoreFoundation/CoreFoundation.h>
import "C"

func plant() { _ = C.CFBundleGetFunctionPointerForName(0, 0) }
`, []string{"_CFBundleGetFunctionPointerForName"}},
}

// TestImportedSymbolsCatchesPlants builds a copy of package ax with each plant added and checks
// that each is reported by the symbol it imports, and that the copy without a plant passes.
func TestImportedSymbolsCatchesPlants(t *testing.T) {
	root := repoRoot(t)
	files, err := filepath.Glob(filepath.Join(root, "pkg", "draft", "ax", "*"))
	require.NoError(t, err)
	module := func(t *testing.T) string {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module plant\n\ngo 1.24\n"), 0o600))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			require.NoError(t, err)
			//nolint:gosec // f comes from a glob of the repository's own package directory
			require.NoError(t, os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o600))
		}
		return dir
	}
	env := buildEnv("arm64", false)
	t.Run("no plant", func(t *testing.T) {
		t.Parallel()
		require.Empty(t, symbolViolations(importedSymbols(t, module(t), ".", env)))
	})
	for _, p := range symbolPlants {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			dir := module(t)
			require.NoError(t, os.WriteFile(filepath.Join(dir, p.file), []byte(p.src), 0o600))
			got := strings.Join(symbolViolations(importedSymbols(t, dir, ".", env)), "\n")
			for _, w := range p.want {
				require.Contains(t, got, " imports "+w+", which is not on the symbol allowlist")
			}
		})
	}
}

// TestStaleSymbolIsCaught: an allowed symbol no build imports is reported.
func TestStaleSymbolIsCaught(t *testing.T) {
	used := map[string]bool{}
	for _, group := range slicesOf(allowedSymbols) {
		for _, s := range group {
			used[s] = true
		}
	}
	require.Empty(t, staleSymbols(used))
	delete(used, "_strstr")
	require.Equal(t, []string{"allowed symbol _strstr is not imported by any build; remove it"}, staleSymbols(used))
}

// TestCgoOutsideAxIsCaught: a second package with cgo is reported, but a dependency with cgo is
// left to dependencyViolations.
func TestCgoOutsideAxIsCaught(t *testing.T) {
	ax := listedPackage{ImportPath: axImportPath, InRepo: true, CgoFiles: []string{"ax.go"}}
	other := listedPackage{ImportPath: "github.com/swade1987/whatsapp-mcp/pkg/other", InRepo: true, CgoFiles: []string{"o.go"}}
	dep := listedPackage{ImportPath: "example.com/dep", CgoFiles: []string{"d.go"}}
	require.Empty(t, cgoViolations([]listedPackage{ax, dep}))
	require.Equal(t, []string{other.ImportPath + " uses cgo; only " + axImportPath + " may, as only its compiled code is checked"},
		cgoViolations([]listedPackage{ax, other, other}))
}
