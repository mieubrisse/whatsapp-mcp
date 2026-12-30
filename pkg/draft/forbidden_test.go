package draft

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// forbiddenTokens may not appear in any non-test source file (SC6, SC11): no
// synthetic keyboard or mouse input, no scripting bridge, nothing that brings
// an app forward, and nothing that names or confirms a send. Matched without
// regard to case.
var forbiddenTokens = []string{
	"CGEventPost", "CGEventPostToPid", "CGEventCreateKeyboardEvent", "CGEventCreateMouseEvent",
	"CGEventCreateScrollWheelEvent", "keystroke", "key code", "osascript", "activateWithOptions",
	".activate(", "NSApplicationActivate", "AXRaise", "kAXRaiseAction", `"Send"`, "AXConfirm",
}

// scrollDefinition is the one definition the scroll action constant may have. The constant is
// allowed in AXUIElementPerformAction beside kAXPressAction, so pinning its value keeps it from
// standing in for any other action.
const scrollDefinition = `#define WA_SCROLL_TO_VISIBLE_ACTION CFSTR("AXScrollToVisible")`

// scrollDefine matches any definition of the scroll action constant, capturing its value.
var scrollDefine = regexp.MustCompile(`#define\s+WA_SCROLL_TO_VISIBLE_ACTION\s+(.*)`)

// ident matches a C identifier, for the call patterns below.
const ident = `[A-Za-z_][A-Za-z0-9_]*`

// Where the calls that change WhatsApp may be made. In C, each allowed
// constant of each Accessibility call may be used only in its home function,
// as many times as given. The press is performed only on a confirmed chat row
// (wa_press_row), on the Archived entry (wa_press_archived), on the Archived
// list's Back button (wa_press_archived_back) and on the send button
// (wa_press_send), the scroll only
// on a chat row (wa_scroll_row), and the only attributes set are the message
// box's: its value (wa_set_value) and, to insert into an empty box, its selected
// text (wa_insert_text). The real source must have exactly these call sites.
// pressSendFn is the C function that presses the send button.
const pressSendFn = "wa_press_send"

var restrictedCalls = []struct {
	fn    string
	call  *regexp.Regexp // one call, capturing the constant argument
	homes map[string]map[string]int
}{
	{"AXUIElementPerformAction", performCall, map[string]map[string]int{
		"kAXPressAction": {"wa_press_row": 1, "wa_press_archived": 1, "wa_press_archived_back": 1,
			pressSendFn: 1},
		"WA_SCROLL_TO_VISIBLE_ACTION": {"wa_scroll_row": 1},
	}},
	{"AXUIElementSetAttributeValue", setCall, map[string]map[string]int{
		"kAXValueAttribute":        {setValueFn: 1},
		"kAXSelectedTextAttribute": {insertTextFn: 1},
	}},
}

// goBindings maps each C function that changes WhatsApp to the one method of
// package ax that may call it, once. In C these functions are named only at
// their definition in ax_darwin.c and their prototype in ax_darwin.h, so no C
// code calls them and Go reaches each through its own method alone.
var goBindings = map[string]string{
	"wa_press_row":           "PressChatRow",
	"wa_press_archived":      "PressArchived",
	"wa_press_archived_back": "PressArchivedBack",
	pressSendFn:              "PressSend",
	"wa_scroll_row":          opScroll,
	setValueFn:               opSet,
	insertTextFn:             opInsert,
}

const (
	axDir    = "pkg/draft/ax"
	axCFile  = "pkg/draft/ax/ax_darwin.c"
	axHFile  = "pkg/draft/ax/ax_darwin.h"
	axGoFile = "pkg/draft/ax/ax.go"
)

// appleConstantDirective matches a preprocessor line that defines or undefines
// one of the SDK's kAX constants, which could turn an allowed name into another action.
var appleConstantDirective = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*(define|undef)[ \t]+kAX`)

// defineDirective matches a #define with its continuation lines.
var defineDirective = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*define\b(?:[^\n]*\\\n)*[^\n]*`)

// performCall and setCall match one call each, capturing the constant argument.
var (
	performCall = regexp.MustCompile(`AXUIElementPerformAction\s*\(\s*` + ident + `\s*,\s*(` + ident + `)\s*\)`)
	setCall     = regexp.MustCompile(`AXUIElementSetAttributeValue\s*\(\s*` + ident + `\s*,\s*(` + ident + `)\s*,\s*` + ident + `\s*\)`)
)

// funcHead matches the start of a C function definition at the start of a
// line, capturing its name; the body starts at the match's closing brace.
var funcHead = regexp.MustCompile(`(?m)^[A-Za-z_][A-Za-z0-9_ \t\*]*?\b(` + ident + `)\s*\([^;{}()]*\)\s*\{`)

// isC reports whether rel is a C, Objective-C or header file.
func isC(rel string) bool {
	return slices.Contains(cExts, filepath.Ext(rel))
}

// File extensions: C-family sources and headers; everything the scan reads; and the only kinds of
// file pkg/draft/ax may hold.
const goExt = ".go"

var (
	cExts    = []string{".c", ".h", ".m", ".mm", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx"}
	scanExts = append([]string{goExt, ".s", ".S", ".sx"}, cExts...)
	axExts   = []string{goExt, ".c", ".h"}
)

// axFileViolations reports each file in pkg/draft/ax (and below) that is not Go, C or a header.
// Any other kind (C++, Objective-C, assembly, a prebuilt .syso object) could be compiled into
// the package unscanned. Names starting with "." are skipped, as go build ignores them.
func axFileViolations(names []string) []string {
	var out []string
	for _, rel := range names {
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, axDir+"/") || strings.HasPrefix(filepath.Base(rel), ".") {
			continue
		}
		if !slices.Contains(axExts, filepath.Ext(rel)) {
			out = append(out, rel+": only .go, .c and .h files may be in "+axDir)
		}
	}
	return out
}

// includeDirective matches each preprocessor directive that pulls in another file.
var (
	includeDirective = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*(include|import|include_next)\b([^\n]*)$`)
	allowedInclude   = regexp.MustCompile(`^[ \t]+(<[\w/.+-]+>|"ax_darwin\.h")[ \t]*$`)
)

// includeViolations reports each include other than #include of a system header (<...>) or of
// ax_darwin.h, so no unscanned file is compiled in.
func includeViolations(rel, code string) []string {
	var out []string
	for _, m := range includeDirective.FindAllStringSubmatch(code, -1) {
		if m[1] != "include" || !allowedInclude.MatchString(m[2]) {
			out = append(out, fmt.Sprintf("%s: %q; only #include <...> or \"ax_darwin.h\" is allowed", rel, strings.TrimSpace(m[0])))
		}
	}
	return out
}

// inAx reports whether rel is in package ax.
func inAx(rel string) bool { return filepath.ToSlash(filepath.Dir(rel)) == axDir }

// stripComments blanks out // and /* */ comments in C or Go source, keeping
// string, character and raw string literals and every newline, so offsets and
// lines still match and commented-out code is not taken for code.
func stripComments(src string) string {
	b := []byte(src)
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '"' || b[i] == '\'' || b[i] == '`':
			i = literalEnd(b, i)
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '/':
			end := strings.IndexByte(string(b[i:]), '\n')
			if end < 0 {
				end = len(b) - i
			}
			i = blank(b, i, i+end) - 1
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			end := strings.Index(string(b[i+2:]), "*/")
			stop := len(b)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			i = blank(b, i, stop) - 1
		}
	}
	return string(b)
}

// literalEnd returns the offset of the quote that closes the literal opened at
// b[start]; a backslash escapes the next byte except in a raw string.
func literalEnd(b []byte, start int) int {
	q := b[start]
	i := start + 1
	for ; i < len(b) && b[i] != q; i++ {
		if b[i] == '\\' && q != '`' {
			i++
		}
	}
	return i
}

// blank replaces b[from:to] with spaces, keeping newlines, and returns to.
func blank(b []byte, from, to int) int {
	for i := from; i < to; i++ {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
	return to
}

// cFunc is a C function definition: its name and the span of its body.
type cFunc struct {
	name       string
	start, end int
}

// cFuncs returns the function definitions in C source, found by matching braces.
func cFuncs(code string) []cFunc {
	var funcs []cFunc
	for _, m := range funcHead.FindAllStringSubmatchIndex(code, -1) {
		depth, end := 0, len(code)
		for i := m[1] - 1; i < len(code); i++ {
			switch code[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
			if depth == 0 {
				end = i
				break
			}
		}
		funcs = append(funcs, cFunc{code[m[2]:m[3]], m[1], end})
	}
	return funcs
}

// enclosing returns the name of the function whose body holds offset, or "".
func enclosing(funcs []cFunc, offset int) string {
	for _, f := range funcs {
		if offset >= f.start && offset < f.end {
			return f.name
		}
	}
	return ""
}

// callSite is one restricted call in C: the call, its constant and the
// function holding it ("" if none).
type callSite struct{ call, constant, fn string }

// callSites returns every restricted call in C code.
func callSites(code string) []callSite {
	funcs := cFuncs(code)
	var sites []callSite
	for _, r := range restrictedCalls {
		for _, m := range r.call.FindAllStringSubmatchIndex(code, -1) {
			sites = append(sites, callSite{r.fn, code[m[2]:m[3]], enclosing(funcs, m[0])})
		}
	}
	return sites
}

// homes returns where a call may use a constant, or nil if it may not at all.
func homes(call, constant string) map[string]int {
	for _, r := range restrictedCalls {
		if r.fn == call {
			return r.homes[constant]
		}
	}
	return nil
}

// boundName matches any of the bound C function names as a whole word.
var boundName = regexp.MustCompile(`\b(wa_press_row|wa_press_archived|wa_press_archived_back|wa_press_send|` +
	`wa_scroll_row|wa_set_value|wa_insert_text)\b`)

// Kinds of use of a bound name in C.
const (
	useDefinition = "definition"
	usePrototype  = "prototype"
)

// cBindingUses classifies each use of a bound name in C code: useDefinition
// (the head of its function definition), usePrototype (a declaration ending in
// a semicolon) or "other".
func cBindingUses(code string) map[string][]string {
	uses := map[string][]string{}
	defs := map[int]bool{}
	for _, m := range funcHead.FindAllStringSubmatchIndex(code, -1) {
		defs[m[2]] = true
	}
	proto := regexp.MustCompile(`^\s*\([^;{}()]*\)\s*;`)
	for _, m := range boundName.FindAllStringSubmatchIndex(code, -1) {
		name := code[m[2]:m[3]]
		line := code[strings.LastIndex(code[:m[0]], "\n")+1 : m[0]]
		kind := "other"
		switch {
		case defs[m[0]]:
			kind = useDefinition
		case strings.TrimSpace(line) == "int" && proto.MatchString(code[m[1]:]):
			kind = usePrototype
		}
		uses[name] = append(uses[name], kind)
	}
	return uses
}

// goBindingUses returns, for each bound C function, the functions of a Go
// file that name it as C.<name> ("" for a use outside any function).
func goBindingUses(src string) (map[string][]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
	if err != nil {
		return nil, err
	}
	uses := map[string][]string{}
	record := func(n ast.Node, fn string) {
		ast.Inspect(n, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "C" {
					if _, bound := goBindings[sel.Sel.Name]; bound {
						uses[sel.Sel.Name] = append(uses[sel.Sel.Name], fn)
					}
				}
			}
			return true
		})
	}
	for _, d := range f.Decls {
		switch fd, ok := d.(*ast.FuncDecl); {
		case !ok:
			record(d, "")
		case isAppMethod(fd):
			record(fd, fd.Name.Name)
		default:
			record(fd, "func "+fd.Name.Name+" (not an *App method)")
		}
	}
	return uses, nil
}

// isAppMethod reports whether fd is a method with a pointer receiver of type App.
func isAppMethod(fd *ast.FuncDecl) bool {
	if fd.Recv == nil || len(fd.Recv.List) != 1 {
		return false
	}
	star, ok := fd.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "App"
}

// The only cgo flags allowed, and the only #cgo lines a preamble may hold. Any other flag could
// link a prebuilt library (-L, -l) or force in a header (-include) the scan never reads.
var (
	allowedCFlags   = []string{"-Wall"}
	allowedLDFlags  = strings.Fields("-framework ApplicationServices -framework CoreAudio -framework CoreFoundation")
	allowedCgoLines = []string{
		"#cgo CFLAGS: " + strings.Join(allowedCFlags, " "),
		"#cgo LDFLAGS: " + strings.Join(allowedLDFlags, " "),
	}
)

// Lines a cgo preamble may hold. Anything else there is C that no C rule would see, because
// comments are blanked before the rules run.
var (
	includeLine = regexp.MustCompile(`^#include\s+(<[\w/.]+\.h>|"ax_darwin\.h")$`)
)

// preambleViolations reports each line of a cgo preamble (the comment above import "C") that is
// not a #cgo flag line or an #include of a system header or ax_darwin.h.
func preambleViolations(rel string, f *ast.File) []string {
	var out []string
	check := func(g *ast.CommentGroup) {
		if g == nil {
			return
		}
		for _, c := range g.List {
			body := strings.TrimPrefix(c.Text, "//")
			if strings.HasPrefix(c.Text, "/*") {
				body = strings.TrimSuffix(strings.TrimPrefix(c.Text, "/*"), "*/")
			}
			for _, line := range strings.Split(body, "\n") {
				line = strings.TrimSpace(line)
				if line != "" && !slices.Contains(allowedCgoLines, line) && !includeLine.MatchString(line) {
					out = append(out, fmt.Sprintf("%s: cgo preamble may hold only #cgo and #include lines, found %q", rel, line))
				}
			}
		}
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.IMPORT {
			continue
		}
		for _, spec := range gd.Specs {
			if is, ok := spec.(*ast.ImportSpec); ok && is.Path.Value == `"C"` {
				check(is.Doc)
				if !gd.Lparen.IsValid() {
					check(gd.Doc)
				}
			}
		}
	}
	return out
}

// boundMethods are the methods that call a bound C function. No code in package ax may name
// one, so one bound method cannot reach another.
var boundMethods = func() map[string]bool {
	m := map[string]bool{}
	for _, method := range goBindings {
		m[method] = true
	}
	return m
}()

// methodDeclViolations reports each method named like a bound method declared outside ax.go, so
// no wrapper can stand in for one. Test files are not scanned, so test fakes may declare them.
func methodDeclViolations(rel string, f *ast.File) []string {
	var out []string
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && boundMethods[fd.Name.Name] && rel != axGoFile {
			out = append(out, fmt.Sprintf("%s: declares method %s; only %s may", rel, fd.Name.Name, axGoFile))
		}
	}
	return out
}

// methodUseViolations reports each use of a bound method (a call or a method value) in pkg/draft/ax.
func methodUseViolations(rel string, f *ast.File) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && boundMethods[sel.Sel.Name] {
			out = append(out, fmt.Sprintf("%s: uses %s; no code in %s may call a bound method", rel, sel.Sel.Name, axDir))
		}
		return true
	})
	return out
}

// required describes each call site, definition, prototype or Go binding that
// a full set of source files (relative path to text) lacks, so deleting or
// commenting one out is noticed rather than read as a clean result.
func required(files map[string]string) []string {
	var out []string
	sites := map[callSite]int{}
	defs, protos, goCalls := map[string]int{}, map[string]int{}, map[string]int{}
	for rel, text := range files {
		code := stripComments(text)
		if rel == axGoFile {
			uses, err := goBindingUses(code)
			if err != nil {
				out = append(out, rel+": "+err.Error())
			}
			for name, fns := range uses {
				goCalls[name] += countOf(fns, goBindings[name])
			}
		}
		if !isC(rel) {
			continue
		}
		for _, s := range callSites(code) {
			sites[s]++
		}
		for name, kinds := range cBindingUses(code) {
			if rel == axCFile {
				defs[name] += countOf(kinds, useDefinition)
			}
			if rel == axHFile {
				protos[name] += countOf(kinds, usePrototype)
			}
		}
	}
	out = append(out, missingCallSites(sites)...)
	for name, method := range goBindings {
		if defs[name] != 1 || protos[name] != 1 || goCalls[name] != 1 {
			out = append(out, fmt.Sprintf("%s: want one definition in %s, one prototype in %s and one call from %s; found %d, %d, %d",
				name, axCFile, axHFile, method, defs[name], protos[name], goCalls[name]))
		}
	}
	slices.Sort(out)
	return out
}

// archivedBackReads are the only string literals archived_back_in_bar may use, in this order,
// and the two reads that must use them. Together they pin what makes a navigation-bar child the
// Archived heading or the Back button, so neither can be widened to another element (a Close
// button, say) without the scan failing.
var (
	archivedBackLiterals = []string{`CFSTR("AXHeading")`, `CFSTR("AXIdentifier")`, `CFSTR("BackButton")`}
	archivedBackReads    = []*regexp.Regexp{
		regexp.MustCompile(`attr_equals\(k, kAXRoleAttribute, CFSTR\("AXHeading"\), &it->heading\)`),
		regexp.MustCompile(`attr_equals\(k, CFSTR\("AXIdentifier"\), CFSTR\("BackButton"\), &it->back\)`),
	}
	cfstrLiteral = regexp.MustCompile(`CFSTR\("[^"]*"\)`)
)

// sendButtonPins pin how the send button is chosen, so it cannot be widened to another element:
// count_send may use only the identifier literal and must compare it once, and wa_press_send must
// require the button role and AXPress, refusing anything else, before its one press.
var sendButtonPins = []struct {
	fn       string
	literals []string
	reads    []*regexp.Regexp
}{
	{"count_send", []string{`CFSTR("AXIdentifier")`, `CFSTR("ChatBar_SendButton")`}, []*regexp.Regexp{
		regexp.MustCompile(`CFEqual\(id, CFSTR\("ChatBar_SendButton"\)\)`),
	}},
	{pressSendFn, nil, []*regexp.Regexp{
		regexp.MustCompile(`attr_equals\(button, kAXRoleAttribute, kAXButtonRole, &is_button\)`),
		regexp.MustCompile(`has_press\(button, &pressable\)`),
		// The box is read last, straight before the press.
		regexp.MustCompile(`has_press\(button, &pressable\)\) == kAXErrorSuccess &&\s*` +
			`\(rc = box_holds\(box, text, &same\)\) == WA_OK\) \{\s*if \(!same\) \{\s*rc = WA_BOX_CHANGED;\s*\} else `),
		regexp.MustCompile(`if \(!is_button \|\| !pressable\) \{\s*rc = WA_NOT_FOUND;\s*\} else \{\s*\*pressed = 1;\s*` +
			`rc = AXUIElementPerformAction\(button, kAXPressAction\);`),
	}},
}

// sendButtonViolations checks each of sendButtonPins in ax_darwin.c (code with comments blanked):
// the function must exist once, use exactly its literals, and make each read exactly once.
func sendButtonViolations(code string) []string {
	var out []string
	for _, pin := range sendButtonPins {
		var bodies []string
		for _, f := range cFuncs(code) {
			if f.name == pin.fn {
				bodies = append(bodies, code[f.start:f.end])
			}
		}
		if len(bodies) != 1 {
			out = append(out, fmt.Sprintf("%s: want one %s, found %d", axCFile, pin.fn, len(bodies)))
			continue
		}
		if got := cfstrLiteral.FindAllString(bodies[0], -1); !slices.Equal(got, pin.literals) {
			out = append(out, fmt.Sprintf("%s: %s uses %q; want exactly %q", axCFile, pin.fn, got, pin.literals))
		}
		for _, r := range pin.reads {
			if n := len(r.FindAllString(bodies[0], -1)); n != 1 {
				out = append(out, fmt.Sprintf("%s: %s has %d of %s; want 1", axCFile, pin.fn, n, r))
			}
		}
	}
	return out
}

// setValueFn is the one C function that sets a value, and insertTextFn the one that inserts text.
const (
	setValueFn   = "wa_set_value"
	insertTextFn = "wa_insert_text"
)

// boxReads holds, for each function that puts text in the message box, the read of the box it must
// make straight before its one set: wa_set_value for the text the caller names, wa_insert_text for
// an empty box.
var boxReads = map[string]*regexp.Regexp{
	setValueFn: regexp.MustCompile(`\(rc = box_holds\(el, old, &same\)\) == WA_OK\) \{\s*` +
		`rc = same \? AXUIElementSetAttributeValue\(el, kAXValueAttribute, s\) : WA_BOX_CHANGED;`),
	insertTextFn: regexp.MustCompile(`\(rc = box_holds\(el, CFSTR\(""\), &same\)\) == WA_OK\) \{\s*` +
		`rc = same \? AXUIElementSetAttributeValue\(el, kAXSelectedTextAttribute, s\) : WA_BOX_CHANGED;`),
}

// setValueViolations checks boxReads in ax_darwin.c (code with comments blanked).
func setValueViolations(code string) []string {
	var out []string
	for fn, read := range boxReads {
		n := 0
		for _, f := range cFuncs(code) {
			if f.name == fn {
				n += len(read.FindAllString(code[f.start:f.end], -1))
			}
		}
		if n != 1 {
			out = append(out, fmt.Sprintf("%s: %s reads the box straight before setting it %d times; want 1", axCFile, fn, n))
		}
	}
	return out
}

// surroundingsPins holds a hash of the body (see bodyHash) of each C function that reads what
// (*App).Surroundings returns, which is logged, and of the helpers they read attributes through. They
// read roles, identifiers, children, parents, the window list and the window's flags. None may read a
// label, a title or a value, which hold names and message text. A pattern for that missed one ordinary
// edit after another, so any edit to one of them fails until its hash is changed here: before changing
// it, check that the edit reads none of those three.
var surroundingsPins = map[string]string{
	"read_flag":        "9b24c4bfb9e8dc2f",
	"wa_window_state":  "d1dfb5a35e031119",
	"wa_box_focused":   "d4311beec13af3ff",
	"copy_utf8_attr":   "49cd6865a1a07eaa",
	"list_near":        "32ebe6c10378e8e9",
	"copy_parent":      "26b1c4c270c67b64",
	"wa_near_composer": "5f8757d9df8550a3",
	"copy_string_attr": "2b68564bb77a3ec4",
	"copy_children":    "91e9d79835f0b34f",
	"attr_equals":      "0cbdc25bd9035032",
	"prune":            "29b0652a9af3ccdf",
}

// surroundingsGoPins does the same for the Go functions in pkg/draft/ax that those reads pass through
// on the way to the log: they choose which reads are made, and withhold what does not look like an
// identifier.
var surroundingsGoPins = map[string]string{
	"Surroundings": "bff0daa3e1c3cb12",
	"nearLabel":    "422b05466cb770d1",
	"isControl":    "9a5db363d9c09a25",
}

// bodyHash is a short SHA-256 of a function's body with its comments blanked and each run of white
// space read as one space, so rewording a comment or reindenting changes nothing.
func bodyHash(body string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(body), " ")))
	return hex.EncodeToString(sum[:8])
}

// surroundingsViolations checks surroundingsPins in ax_darwin.c (code with comments blanked): each
// function must exist once, with the body whose hash is recorded.
func surroundingsViolations(code string) []string {
	bodies := map[string][]string{}
	for _, f := range cFuncs(code) {
		bodies[f.name] = append(bodies[f.name], code[f.start:f.end])
	}
	return pinViolations(surroundingsPins, bodies)
}

// surroundingsGoViolations checks surroundingsGoPins in the same way in the Go files of pkg/draft/ax,
// given with their comments blanked.
func surroundingsGoViolations(files ...string) []string {
	bodies := map[string][]string{}
	for _, code := range files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "", code, 0)
		if err != nil {
			return []string{axDir + ": " + err.Error()}
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				body := code[fset.Position(fn.Body.Pos()).Offset:fset.Position(fn.Body.End()).Offset]
				bodies[fn.Name.Name] = append(bodies[fn.Name.Name], body)
			}
		}
	}
	return pinViolations(surroundingsGoPins, bodies)
}

// axGoFiles returns the Go files of pkg/draft/ax among all, with their comments blanked.
func axGoFiles(all map[string]string) []string {
	var out []string
	for rel, text := range all {
		if inAx(rel) && strings.HasSuffix(rel, ".go") {
			out = append(out, stripComments(text))
		}
	}
	return out
}

// pinViolations reports each function in pins that does not have exactly one body, the one whose hash
// is recorded.
func pinViolations(pins map[string]string, bodies map[string][]string) []string {
	var out []string
	for name, want := range pins {
		if n := len(bodies[name]); n != 1 {
			out = append(out, fmt.Sprintf("%s: want one %s, found %d", axDir, name, n))
			continue
		}
		if got := bodyHash(bodies[name][0]); got != want {
			out = append(out, fmt.Sprintf("%s: %s has changed (hash %s, recorded %s); what it handles is logged, so check that "+
				"no label, title or value can get through, then record the new hash", axDir, name, got, want))
		}
	}
	return out
}

// archivedBackViolations checks archived_back_in_bar in ax_darwin.c (code with comments blanked):
// it must exist once, use exactly the literals in archivedBackLiterals, and make each read in
// archivedBackReads exactly once.
func archivedBackViolations(code string) []string {
	var bodies []string
	for _, f := range cFuncs(code) {
		if f.name == "archived_back_in_bar" {
			bodies = append(bodies, code[f.start:f.end])
		}
	}
	if len(bodies) != 1 {
		return []string{fmt.Sprintf("%s: want one archived_back_in_bar, found %d", axCFile, len(bodies))}
	}
	var out []string
	if got := cfstrLiteral.FindAllString(bodies[0], -1); !slices.Equal(got, archivedBackLiterals) {
		out = append(out, fmt.Sprintf("%s: archived_back_in_bar uses %q; want exactly %q", axCFile, got, archivedBackLiterals))
	}
	for _, r := range archivedBackReads {
		if n := len(r.FindAllString(bodies[0], -1)); n != 1 {
			out = append(out, fmt.Sprintf("%s: archived_back_in_bar has %d of %s; want 1", axCFile, n, r))
		}
	}
	return out
}

// missingCallSites reports each home function lacking its restricted calls.
func missingCallSites(sites map[callSite]int) []string {
	var out []string
	for _, r := range restrictedCalls {
		for constant, fns := range r.homes {
			for fn, n := range fns {
				if got := sites[callSite{r.fn, constant, fn}]; got != n {
					out = append(out, fmt.Sprintf("%s(%s): want %d call(s) in %s, found %d", r.fn, constant, n, fn, got))
				}
			}
		}
	}
	return out
}

// countOf returns how many elements of xs equal x.
func countOf(xs []string, x string) int {
	n := 0
	for _, v := range xs {
		if v == x {
			n++
		}
	}
	return n
}

// repoRoot walks up from this package to the directory holding go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, parent, dir, "go.mod not found")
		dir = parent
	}
}

// listedPackage is the part of `go list -json` output the scan checks. Dir is relative to the
// repository root for packages inside it.
type listedPackage struct {
	ImportPath        string
	Dir               string
	Standard          bool
	InRepo            bool // set by goList: Dir is inside the repository
	Module            *listedModule
	Error             *listedError
	GoFiles           []string
	CgoFiles          []string
	CFiles            []string
	CXXFiles          []string
	MFiles            []string
	HFiles            []string
	FFiles            []string
	SFiles            []string
	SwigFiles         []string
	SwigCXXFiles      []string
	SysoFiles         []string
	IgnoredGoFiles    []string
	IgnoredOtherFiles []string
	CgoCFLAGS         []string
	CgoCPPFLAGS       []string
	CgoCXXFLAGS       []string
	CgoFFLAGS         []string
	CgoLDFLAGS        []string
	CgoPkgConfig      []string
}

type listedModule struct{ Main bool }

type listedError struct{ Err string }

// goListViolations checks the Go toolchain's own view of every package a build uses. For each
// package inside the repository, whatever its module (a replace directive can point another
// module at a directory here): every file Go compiles, or leaves out only because of a build
// constraint, must be one the scan read, and its cgo flags must be exactly the allowed ones if
// it has cgo files, and none otherwise. Packages outside the standard library and this module
// must also pass dependencyViolations.
func goListViolations(pkgs []listedPackage, scanned map[string]bool) []string {
	var out []string
	ours := 0
	for i := range pkgs {
		p := &pkgs[i]
		if !p.Standard && (p.Module == nil || !p.Module.Main) {
			out = append(out, dependencyViolations(p)...)
		}
		if p.InRepo {
			ours++
			out = append(out, repoPackageViolations(p, scanned)...)
		}
	}
	if ours == 0 {
		out = append(out, "go list reported no package in the repository")
	}
	return out
}

// repoPackageViolations applies goListViolations' rules for a package inside the repository.
func repoPackageViolations(p *listedPackage, scanned map[string]bool) []string {
	var out []string
	if p.Error != nil {
		out = append(out, p.Dir+": go list: "+p.Error.Err)
	}
	for _, files := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
		p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.IgnoredGoFiles, p.IgnoredOtherFiles} {
		for _, f := range files {
			rel := filepath.ToSlash(filepath.Join(p.Dir, f))
			if !scanned[rel] && !strings.HasSuffix(rel, "_test.go") {
				out = append(out, rel+": compiled by Go but not read by the scan")
			}
		}
	}
	wantC, wantLD := []string(nil), []string(nil)
	if len(p.CgoFiles) > 0 {
		wantC, wantLD = allowedCFlags, allowedLDFlags
	}
	if !slices.Equal(p.CgoCFLAGS, wantC) || !slices.Equal(p.CgoLDFLAGS, wantLD) {
		out = append(out, fmt.Sprintf("%s: cgo CFLAGS %q and LDFLAGS %q; want %q and %q", p.Dir, p.CgoCFLAGS, p.CgoLDFLAGS, wantC, wantLD))
	}
	if len(p.CgoCPPFLAGS)+len(p.CgoCXXFLAGS)+len(p.CgoFFLAGS)+len(p.CgoPkgConfig) > 0 {
		out = append(out, p.Dir+": cgo CPPFLAGS, CXXFLAGS, FFLAGS and pkg-config must be empty")
	}
	return out
}

// asmDependencies are the packages outside the standard library and this module that may hold
// assembly, and nothing but Go and assembly. Each was reviewed when it was added; a new one
// fails the scan until it is reviewed and listed.
var asmDependencies = []string{"golang.org/x/sys/unix", "golang.org/x/sys/cpu",
	"github.com/segmentio/asm/ascii", "github.com/segmentio/asm/base64", "github.com/segmentio/asm/keyset"}

// dependencyViolations reports a package outside the standard library and this module that
// holds anything but Go: no cgo, C, C++, Objective-C or .syso file, and assembly only in
// asmDependencies. Such code is not in the repository, so the scan cannot read it.
func dependencyViolations(p *listedPackage) []string {
	var out []string
	for kind, files := range map[string][]string{"cgo": p.CgoFiles, "C": p.CFiles, "C++": p.CXXFiles,
		"Objective-C": p.MFiles, ".syso": p.SysoFiles} {
		if len(files) > 0 {
			out = append(out, fmt.Sprintf("%s (%s): dependency has %s files %q", p.ImportPath, p.Dir, kind, files))
		}
	}
	if len(p.SFiles) > 0 && !slices.Contains(asmDependencies, p.ImportPath) {
		out = append(out, fmt.Sprintf("%s (%s): dependency has assembly files %q and is not in asmDependencies",
			p.ImportPath, p.Dir, p.SFiles))
	}
	return out
}

// releaseArchs are the GOARCH values .goreleaser.yml builds for, on darwin with cgo on.
var releaseArchs = []string{"arm64", "amd64"}

// goList runs `go list -e -deps -json ./...` at root for darwin with cgo on, once for each of
// releaseArchs, and returns every package it reports, marking those whose directory is inside
// root and making their Dir relative to it. -deps includes any package of the module that
// is built only as a dependency.
func goList(t *testing.T, root string) []listedPackage {
	t.Helper()
	var pkgs []listedPackage
	for _, arch := range releaseArchs {
		pkgs = append(pkgs, goListArch(t, root, arch)...)
	}
	return pkgs
}

// goListArch runs go list for one GOARCH; see goList.
func goListArch(t *testing.T, root, arch string) []listedPackage {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-e", "-deps", "-json", "./...")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=1", "GOOS=darwin", "GOARCH="+arch)
	b, err := cmd.Output()
	require.NoError(t, err, "go list for %s", arch)
	var pkgs []listedPackage
	dec := json.NewDecoder(bytes.NewReader(b))
	for dec.More() {
		var p listedPackage
		require.NoError(t, dec.Decode(&p))
		rel, err := filepath.Rel(root, p.Dir)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			p.InRepo, p.Dir = true, filepath.ToSlash(rel)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs
}

// sourceFiles returns every non-test Go, C, C++, Objective-C, header and assembly file under root,
// relative to it. Directories whose name starts with "." (tool state and
// untracked scratch areas such as spike code) are skipped; Go cannot build them.
func sourceFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !slices.Contains(scanExts, filepath.Ext(path)) {
			return nil
		}
		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	require.NoError(t, err)
	return files
}

// violations returns a description of each forbidden use in one file's text.
// Forbidden tokens are matched in the raw text, comments included; every other
// rule reads the code with comments blanked out.
func violations(rel, text string) []string {
	var out []string
	lower := strings.ToLower(text)
	for _, tok := range forbiddenTokens {
		if strings.Contains(lower, strings.ToLower(tok)) {
			out = append(out, rel+": contains forbidden "+tok)
		}
	}
	code := stripComments(text)
	for _, r := range restrictedCalls {
		n := strings.Count(code, r.fn)
		if n == 0 {
			continue
		}
		if !inAx(rel) {
			out = append(out, rel+": "+r.fn+" outside "+axDir)
			continue
		}
		if len(r.call.FindAllString(code, -1)) != n {
			out = append(out, rel+": "+r.fn+" used other than as a direct call with a constant")
		}
	}
	if isC(rel) {
		out = append(out, cViolations(rel, code)...)
	}
	if filepath.Ext(rel) == goExt {
		out = append(out, goViolations(rel, text, code)...)
	}
	return out
}

// cViolations applies the rules for C, Objective-C and header files.
func cViolations(rel, code string) []string {
	out := callSiteViolations(rel, code)
	out = append(out, cBindingViolations(rel, code)...)
	out = append(out, includeViolations(rel, code)...)
	return append(out, preprocessorViolations(rel, code)...)
}

// callSiteViolations reports each restricted call with a constant it may not
// use, outside that constant's home functions, or beyond their count.
func callSiteViolations(rel, code string) []string {
	var out []string
	seen := map[callSite]int{}
	for _, s := range callSites(code) {
		seen[s]++
		h := homes(s.call, s.constant)
		switch {
		case h == nil:
			out = append(out, fmt.Sprintf("%s: %s with %s", rel, s.call, s.constant))
		case h[s.fn] == 0:
			out = append(out, fmt.Sprintf("%s: %s with %s in %q, which is not one of its functions", rel, s.call, s.constant, s.fn))
		case seen[s] > h[s.fn]:
			out = append(out, fmt.Sprintf("%s: %s with %s more than %d time(s) in %s", rel, s.call, s.constant, h[s.fn], s.fn))
		}
	}
	return out
}

// cBindingViolations reports each use of a bound name in C other than its one
// definition in ax_darwin.c and its one prototype in ax_darwin.h.
func cBindingViolations(rel, code string) []string {
	var out []string
	for name, kinds := range cBindingUses(code) {
		counts := map[string]int{}
		for _, k := range kinds {
			counts[k]++
			ok := counts[k] == 1 && (k == useDefinition && rel == axCFile || k == usePrototype && rel == axHFile)
			if !ok {
				out = append(out, fmt.Sprintf("%s: %s named other than at its one definition in %s and its prototype in %s",
					rel, name, axCFile, axHFile))
			}
		}
	}
	return out
}

// preprocessorViolations reports token pasting, macros that name AXUIElement,
// redefined SDK constants and a scroll constant defined as another action.
func preprocessorViolations(rel, code string) []string {
	var out []string
	if strings.Contains(code, "##") {
		out = append(out, rel+": token pasting (##)")
	}
	for _, d := range defineDirective.FindAllString(code, -1) {
		if strings.Contains(d, "AXUIElement") {
			out = append(out, rel+": a macro that names AXUIElement: "+strings.TrimSpace(d))
		}
	}
	if appleConstantDirective.MatchString(code) {
		out = append(out, rel+": defines or undefines an SDK kAX constant")
	}
	for _, m := range scrollDefine.FindAllString(code, -1) {
		if strings.TrimSpace(m) != scrollDefinition {
			out = append(out, rel+": WA_SCROLL_TO_VISIBLE_ACTION defined as other than AXScrollToVisible")
		}
	}
	return out
}

// goViolations applies the binding rule to a Go file: each bound C function is
// named only by its own method in package ax, once.
func goViolations(rel, text, code string) []string {
	uses, err := goBindingUses(code)
	if err != nil {
		return []string{rel + ": cannot parse: " + err.Error()}
	}
	var out []string
	for name, fns := range uses {
		for i, fn := range fns {
			if rel != axGoFile || fn != goBindings[name] || i > 0 {
				out = append(out, fmt.Sprintf("%s: C.%s used in %q; only the *App method %s in %s may call it, once",
					rel, name, fn, goBindings[name], axGoFile))
			}
		}
	}
	f, err := parser.ParseFile(token.NewFileSet(), "", text, parser.ParseComments)
	if err != nil {
		return append(out, rel+": cannot parse: "+err.Error())
	}
	out = append(out, preambleViolations(rel, f)...)
	out = append(out, methodDeclViolations(rel, f)...)
	if inAx(rel) {
		out = append(out, methodUseViolations(rel, f)...)
	}
	return out
}

// inFunc wraps body in a C function definition named name.
func inFunc(name, body string) string {
	return "int " + name + "(AXUIElementRef list, const char *description) {\n\t" + body + "\n}\n"
}

func TestNoForbiddenAPIs(t *testing.T) {
	root := repoRoot(t)
	files := sourceFiles(t, root)
	// Positive control on the scroll constant: it is defined, as the one action it may be.
	c, err := os.ReadFile(filepath.Join(root, "pkg", "draft", "ax", "ax_darwin.c"))
	require.NoError(t, err)
	require.True(t, strings.Contains(string(c), scrollDefinition), "pkg/draft/ax/ax_darwin.c does not define %s", scrollDefinition)
	// Positive controls on the walk: these files must be among those scanned.
	for _, want := range []string{"main.go", "pkg/draft/send.go", "pkg/draft/ax/ax.go", "pkg/draft/ax/ax_darwin.c"} {
		require.Contains(t, files, filepath.FromSlash(want), "walk missed %s", want)
	}
	var axNames []string
	require.NoError(t, filepath.WalkDir(filepath.Join(root, axDir), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			axNames = append(axNames, rel)
		}
		return err
	}))
	require.Contains(t, axNames, filepath.FromSlash(axCFile), "walk of %s missed %s", axDir, axCFile)
	bad := axFileViolations(axNames)
	all := map[string]string{}
	for _, rel := range files {
		b, err := os.ReadFile(filepath.Join(root, rel))
		require.NoError(t, err)
		all[filepath.ToSlash(rel)] = string(b)
		bad = append(bad, violations(filepath.ToSlash(rel), string(b))...)
	}
	scanned := map[string]bool{}
	for rel := range all {
		scanned[rel] = true
	}
	bad = append(bad, goListViolations(goList(t, root), scanned)...)
	bad = append(bad, archivedBackViolations(stripComments(all[axCFile]))...)
	bad = append(bad, sendButtonViolations(stripComments(all[axCFile]))...)
	bad = append(bad, setValueViolations(stripComments(all[axCFile]))...)
	bad = append(bad, surroundingsViolations(stripComments(all[axCFile]))...)
	bad = append(bad, surroundingsGoViolations(axGoFiles(all)...)...)
	require.Empty(t, bad)
	require.Empty(t, required(all))
}

// TestViolationsCatchesEachRule proves the checker can fail: each planted use is reported.
func TestViolationsCatchesEachRule(t *testing.T) {
	for _, tok := range forbiddenTokens {
		require.NotEmpty(t, violations("pkg/x/a.go", "// "+tok+"\n"), tok)
	}
	require.NotEmpty(t, violations("pkg/x/a.c", inFunc("wa_press_row", "AXUIElementPerformAction(el, kAXPressAction);")), "outside ax")
	require.NotEmpty(t, violations(axCFile, inFunc("wa_press_row", "AXUIElementPerformAction(el, kAXShowMenuAction);")),
		"other action")
	require.NotEmpty(t, violations(axCFile, inFunc("wa_press_row", "AXUIElementPerformAction(el, action);")), "variable action")
	require.NotEmpty(t, violations(axCFile, inFunc("wa_press_row", `AXUIElementPerformAction(el, CFSTR("AXPress"));`)),
		"indirect action")
	press := "rc = AXUIElementPerformAction(match, kAXPressAction);"
	scroll := "rc = AXUIElementPerformAction(match, WA_SCROLL_TO_VISIBLE_ACTION);"
	require.Empty(t, violations(axCFile, inFunc("wa_press_row", press)))
	require.Empty(t, violations(axCFile, inFunc("wa_press_archived", press)))
	require.Empty(t, violations(axCFile, inFunc("wa_scroll_row", scroll)))
	require.NotEmpty(t, violations("pkg/x/a.c", inFunc("wa_scroll_row", scroll)), "scroll outside ax")

	// Each action only where it belongs, so one cannot be swapped for the other.
	require.NotEmpty(t, violations(axCFile, inFunc("wa_scroll_row", press)), "press where the scroll belongs")
	require.NotEmpty(t, violations(axCFile, inFunc("wa_press_row", scroll)), "scroll where a press belongs")
	require.NotEmpty(t, violations(axCFile, inFunc("helper", press)), "press in another function")
	require.NotEmpty(t, violations(axCFile, inFunc("helper", scroll)), "scroll in another function")
	require.NotEmpty(t, violations(axCFile, press), "press outside any function")
	require.NotEmpty(t, violations(axCFile, inFunc("wa_press_row", press+"\n\t"+press)), "two presses in one function")
	require.NotEmpty(t, violations(axCFile, inFunc("wa_scroll_row", scroll)+inFunc("wa_scroll_row", scroll)),
		"two scroll functions")

	require.Empty(t, violations(axCFile, scrollDefinition))
	require.NotEmpty(t, violations(axCFile, `#define WA_SCROLL_TO_VISIBLE_ACTION CFSTR("AXShowMenu")`),
		"scroll constant redefined as another action")
	require.NotEmpty(t, violations(axCFile, `#define WA_SCROLL_TO_VISIBLE_ACTION kAXPickAction`),
		"scroll constant redefined as another action")
	// Apple's constants cannot be redefined either.
	for _, def := range []string{`#define kAXPressAction CFSTR("AXShowMenu")`, "#undef kAXPressAction", "#  define kAXValueAttribute x"} {
		require.NotEmpty(t, violations(axCFile, def), def)
	}

	setValue := "AXError err = AXUIElementSetAttributeValue(el, kAXValueAttribute, s);"
	require.NotEmpty(t, violations("pkg/x/a.c", setValue), "set outside ax")
	require.NotEmpty(t, violations(axCFile, "AXUIElementSetAttributeValue(el, kAXFocusedAttribute, kCFBooleanTrue);"),
		"other attribute")
	require.NotEmpty(t, violations(axCFile, "AXUIElementSetAttributeValue(app, kAXFrontmostAttribute, kCFBooleanTrue);"),
		"frontmost")
	require.NotEmpty(t, violations(axCFile, "AXUIElementSetAttributeValue(el, attr, s);"), "variable attribute")
	require.NotEmpty(t, violations(axCFile, `AXUIElementSetAttributeValue(el, CFSTR("AXValue"), s);`), "indirect attribute")
	require.Empty(t, violations(axCFile, inFunc("wa_set_value", setValue)))
	require.NotEmpty(t, violations(axCFile, setValue), "set outside any function")
}

func replaceOnce(t *testing.T, s, from, to string) string {
	t.Helper()
	require.Equal(t, 1, strings.Count(s, from), "%q", from)
	return strings.Replace(s, from, to, 1)
}
