//go:build darwin

package ax

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Flag is a true-or-false attribute as read: FlagUnknown when WhatsApp did
// not give it.
type Flag int

// The values of a Flag, matching WA_FLAG_* in ax_darwin.h.
const (
	FlagUnknown Flag = -1
	FlagNo      Flag = 0
	FlagYes     Flag = 1
)

func (f Flag) String() string {
	switch f {
	case FlagNo:
		return "no"
	case FlagYes:
		return "yes"
	}
	return "unknown"
}

// Surroundings is the state of WhatsApp's window and the elements around the
// message box. It holds roles and identifiers only, so it may be logged.
type Surroundings struct {
	PID        int  // WhatsApp's process
	Windows    int  // how many windows WhatsApp reports
	Hidden     Flag // WhatsApp is hidden
	Minimized  Flag // the window is in the Dock
	FullScreen Flag // the window fills a Space of its own
	Main       Flag // the window is WhatsApp's main window
	Focused    Flag // the window has the keyboard focus within WhatsApp
	BoxFocused Flag // the message box has the keyboard focus within WhatsApp
	// Near lists the elements around the message box, nearest first, each as
	// "<parents up> <role> <identifier>" (see nearLabel). NearCut: there were
	// more.
	Near    []string
	NearCut bool
	// Err is what stopped a read, if anything did. It holds error codes and
	// this package's own wording, never text from WhatsApp.
	Err error
}

// identifierShape is what a developer's identifier looks like: ASCII letters,
// digits and underscores, with an underscore or a capital after a lower-case
// letter somewhere, as in ChatBar_SendButton and BackButton.
var (
	identifierShape = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	identifierJoint = regexp.MustCompile(`_|[a-z][A-Z]`)
	longNumber      = regexp.MustCompile(`\d{4}`)
	roleShape       = regexp.MustCompile(`^AX[A-Za-z]{1,40}$`)
)

// controlWords are words for the parts of a message bar. An identifier made of
// nothing else, such as mic.fill, is logged though it lacks the shape above,
// because which button stands where the send button should be is what the log
// line is for. Add no word here that could be a person's name. The word for
// sending is left out because pkg/draft/forbidden_test.go allows no source to
// quote it.
var controlWords = []string{
	"arrow", "attach", "attachment", "audio", "bar", "button", "camera", "chat", "circle", "compose", "composer", "emoji", "fill",
	"icon", "input", "message", "mic", "microphone", "paperclip", "paperplane", "plus", "ptt",
	"record", "sticker", "stop", "text", "up", "view", "voice", "waveform",
}

// isControl reports whether identifier is one or more controlWords joined by
// dots, hyphens or underscores, in any case.
func isControl(identifier string) bool {
	words := strings.FieldsFunc(strings.ToLower(identifier), func(r rune) bool { return strings.ContainsRune("._-", r) })
	return len(words) > 0 && !slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(controlWords, w) })
}

// What nearLabel writes in place of an identifier it will not log, and of one
// that is missing.
const (
	withheld = "(withheld)"
	missing  = "(none)"
)

// nearLabel describes one element for the log: how many parents up from the
// message box it was found, its role and its identifier. An identifier that
// does not look like one a developer wrote is withheld, in case WhatsApp ever
// builds one from a phone number, a chat's address, text or a plain name. The
// filter goes by shape and by controlWords, so a name written like an
// identifier, or a text that is one of those words, would pass.
func nearLabel(up int, role, identifier string) string {
	switch {
	case role == "":
		role = missing
	case !roleShape.MatchString(role):
		role = withheld
	}
	switch {
	case identifier == "":
		identifier = missing
	case isControl(identifier):
	case !identifierShape.MatchString(identifier), !identifierJoint.MatchString(identifier), longNumber.MatchString(identifier):
		identifier = withheld
	}
	return fmt.Sprintf("%d %s %s", up, role, identifier)
}
