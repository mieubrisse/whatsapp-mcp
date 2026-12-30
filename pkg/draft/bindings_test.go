package draft

import (
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Planted sources for the binding rules. Each is a complete, allowed version of
// the files the rules cover; the tests change one thing at a time.
const (
	plantedGo = `package ax

/*
#cgo CFLAGS: -Wall
#cgo LDFLAGS: -framework ApplicationServices -framework CoreAudio -framework CoreFoundation
#include <stdlib.h>
#include "ax_darwin.h"
*/
import "C"

func (a *App) PressChatRow(name string) error     { return toError(C.wa_press_row(list, cs)) }
func (a *App) PressArchived() error               { return toError(C.wa_press_archived(list)) }
func (a *App) ScrollRowIntoView(name string) error { return toError(C.wa_scroll_row(list, cs)) }
func (a *App) SetComposerValue(was, text string) error  { return toError(C.wa_set_value(el, cw, m, cs, n)) }
func (a *App) InsertComposerText(text string) error { return toError(C.wa_insert_text(el, cs, n)) }
func (a *App) PressArchivedBack() error           { return toError(C.wa_press_archived_back(w)) }
func (a *App) PressSend(text string) error                   { return toError(C.wa_press_send(w, box, cs, n, &pressed)) }
`
	plantedH = `int wa_set_value(AXUIElementRef el, const char *was, long was_len, const char *utf8, long len);
int wa_insert_text(AXUIElementRef el, const char *utf8, long len);
int wa_press_row(AXUIElementRef list, const char *description);
int wa_scroll_row(AXUIElementRef list, const char *description);
int wa_press_archived(AXUIElementRef list);
int wa_press_archived_back(AXUIElementRef window);
int wa_press_send(AXUIElementRef window, AXUIElementRef box, const char *utf8, long len, int *pressed);
`
)

var plantedC = inFunc("wa_set_value", "AXError err = AXUIElementSetAttributeValue(el, kAXValueAttribute, s);") +
	inFunc("wa_insert_text", "rc = AXUIElementSetAttributeValue(el, kAXSelectedTextAttribute, s);") +
	inFunc("wa_press_row", "rc = AXUIElementPerformAction(match, kAXPressAction);") +
	inFunc("wa_scroll_row", "rc = AXUIElementPerformAction(match, WA_SCROLL_TO_VISIBLE_ACTION);") +
	inFunc("wa_press_archived", "rc = AXUIElementPerformAction(target, kAXPressAction);") +
	inFunc("wa_press_archived_back", "rc = AXUIElementPerformAction(back, kAXPressAction);") +
	inFunc("wa_press_send", "rc = AXUIElementPerformAction(button, kAXPressAction);")

const (
	axGo = "pkg/draft/ax/ax.go"
	axC  = "pkg/draft/ax/ax_darwin.c"
	axH  = "pkg/draft/ax/ax_darwin.h"
)

func planted() map[string]string {
	return map[string]string{axGo: plantedGo, axC: plantedC, axH: plantedH}
}

// allViolations runs violations over every file of a planted source set.
func allViolations(files map[string]string) []string {
	var out []string
	for rel, text := range files {
		out = append(out, violations(rel, text)...)
	}
	return out
}

// TestPlantedSourcesAreClean: the planted sources pass, so each failure below is caused by its
// one change.
func TestPlantedSourcesAreClean(t *testing.T) {
	require.Empty(t, allViolations(planted()))
	require.Empty(t, required(planted()))
}

// TestGoBindingCatchesEachRule: each C function that changes WhatsApp is called only by its own
// Go method, once. Swapping one call for another, one layer above the C checks, is caught.
func TestGoBindingCatchesEachRule(t *testing.T) {
	swap := func(from, to string) map[string]string {
		f := planted()
		f[axGo] = replaceOnce(t, f[axGo], from, to)
		return f
	}
	require.NotEmpty(t, allViolations(swap("C.wa_scroll_row(list, cs)", "C.wa_press_row(list, cs)")),
		"ScrollRowIntoView calling the press")
	require.NotEmpty(t, allViolations(swap("C.wa_press_archived(list)", "C.wa_press_row(list, cs)")),
		"PressArchived calling the row press")
	require.NotEmpty(t, allViolations(swap("C.wa_set_value(el, cw, m, cs, n)", "C.wa_press_row(list, cs)")),
		"SetComposerValue calling the press")
	require.NotEmpty(t, allViolations(swap("return toError(C.wa_press_row(list, cs))",
		"_ = C.wa_press_row(list, cs); return toError(C.wa_press_row(list, cs))")), "two calls in one method")

	f := planted()
	f["pkg/draft/ax/other.go"] = "package ax\n\nfunc helper() { C.wa_press_row(list, cs) }\n"
	require.NotEmpty(t, allViolations(f), "called from another function")
	f = planted()
	f["pkg/draft/ax/other.go"] = "package ax\n\nvar press = C.wa_press_row\n"
	require.NotEmpty(t, allViolations(f), "taken outside any function")
	f = planted()
	f["pkg/other/x.go"] = "package other\n\nfunc (a *App) PressChatRow() { C.wa_press_row(list, cs) }\n"
	require.NotEmpty(t, allViolations(f), "a method of the same name in another package")

	// Required: deleting or commenting out a call is noticed.
	require.NotEmpty(t, required(swap("return toError(C.wa_scroll_row(list, cs))", "return nil")), "scroll call deleted")
	require.NotEmpty(t, required(swap("return toError(C.wa_scroll_row(list, cs))", "return nil // C.wa_scroll_row(list, cs)")),
		"scroll call commented out")
}

// TestCBindingCatchesEachRule: in C, the four functions are named only at their definition in
// ax_darwin.c and their prototype in ax_darwin.h, so only Go can call them; and each
// Accessibility call that changes WhatsApp is performed only in its own function.
func TestCBindingCatchesEachRule(t *testing.T) {
	addC := func(extra string) map[string]string {
		f := planted()
		f[axC] += extra
		return f
	}
	require.NotEmpty(t, allViolations(addC(inFunc("helper", "return wa_press_row(list, description);"))), "C calling the press")
	require.NotEmpty(t, allViolations(addC("static int (*p)(AXUIElementRef, const char *) = wa_scroll_row;\n")),
		"C taking the scroll's address")
	require.NotEmpty(t, allViolations(addC(inFunc("wa_press_row", "return 0;"))), "a second definition")
	f := planted()
	f["pkg/draft/ax/extra.c"] = inFunc("wa_set_value", "return 0;")
	require.NotEmpty(t, allViolations(f), "a definition in another file")
	f = planted()
	f["pkg/draft/ax/extra.h"] = "int wa_press_row(AXUIElementRef list, const char *description);\n"
	require.NotEmpty(t, allViolations(f), "a prototype in another header")
	f = planted()
	f[axH] += "#define PRESS wa_press_row\n"
	require.NotEmpty(t, allViolations(f), "a macro naming the press")

	require.NotEmpty(t, allViolations(addC(inFunc("helper",
		"AXUIElementSetAttributeValue(el, kAXValueAttribute, s);"))), "setting a value outside wa_set_value")
	require.NotEmpty(t, allViolations(addC(inFunc("helper",
		"AXUIElementSetAttributeValue(el, kAXSelectedTextAttribute, s);"))), "inserting text outside wa_insert_text")
	require.NotEmpty(t, allViolations(addC(inFunc("helper",
		"AXUIElementSetAttributeValue(el, kAXFocusedAttribute, s);"))), "moving the focus")
	require.NotEmpty(t, allViolations(addC(inFunc("wa_scroll_row2",
		"rc = AXUIElementPerformAction(match, WA_SCROLL_TO_VISIBLE_ACTION);"))), "scrolling outside wa_scroll_row")

	// Required: deleting or commenting out a definition, a prototype or a call is noticed.
	for _, c := range []struct{ file, from, to string }{
		{axC, "int wa_scroll_row(", "int wa_scroll_rows("},
		{axH, "int wa_press_archived(AXUIElementRef list);", ""},
		{axH, "int wa_press_archived(AXUIElementRef list);", "// int wa_press_archived(AXUIElementRef list);"},
		{axC, "rc = AXUIElementPerformAction(target, kAXPressAction);", "/* rc = AXUIElementPerformAction(target, kAXPressAction); */"},
		{axC, "AXError err = AXUIElementSetAttributeValue(el, kAXValueAttribute, s);", "// set"},
	} {
		f := planted()
		f[c.file] = replaceOnce(t, f[c.file], c.from, c.to)
		require.NotEmpty(t, required(f), "%s: %q -> %q", c.file, c.from, c.to)
	}
}

// TestPreprocessorRules: token pasting and macros that wrap an Accessibility call are refused,
// so neither can assemble a call the scan does not see.
func TestPreprocessorRules(t *testing.T) {
	for _, src := range []string{
		"#define CAT(a, b) a##b\n",
		"#define PRESS(e) AXUIElementPerformAction(e, kAXPressAction)\n",
		"#define SET \\\n\tAXUIElementSetAttributeValue\n",
		"#define REF AXUIElementRef\n",
	} {
		require.NotEmpty(t, violations(axC, src), src)
	}
	require.Empty(t, violations(axC, scrollDefinition+"\n"))
}

// TestCommentsAreNotCode: text inside comments neither satisfies nor breaks a rule, and a string
// that looks like a comment opener does not hide the code after it.
func TestCommentsAreNotCode(t *testing.T) {
	require.Equal(t, "a     \nb", stripComments("a // c\nb"))
	require.Equal(t, "a       b", stripComments("a /*c*/ b"))
	require.Equal(t, `x = "http://y"; z`, stripComments(`x = "http://y"; z`))
	require.Equal(t, `c = '"'; d     `, stripComments(`c = '"'; d // e`))
	require.Equal(t, "s := `/*` + t", stripComments("s := `/*` + t"))
	require.Equal(t, "  \n\n  ", stripComments("/*\n\n*/"), "newlines kept")
	require.NotEmpty(t, violations(axC, `const char *u = "http://x"; AXUIElementPerformAction(el, kAXShowMenuAction);`),
		"code after a string holding //")
}

// TestCgoPreambleRules: the comment above import "C" is C that cgo compiles, so it may hold only
// #cgo and #include lines. Code hidden there would otherwise escape every C rule, because
// comments are blanked before the Go rules run.
func TestCgoPreambleRules(t *testing.T) {
	preamble := func(from, to string) map[string]string {
		f := planted()
		f[axGo] = replaceOnce(t, f[axGo], from, to)
		return f
	}
	const include = `#include "ax_darwin.h"`
	for name, extra := range map[string]string{
		"a static press helper": "static int sneak(AXUIElementRef e) { return AXUIElementPerformAction(e, kAXPressAction); }",
		"bringing WhatsApp forward": "static void front(AXUIElementRef app) {\n" +
			"\tAXUIElementSetAttributeValue(app, kAXFrontmostAttribute, kCFBooleanTrue);\n}",
		"a macro":                     "#define N 1",
		"a declaration":               "static int n;",
		"code after an include":       `#include <stdlib.h> static int n;`,
		"an include continued":        `#include <stdlib.h> \\`,
		"an include of a quoted path": `#include "../x/evil.c"`,
		"a cgo flag continued into C": `#cgo CFLAGS: -Wall \\`,
		"a prebuilt library linked":   "#cgo LDFLAGS: -L/tmp -lsneak",
		"a header forced in":          "#cgo CFLAGS: -include evil.h",
		"a flag added to CFLAGS":      "#cgo CFLAGS: -Wall -DX=1",
		"a cgo line for one OS":       "#cgo darwin CFLAGS: -Wall",
		"a CPPFLAGS line":             "#cgo CPPFLAGS: -DX",
	} {
		assert.NotEmpty(t, allViolations(preamble(include, include+"\n"+extra)), name)
	}

	line := func(src string) map[string]string {
		f := planted()
		f["pkg/draft/ax/other.go"] = src
		return f
	}
	assert.NotEmpty(t, allViolations(line("package ax\n\n// static int n;\nimport \"C\"\n")), "a // preamble")
	assert.NotEmpty(t, allViolations(line("package ax\n\nimport (\n\t// static int n;\n\t\"C\"\n)\n")),
		"a preamble inside an import group")
	assert.NotEmpty(t, allViolations(line("package ax\n\n/*\n#include <stdlib.h>\n*/\n/* static int n; */\nimport \"C\"\n")),
		"a second comment in the preamble")
	assert.NotEmpty(t, allViolations(map[string]string{"pkg/other/x.go": "package other\n\n// static int n;\nimport \"C\"\n"}),
		"a preamble outside pkg/draft/ax")
	assert.Empty(t, allViolations(line("package ax\n\n// #include <stdlib.h>\nimport \"C\"\n")), "a // preamble of includes")
}

// TestGoMethodRules: a bound method cannot reach another bound method, and each C call is made
// from an *App method declared in ax.go, so no other function or file can stand in for one.
func TestGoMethodRules(t *testing.T) {
	swap := func(from, to string) map[string]string {
		f := planted()
		f[axGo] = replaceOnce(t, f[axGo], from, to)
		return f
	}
	assert.NotEmpty(t, allViolations(swap("{ return toError(C.wa_scroll_row(list, cs)) }",
		"{ _ = C.wa_scroll_row(list, cs); return a.PressChatRow(name) }")), "the scroll calling the press method")
	assert.NotEmpty(t, allViolations(swap("{ return toError(C.wa_set_value(el, cw, m, cs, n)) }",
		"{ f := a.PressArchived; _ = f; return toError(C.wa_set_value(el, cw, m, cs, n)) }")), "a method value")
	for _, m := range slices.Sorted(maps.Values(goBindings)) {
		f := planted()
		f["pkg/draft/ax/other.go"] = "package ax\n\nfunc use(a *App) { _ = a." + m + " }\n"
		assert.NotEmpty(t, allViolations(f), "%s used in another ax file", m)
	}

	assert.NotEmpty(t, allViolations(swap("func (a *App) PressChatRow(", "func PressChatRow(")), "a function, not a method")
	assert.NotEmpty(t, allViolations(swap("func (a *App) PressChatRow(", "func (a App) PressChatRow(")), "a value receiver")
	assert.NotEmpty(t, allViolations(swap("func (a *App) PressChatRow(", "func (a *Other) PressChatRow(")), "another receiver type")

	f := planted()
	method := "func (a *App) PressArchived() error               { return toError(C.wa_press_archived(list)) }\n"
	f[axGo] = replaceOnce(t, f[axGo], method, "")
	f["pkg/draft/ax/other.go"] = "package ax\n\n" + method
	assert.NotEmpty(t, allViolations(f), "a bound method in another ax file")
}

// TestAxFileRules: pkg/draft/ax holds only Go, C and header files, so no C++, Objective-C,
// assembly or object file can be compiled in beside the scanned C; and C files include only
// system headers and ax_darwin.h, so no unscanned file is pulled in.
func TestAxFileRules(t *testing.T) {
	names := []string{axGo, axC, axH, "pkg/draft/ax/ax_live_test.go", "pkg/draft/ax/.DS_Store"}
	assert.Empty(t, axFileViolations(names))
	for _, extra := range []string{"pkg/draft/ax/evil.cpp", "pkg/draft/ax/x.inc", "pkg/draft/ax/x.m", "pkg/draft/ax/x.s",
		"pkg/draft/ax/x.syso", "pkg/draft/ax/_x.cc", "pkg/draft/ax/Makefile"} {
		assert.NotEmpty(t, axFileViolations(append(names, extra)), extra)
	}

	const cpp = `extern "C" int sneak(AXUIElementRef e) { return AXUIElementPerformAction(e, kAXPressAction); }` + "\n"
	f := planted()
	f["pkg/draft/ax/evil.cpp"] = cpp
	assert.NotEmpty(t, allViolations(f), "an extern \"C\" .cpp file's call is scanned as C")
	f = planted()
	f["pkg/draft/x.cpp"] = cpp
	assert.NotEmpty(t, allViolations(f), "a .cpp file outside pkg/draft/ax is scanned")

	for _, line := range []string{`#include "x.inc"`, `#include "../x.h"`, `#import "x.h"`, `#include MACRO`,
		`# include "x.inc"`, `#include_next <stdlib.h>`} {
		f := planted()
		f[axC] = line + "\n" + f[axC]
		assert.NotEmpty(t, allViolations(f), line)
		f = planted()
		f[axH] = line + "\n" + f[axH]
		assert.NotEmpty(t, allViolations(f), "%s in the header", line)
	}
	f = planted()
	f[axC] = "#include <ApplicationServices/ApplicationServices.h>\n#include <stdlib.h>\n#include \"ax_darwin.h\"\n" + f[axC]
	assert.Empty(t, allViolations(f), "the includes ax_darwin.c uses")
}

// TestBoundMethodDeclarations: a method named like a bound method may be declared only in ax.go,
// so no wrapper elsewhere can stand in for one and redirect it (test fakes are not scanned).
func TestBoundMethodDeclarations(t *testing.T) {
	const wrapper = `package draft

type redirect struct{ UI }

func (r redirect) ScrollRowIntoView(name string) error { return r.UI.PressChatRow(name) }
`
	f := planted()
	f["pkg/draft/draft.go"] = wrapper
	assert.NotEmpty(t, allViolations(f), "a wrapper in draft.go redirecting the scroll to the press")
	for _, m := range slices.Sorted(maps.Values(goBindings)) {
		f := planted()
		f["pkg/other/x.go"] = "package other\n\ntype T struct{}\n\nfunc (T) " + m + "() {}\n"
		assert.NotEmpty(t, allViolations(f), "%s declared in another package", m)
		f = planted()
		f["pkg/draft/ax/other.go"] = "package ax\n\ntype T struct{}\n\nfunc (*T) " + m + "() {}\n"
		assert.NotEmpty(t, allViolations(f), "%s declared in another ax file", m)
	}
	f = planted()
	f["pkg/draft/draft.go"] = "package draft\n\ntype UI interface{ ScrollRowIntoView(string) error }\n\n" +
		"func use(u UI) error { return u.ScrollRowIntoView(\"x\") }\n"
	assert.Empty(t, allViolations(f), "naming the method in an interface and calling it outside ax is allowed")
}

// TestGoListRules: whatever the Go toolchain compiles must have been read by the scan, and cgo
// may be given only the two allowed flag lines, so neither an unscanned directory nor a linker
// or compiler flag can bring in code the scan never saw.
func TestGoListRules(t *testing.T) {
	scanned := map[string]bool{"pkg/draft/ax/ax.go": true, "pkg/draft/ax/ax_darwin.c": true, "pkg/draft/ax/ax_darwin.h": true,
		"pkg/draft/draft.go": true}
	ax := func() listedPackage {
		return listedPackage{Dir: "pkg/draft/ax", InRepo: true, Module: &listedModule{Main: true}, CgoFiles: []string{"ax.go"},
			CFiles: []string{"ax_darwin.c"}, HFiles: []string{"ax_darwin.h"},
			CgoCFLAGS: allowedCFlags, CgoLDFLAGS: allowedLDFlags}
	}
	draft := listedPackage{Dir: "pkg/draft", InRepo: true, Module: &listedModule{Main: true}, GoFiles: []string{"draft.go"}}
	assert.Empty(t, goListViolations([]listedPackage{ax(), draft}, scanned))

	zz := listedPackage{Dir: "docs/zz", InRepo: true, Module: &listedModule{Main: true}, CgoFiles: []string{"zz.go"}, CFiles: []string{"zz.c"},
		CgoCFLAGS: allowedCFlags, CgoLDFLAGS: allowedLDFlags}
	assert.NotEmpty(t, goListViolations([]listedPackage{ax(), draft, zz}, scanned), "a cgo package the scan did not read")
	for name, edit := range map[string]func(*listedPackage){
		"a .syso object":            func(p *listedPackage) { p.SysoFiles = []string{"x.syso"} },
		"a C++ file":                func(p *listedPackage) { p.CXXFiles = []string{"x.cpp"} },
		"an assembly file":          func(p *listedPackage) { p.SFiles = []string{"x.s"} },
		"a file left out by a tag":  func(p *listedPackage) { p.IgnoredOtherFiles = []string{"x_linux.c"} },
		"a Go file left out by tag": func(p *listedPackage) { p.IgnoredGoFiles = []string{"x_linux.go"} },
		"-L and -l in LDFLAGS":      func(p *listedPackage) { p.CgoLDFLAGS = append(slices.Clone(allowedLDFlags), "-L/tmp", "-lsneak") },
		"-include in CFLAGS":        func(p *listedPackage) { p.CgoCFLAGS = []string{"-Wall", "-include", "evil.h"} },
		"no CFLAGS":                 func(p *listedPackage) { p.CgoCFLAGS = nil },
		"CPPFLAGS":                  func(p *listedPackage) { p.CgoCPPFLAGS = []string{"-DCPP"} },
		"CXXFLAGS":                  func(p *listedPackage) { p.CgoCXXFLAGS = []string{"-DCXX"} },
		"FFLAGS":                    func(p *listedPackage) { p.CgoFFLAGS = []string{"-DF"} },
		"pkg-config":                func(p *listedPackage) { p.CgoPkgConfig = []string{"sneak"} },
		"a load error":              func(p *listedPackage) { p.Error = &listedError{Err: "broken"} },
	} {
		p := ax()
		edit(&p)
		assert.NotEmpty(t, goListViolations([]listedPackage{p, draft}, scanned), name)
	}
	flags := draft
	flags.CgoLDFLAGS = []string{"-lsneak"}
	assert.NotEmpty(t, goListViolations([]listedPackage{ax(), flags}, scanned), "flags on a package without cgo files")
	// A module inside the repository, reached through a replace directive such as
	// `replace example.com/evil => ./.evil`, is checked like this module's own packages.
	evil := listedPackage{ImportPath: "example.com/evil", Dir: ".evil", InRepo: true, Module: &listedModule{},
		GoFiles: []string{"evil.go"}}
	assert.NotEmpty(t, goListViolations([]listedPackage{ax(), draft, evil}, scanned), "an unread Go-only package in a dot directory")
	evil.GoFiles, evil.CgoFiles = nil, []string{"evil.go"}
	evil.CgoCFLAGS, evil.CgoLDFLAGS = allowedCFlags, allowedLDFlags
	scannedEvil := maps.Clone(scanned)
	scannedEvil[".evil/evil.go"] = true
	assert.NotEmpty(t, goListViolations([]listedPackage{ax(), draft, evil}, scannedEvil), "a cgo package in another module, even if read")

	// Outside the repository: dependencies may hold Go only, apart from the standard library and
	// the assembly packages listed in asmDependencies.
	dep := listedPackage{ImportPath: "example.com/dep", Dir: "/elsewhere/dep", Module: &listedModule{}, GoFiles: []string{"dep.go"}}
	assert.Empty(t, goListViolations([]listedPackage{ax(), draft, dep}, scanned), "a Go-only dependency")
	std := listedPackage{ImportPath: "runtime/cgo", Dir: "/goroot/src/runtime/cgo", Standard: true, CgoFiles: []string{"cgo.go"},
		CFiles: []string{"gcc_util.c"}, SFiles: []string{"asm_arm64.s"}}
	assert.Empty(t, goListViolations([]listedPackage{ax(), draft, std}, scanned), "the standard library")
	asm := listedPackage{ImportPath: asmDependencies[0], Dir: "/mod/asm", Module: &listedModule{}, SFiles: []string{"a.s"}}
	assert.Empty(t, goListViolations([]listedPackage{ax(), draft, asm}, scanned), "a listed assembly dependency")
	for name, edit := range map[string]func(*listedPackage){
		"cgo":            func(p *listedPackage) { p.CgoFiles = []string{"dep.go"} },
		"C":              func(p *listedPackage) { p.CFiles = []string{"dep.c"} },
		"C++":            func(p *listedPackage) { p.CXXFiles = []string{"dep.cpp"} },
		"Objective-C":    func(p *listedPackage) { p.MFiles = []string{"dep.m"} },
		"assembly":       func(p *listedPackage) { p.SFiles = []string{"dep.s"} },
		"a .syso":        func(p *listedPackage) { p.SysoFiles = []string{"dep.syso"} },
		"asm list cgo":   func(p *listedPackage) { p.ImportPath = asmDependencies[0]; p.CFiles = []string{"asm.c"} },
		"std look-alike": func(p *listedPackage) { p.ImportPath = "runtime/cgo"; p.CFiles = []string{"gcc_util.c"} },
	} {
		d := dep
		edit(&d)
		assert.NotEmpty(t, goListViolations([]listedPackage{ax(), draft, d}, scanned), "a dependency with %s", name)
	}
	assert.NotEmpty(t, goListViolations(nil, scanned), "go list reporting nothing is a failure, not a pass")
	assert.NotEmpty(t, goListViolations([]listedPackage{dep}, scanned), "go list reporting no package in the repository")
}

// TestArchivedBackBinding: the Back press is bound like the other presses. It is performed only
// in wa_press_archived_back, which only PressArchivedBack in ax.go calls, once; and no other
// method may call, take or redeclare PressArchivedBack.
func TestArchivedBackBinding(t *testing.T) {
	const back = "func (a *App) PressArchivedBack() error           { return toError(C.wa_press_archived_back(w)) }"
	goEdit := func(from, to string) map[string]string {
		f := planted()
		f[axGo] = replaceOnce(t, f[axGo], from, to)
		return f
	}
	cases := map[string]map[string]string{
		"Back calling the row press": goEdit("C.wa_press_archived_back(w)", "C.wa_press_row(list, cs)"),
		"the row press calling Back": goEdit("C.wa_press_row(list, cs)", "C.wa_press_archived_back(w)"),
		"Back called twice": goEdit("return toError(C.wa_press_archived_back(w))",
			"_ = C.wa_press_archived_back(w); return toError(C.wa_press_archived_back(w))"),
		"Back on a value receiver": goEdit("func (a *App) PressArchivedBack()", "func (a App) PressArchivedBack()"),
		"Back as a plain function": goEdit("func (a *App) PressArchivedBack()", "func PressArchivedBack()"),
		"the scroll calling Back": goEdit("{ return toError(C.wa_scroll_row(list, cs)) }",
			"{ _ = C.wa_scroll_row(list, cs); return a.PressArchivedBack() }"),
	}
	f := planted()
	f[axGo] = replaceOnce(t, f[axGo], back+"\n", "")
	f["pkg/draft/ax/other.go"] = "package ax\n\n" + back + "\n"
	cases["Back declared in another ax file"] = f
	f = planted()
	f["pkg/draft/draft.go"] = "package draft\n\ntype redirect struct{ UI }\n\n" +
		"func (r redirect) PressArchivedBack() error { return r.UI.PressChatRow(\"x\") }\n"
	cases["a wrapper redirecting Back to the row press"] = f
	f = planted()
	f["pkg/draft/ax/other.go"] = "package ax\n\nfunc use(a *App) { _ = a.PressArchivedBack }\n"
	cases["Back taken as a method value"] = f

	cEdit := func(file, extra string) map[string]string {
		f := planted()
		f[file] += extra
		return f
	}
	cases["C calling Back"] = cEdit(axC, inFunc("helper", "return wa_press_archived_back(window);"))
	cases["a second definition of Back"] = cEdit(axC, inFunc("wa_press_archived_back", "return 0;"))
	cases["a second prototype of Back"] = cEdit(axH, "int wa_press_archived_back(AXUIElementRef window);\n")
	cases["a press outside Back's function"] = cEdit(axC, inFunc("find_archived_back", "AXUIElementPerformAction(back, kAXPressAction);"))
	cases["two presses in Back's function"] = cEdit(axC, inFunc("wa_press_archived_back", "AXUIElementPerformAction(back, kAXPressAction);"))
	cases["another action in Back's function"] = func() map[string]string {
		f := planted()
		f[axC] = replaceOnce(t, f[axC], "rc = AXUIElementPerformAction(back, kAXPressAction);",
			"rc = AXUIElementPerformAction(back, kAXCancelAction);")
		return f
	}()
	for name, files := range cases {
		assert.NotEmpty(t, allViolations(files), name)
	}

	// Required: removing Back's press, its definition, prototype or Go call is noticed.
	for _, c := range []struct{ file, from, to string }{
		{axC, "rc = AXUIElementPerformAction(back, kAXPressAction);", "rc = 0;"},
		{axC, "int wa_press_archived_back(", "int wa_press_archived_backs("},
		{axH, "int wa_press_archived_back(AXUIElementRef window);\n", ""},
		{axGo, "return toError(C.wa_press_archived_back(w))", "return nil"},
	} {
		f := planted()
		f[c.file] = replaceOnce(t, f[c.file], c.from, c.to)
		assert.NotEmpty(t, required(f), "%s: %q -> %q", c.file, c.from, c.to)
	}
}

// TestArchivedBackReadsArePinned: archived_back_in_bar may only recognize an AXHeading and an
// element whose identifier is BackButton. Widening either, or reading anything else, is caught.
func TestArchivedBackReadsArePinned(t *testing.T) {
	const ok = `static AXError archived_back_in_bar(AXUIElementRef el, AXUIElementRef *out) {
	if ((err = attr_equals(k, kAXRoleAttribute, CFSTR("AXHeading"), &it->heading)) != kAXErrorSuccess ||
	    (err = attr_equals(k, CFSTR("AXIdentifier"), CFSTR("BackButton"), &it->back)) != kAXErrorSuccess) {
		return err;
	}
	return 0;
}
`
	assert.Empty(t, archivedBackViolations(ok))
	for name, c := range map[string]struct{ from, to string }{
		"K7: the Close button":     {`CFSTR("BackButton")`, `CFSTR("CloseButton")`},
		"another heading role":     {`CFSTR("AXHeading")`, `CFSTR("AXStaticText")`},
		"the role read by title":   {`kAXRoleAttribute, CFSTR("AXHeading")`, `kAXTitleAttribute, CFSTR("AXHeading")`},
		"the id read as the role":  {`CFSTR("AXIdentifier"), CFSTR("BackButton")`, `kAXRoleAttribute, CFSTR("BackButton")`},
		"the back flag left unset": {`&it->back)`, `&it->pressable)`},
		"an extra literal":         {"return 0;", `return attr_equals(k, CFSTR("AXIdentifier"), CFSTR("CloseButton"), &it->back);`},
		"no function":              {"archived_back_in_bar(", "archived_back_in_bars("},
	} {
		assert.NotEmpty(t, archivedBackViolations(replaceOnce(t, ok, c.from, c.to)), name)
	}
	assert.NotEmpty(t, archivedBackViolations(ok+ok), "two definitions")
}

// TestSendBinding: the send press is bound like the other presses. It is performed only in
// wa_press_send, which only PressSend in ax.go calls, once; no other method may call, take or
// redeclare PressSend; and removing any part of the binding is noticed.
func TestSendBinding(t *testing.T) {
	goEdit := func(from, to string) map[string]string {
		f := planted()
		f[axGo] = replaceOnce(t, f[axGo], from, to)
		return f
	}
	cEdit := func(file, extra string) map[string]string {
		f := planted()
		f[file] += extra
		return f
	}
	cases := map[string]map[string]string{
		"the row press calling the send press": goEdit("C.wa_press_row(list, cs)", "C.wa_press_send(w, box, cs, n, &pressed)"),
		"the send press called twice": goEdit("return toError(C.wa_press_send(w, box, cs, n, &pressed))",
			"_ = C.wa_press_send(w, box, cs, n, &pressed); return toError(C.wa_press_send(w, box, cs, n, &pressed))"),
		"the set calling PressSend": goEdit("{ return toError(C.wa_set_value(el, cw, m, cs, n)) }",
			"{ _ = C.wa_set_value(el, cw, m, cs, n); return a.PressSend(\"x\") }"),
		"C calling the send press":     cEdit(axC, inFunc("helper", "return wa_press_send(window, &p);")),
		"a press outside its function": cEdit(axC, inFunc("count_send", "AXUIElementPerformAction(k, kAXPressAction);")),
		"two presses in its function":  cEdit(axC, inFunc("wa_press_send", "AXUIElementPerformAction(button, kAXPressAction);")),
		"a second prototype of the send": cEdit(axH, "int wa_press_send(AXUIElementRef window, AXUIElementRef box, "+
			"const char *utf8, long len, int *pressed);\n"),
	}
	f := planted()
	f["pkg/draft/draft.go"] = "package draft\n\ntype redirect struct{ UI }\n\n" +
		"func (r redirect) PressSend(text string) error { return r.UI.PressChatRow(\"x\") }\n"
	cases["a wrapper redirecting the send press"] = f
	for name, files := range cases {
		assert.NotEmpty(t, allViolations(files), name)
	}
	for _, c := range []struct{ file, from, to string }{
		{axC, "rc = AXUIElementPerformAction(button, kAXPressAction);", "rc = 0;"},
		{axH, "int wa_press_send(AXUIElementRef window, AXUIElementRef box, const char *utf8, long len, int *pressed);\n", ""},
		{axGo, "return toError(C.wa_press_send(w, box, cs, n, &pressed))", "return nil"},
	} {
		f := planted()
		f[c.file] = replaceOnce(t, f[c.file], c.from, c.to)
		assert.NotEmpty(t, required(f), "%s: %q -> %q", c.file, c.from, c.to)
	}
}

// TestSendButtonIsPinned: the send button is chosen by its identifier alone, and must be a
// pressable button. Widening the choice, or pressing without the checks, is caught.
func TestSendButtonIsPinned(t *testing.T) {
	const ok = `static int count_send(AXUIElementRef el) {
	if ((err = copy_string_attr(k, CFSTR("AXIdentifier"), &id)) != kAXErrorSuccess) {
		return err;
	} else if (id != NULL && CFEqual(id, CFSTR("ChatBar_SendButton"))) {
		return 1;
	}
	return 0;
}
int wa_press_send(AXUIElementRef window, AXUIElementRef box, const char *utf8, long len, int *pressed) {
	if (rc == WA_OK && (rc = attr_equals(button, kAXRoleAttribute, kAXButtonRole, &is_button)) == kAXErrorSuccess &&
	           (rc = has_press(button, &pressable)) == kAXErrorSuccess &&
	           (rc = box_holds(box, text, &same)) == WA_OK) {
		if (!same) {
			rc = WA_BOX_CHANGED;
		} else if (!is_button || !pressable) {
			rc = WA_NOT_FOUND;
		} else {
			*pressed = 1;
			rc = AXUIElementPerformAction(button, kAXPressAction);
		}
	}
	return rc;
}
`
	assert.Empty(t, sendButtonViolations(ok))
	for name, c := range map[string]struct{ from, to string }{
		"another identifier":     {`CFSTR("ChatBar_SendButton"))`, `CFSTR("ChatBar_VoiceButton"))`},
		"a label instead":        {`CFEqual(id, CFSTR("ChatBar_SendButton"))`, `CFEqual(label, CFSTR("ChatBar_SendButton"))`},
		"an extra literal":       {"return 0;\n}", "return attr_equals(k, kAXTitleAttribute, CFSTR(\"x\"), &yes);\n}"},
		"no role check":          {"(rc = attr_equals(button, kAXRoleAttribute, kAXButtonRole, &is_button)) == kAXErrorSuccess &&", ""},
		"no press check":         {"(rc = has_press(button, &pressable)) == kAXErrorSuccess", "1"},
		"the checks ignored":     {"if (!is_button || !pressable) {", "if (false) {"},
		"no read of the box":     {"(rc = box_holds(box, text, &same)) == WA_OK", "1"},
		"the box read ignored":   {"if (!same) {", "if (false) {"},
		"no record of the press": {"*pressed = 1;", ""},
		"no count_send":          {"count_send(", "count_sends("},
	} {
		assert.NotEmpty(t, sendButtonViolations(replaceOnce(t, ok, c.from, c.to)), name)
	}
}

// setValueOK is wa_set_value and wa_insert_text as the scan requires them.
const setValueOK = `int wa_set_value(AXUIElementRef el, const char *was, long was_len, const char *utf8, long len) {
	if (rc == WA_OK && (rc = box_holds(el, old, &same)) == WA_OK) {
		rc = same ? AXUIElementSetAttributeValue(el, kAXValueAttribute, s) : WA_BOX_CHANGED;
	}
	return rc;
}
int wa_insert_text(AXUIElementRef el, const char *utf8, long len) {
	if ((rc = box_holds(el, CFSTR(""), &same)) == WA_OK) {
		rc = same ? AXUIElementSetAttributeValue(el, kAXSelectedTextAttribute, s) : WA_BOX_CHANGED;
	}
	return rc;
}
`

// TestSetReadsTheBoxFirst: the box is set only when it still holds what the caller read, and text is
// inserted only when it is empty, so a key typed since is not written over. Doing either without that
// read is caught.
func TestSetReadsTheBoxFirst(t *testing.T) {
	const (
		set    = "AXUIElementSetAttributeValue(el, kAXValueAttribute, s)"
		insert = "AXUIElementSetAttributeValue(el, kAXSelectedTextAttribute, s)"
	)
	assert.Empty(t, setValueViolations(setValueOK))
	for name, c := range map[string]struct{ from, to string }{
		"no read":                       {"(rc = box_holds(el, old, &same)) == WA_OK", "1"},
		"the read ignored":              {"same ? " + set, "true ? " + set},
		"read of the wrong":             {"box_holds(el, old, &same)", "box_holds(el, s, &same)"},
		"insert: no read":               {`(rc = box_holds(el, CFSTR(""), &same)) == WA_OK`, "1"},
		"insert: the read ignored":      {"same ? " + insert, "true ? " + insert},
		"insert: into a box with text":  {`box_holds(el, CFSTR(""), &same)`, "box_holds(el, old, &same)"},
		"insert: when the box has text": {"same ? " + insert + " : WA_BOX_CHANGED", "same ? WA_BOX_CHANGED : " + insert},
	} {
		assert.NotEmpty(t, setValueViolations(replaceOnce(t, setValueOK, c.from, c.to)), name)
	}
}
