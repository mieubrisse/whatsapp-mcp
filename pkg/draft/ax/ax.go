//go:build darwin

// Package ax reads and drives the WhatsApp desktop app through the native
// macOS Accessibility API (cgo). It is the low-level layer under the drafting
// procedure: it finds elements by AXIdentifier, reads and sets attributes, and
// presses elements. The only actions it ever performs are AXPress (on a chat
// row, the Archived entry, the Archived list's Back button and the send
// button) and, on a chat-list row, AXScrollToVisible; it never synthesizes
// input and never brings an app forward. Safety checks (which chat is open,
// whether the message box holds exactly the text to send) belong to the caller.
//
// Every function is safe to call from any goroutine: the Accessibility
// and process APIs used are not tied to a thread, so no
// runtime.LockOSThread is needed. AppKit is deliberately not used: its view of
// running and frontmost apps is refreshed only by the main run loop, which a
// Go process never runs, so it goes stale; the active app is read from
// lsappinfo instead (FrontmostBundleID).
package ax

/*
#cgo CFLAGS: -Wall
#cgo LDFLAGS: -framework ApplicationServices -framework CoreAudio -framework CoreFoundation
#include <stdlib.h>
#include "ax_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"unsafe"
)

// MicInUse reports whether any app is recording from a microphone now: the
// user may be dictating, which is no keyboard or mouse input. It fails before
// macOS 14.2, which does not say.
func MicInUse() (bool, error) {
	var inUse C.bool
	if rc := C.wa_mic_in_use(&inUse); rc != C.WA_OK {
		return false, fmt.Errorf("ax: read whether a microphone is in use: CoreAudio error %d", int(rc))
	}
	return bool(inUse), nil
}

// BundleID is the WhatsApp desktop app's bundle identifier.
const BundleID = "net.whatsapp.WhatsApp"

// AXIdentifiers of the elements this package uses (measured, see the design spec).
const (
	idHeader   = "NavigationBar_HeaderViewButton"
	idComposer = "ChatBar_ComposerTextView"
	idChatList = "ChatListView_TableView"
	// idArchivedList is the list of archived chats, shown in place of the
	// chat list after the Archived entry is pressed (measured).
	idArchivedList = "WAArchivedChatsViewController"
)

// messagingTimeout bounds each Accessibility call, in seconds. OpenApp sets it
// as the process-wide default (on the system-wide element), because a timeout
// set on one element covers only that element, not the windows and children
// found from it. A lookup stops at the first call that times out or finds the
// app gone and returns that error, so a hung WhatsApp costs about one timeout
// per lookup rather than one per element.
const messagingTimeout = 3.0

// Sentinel errors.
var (
	ErrNotRunning = errors.New("ax: WhatsApp is not running")
	ErrNotTrusted = errors.New("ax: this process is not trusted for Accessibility")
	ErrNoWindow   = errors.New("ax: WhatsApp has no window")
	ErrNotFound   = errors.New("ax: element not found")
	// ErrAmbiguous means more than one element matches where exactly one must:
	// two visible chat rows with the requested name, or two send buttons.
	ErrAmbiguous = errors.New("ax: more than one element matches")
	// ErrBoxChanged means the message box, read just before it was to be set
	// or the send button pressed, no longer held what the caller said it did.
	// Nothing was set or pressed.
	ErrBoxChanged = errors.New("ax: the message box changed")
	// ErrPressUncertain means the send button's press action was performed
	// and returned an error: the message may or may not have been sent. Every
	// other error from PressSend means nothing was pressed.
	ErrPressUncertain = errors.New("ax: the send button press returned an error, so it may have been pressed")
)

// AXError is an Accessibility API error code (AXError) with no sentinel of its own.
type AXError int

func (e AXError) Error() string { return fmt.Sprintf("ax: accessibility error %d", int(e)) }

// toError maps a status from the C side to a Go error.
func toError(rc C.int) error {
	switch rc {
	case C.WA_OK:
		return nil
	case C.WA_NO_WINDOW:
		return ErrNoWindow
	case C.WA_NOT_FOUND:
		return ErrNotFound
	case C.WA_AMBIGUOUS:
		return ErrAmbiguous
	case C.WA_BAD_TYPE:
		return errors.New("ax: attribute is not a string")
	case C.WA_BAD_TEXT:
		return errors.New("ax: text is not valid UTF-8")
	case C.WA_BOX_CHANGED:
		return ErrBoxChanged
	case C.WA_NO_MEMORY:
		return errors.New("ax: out of memory")
	case C.kAXErrorAPIDisabled:
		return ErrNotTrusted
	case C.kAXErrorInvalidUIElement:
		// The app (and so every element from it) has gone away. A timeout
		// (kAXErrorCannotComplete) stays a plain AXError: a busy app is not a
		// quit one.
		return fmt.Errorf("%w: %w", ErrNotRunning, AXError(rc))
	default:
		return AXError(rc)
	}
}

// Trusted reports whether this process may use the Accessibility API
// (AXIsProcessTrusted).
func Trusted() bool { return C.wa_trusted() != 0 }

// App is a handle on the running WhatsApp app. Its methods may be called from
// any goroutine, but Close must not run concurrently with them.
type App struct {
	ref C.AXUIElementRef
	pid C.pid_t
}

// Running reports whether the WhatsApp app is running. It needs no
// Accessibility permission. The helper processes WhatsApp leaves behind when it
// quits do not count, as each belongs to a bundle of its own. If the process
// list cannot be read, it reports false.
func Running() bool {
	cs := C.CString(BundleID)
	defer C.free(unsafe.Pointer(cs))
	return C.wa_pid_for_bundle(cs) > 0
}

// OpenApp returns a handle on the running WhatsApp app, or ErrNotRunning or
// ErrNotTrusted. The process is looked up afresh from the kernel's process
// list on every call, so a relaunched WhatsApp is found. It also sets the
// process-wide Accessibility messaging timeout to 3 s (see messagingTimeout).
func OpenApp() (*App, error) {
	if !Trusted() {
		return nil, ErrNotTrusted
	}
	cs := C.CString(BundleID)
	defer C.free(unsafe.Pointer(cs))
	pid := C.wa_pid_for_bundle(cs)
	if pid <= 0 {
		return nil, ErrNotRunning
	}
	ref := C.wa_create_app(pid, messagingTimeout)
	if ref == 0 {
		return nil, ErrNotRunning
	}
	return &App{ref: ref, pid: pid}, nil
}

// Close releases the handle. It is safe to call more than once.
func (a *App) Close() {
	if a.ref != 0 {
		C.wa_release(a.ref)
		a.ref = 0
	}
}

// HasWindow reports whether WhatsApp has at least one window open.
func (a *App) HasWindow() bool {
	w, err := a.window()
	if err != nil {
		return false
	}
	C.wa_release(w)
	return true
}

// window returns an owned reference to WhatsApp's first window.
func (a *App) window() (C.AXUIElementRef, error) {
	if a.ref == 0 {
		return 0, ErrNotRunning
	}
	var w C.AXUIElementRef
	if err := toError(C.wa_first_window(a.ref, &w)); err != nil { //nolint:gocritic // cgo pointer-check false positive
		return 0, err
	}
	return w, nil
}

// find returns an owned reference to the element with the given AXIdentifier,
// searching depth-first from the first window with the message list, buttons
// and the chat list pruned (a target that is itself a button is still found).
func (a *App) find(identifier string) (C.AXUIElementRef, error) {
	w, err := a.window()
	if err != nil {
		return 0, err
	}
	defer C.wa_release(w)
	cs := C.CString(identifier)
	defer C.free(unsafe.Pointer(cs))
	var el C.AXUIElementRef
	if err := toError(C.wa_find(w, cs, &el)); err != nil { //nolint:gocritic // cgo pointer-check false positive
		if errors.Is(err, ErrNotFound) {
			return 0, fmt.Errorf("%w: %s", ErrNotFound, identifier)
		}
		return 0, err
	}
	return el, nil
}

// readString finds the element and returns one of its string attributes. A
// missing value reads as "".
func (a *App) readString(identifier, attribute string) (string, error) {
	el, err := a.find(identifier)
	if err != nil {
		return "", err
	}
	defer C.wa_release(el)
	ca := C.CString(attribute)
	defer C.free(unsafe.Pointer(ca))
	var out *C.char
	if err := toError(C.wa_copy_string(el, ca, &out)); err != nil { //nolint:gocritic // cgo pointer-check false positive
		return "", err
	}
	defer C.free(unsafe.Pointer(out))
	return C.GoString(out), nil
}

// ChatTitle returns the open chat's name: the AXDescription of the chat
// header button, as-is (it may contain U+200E).
func (a *App) ChatTitle() (string, error) {
	return a.readString(idHeader, "AXDescription")
}

// ComposerValue returns the message box's current text (AXValue).
func (a *App) ComposerValue() (string, error) {
	return a.readString(idComposer, "AXValue")
}

// SetComposerValue sets the message box's text (AXValue), provided the box,
// read straight before, still holds exactly was; otherwise it returns
// ErrBoxChanged and sets nothing. It does not verify the result; read it back
// with ComposerValue.
func (a *App) SetComposerValue(was, text string) error {
	el, err := a.find(idComposer)
	if err != nil {
		return err
	}
	defer C.wa_release(el)
	cw := C.CString(was)
	defer C.free(unsafe.Pointer(cw))
	// C.CString copies all len(text) bytes (an embedded NUL included) and the
	// explicit length makes the C side use exactly those bytes.
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	return toError(C.wa_set_value(el, cw, C.long(len(was)), cs, C.long(len(text))))
}

// InsertComposerText inserts text at the message box's insertion point, but
// only if the box is empty; otherwise it inserts nothing and returns
// ErrBoxChanged. The caller must read the box back.
func (a *App) InsertComposerText(text string) error {
	el, err := a.find(idComposer)
	if err != nil {
		return err
	}
	defer C.wa_release(el)
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	return toError(C.wa_insert_text(el, cs, C.long(len(text))))
}

// chatList returns an owned reference to the list of chats showing: the main
// chat list, or the archived chats when they are showing instead.
func (a *App) chatList() (C.AXUIElementRef, error) {
	list, err := a.find(idChatList)
	if errors.Is(err, ErrNotFound) {
		return a.find(idArchivedList)
	}
	return list, err
}

// VisibleChatRows returns the AXDescription of each chat row the list of chats
// showing (see chatList) currently exposes (only on-screen rows), as-is, in
// list order. The archive cell is not a chat and is left out.
func (a *App) VisibleChatRows() ([]string, error) {
	list, err := a.chatList()
	if err != nil {
		return nil, err
	}
	defer C.wa_release(list)
	var strs **C.char
	var n C.long
	if err := toError(C.wa_row_descriptions(list, &strs, &n)); err != nil { //nolint:gocritic // cgo pointer-check false positive
		return nil, err
	}
	defer C.wa_free_strings(strs, n)
	rows := make([]string, 0, int(n))
	for _, p := range unsafe.Slice(strs, int(n)) {
		rows = append(rows, C.GoString(p))
	}
	return rows, nil
}

// PressChatRow presses the visible chat row whose AXDescription equals name
// exactly (pass a value returned by VisibleChatRows), in the list of chats
// showing. It returns ErrNotFound if no visible row matches and ErrAmbiguous
// if more than one does.
func (a *App) PressChatRow(name string) error {
	list, err := a.chatList()
	if err != nil {
		return err
	}
	defer C.wa_release(list)
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	err = toError(C.wa_press_row(list, cs))
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("%w: chat row %q", ErrNotFound, name)
	}
	return err
}

// ScrollRowIntoView asks WhatsApp to scroll the visible chat row whose
// AXDescription equals name exactly, in the list of chats showing (see
// chatList), fully into view (AXScrollToVisible). It
// opens nothing. Asked of a row partly cut off at an edge of the list, it is
// expected to move the list on by about one row (unmeasured), which brings
// the next row into view.
// It returns ErrNotFound if no visible row matches; if more than one does, the
// first is used.
func (a *App) ScrollRowIntoView(name string) error {
	list, err := a.chatList()
	if err != nil {
		return err
	}
	defer C.wa_release(list)
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	if err := toError(C.wa_scroll_row(list, cs)); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: chat row %q", ErrNotFound, name)
		}
		return err
	}
	return nil
}

// PressArchived presses the pressable element labeled "Archived" inside the
// chat list's archive cell, opening the archived chats. It returns ErrNotFound
// if the cell is not visible.
func (a *App) PressArchived() error {
	list, err := a.find(idChatList)
	if err != nil {
		return err
	}
	defer C.wa_release(list)
	if err := toError(C.wa_press_archived(list)); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: archived entry", ErrNotFound)
		}
		return err
	}
	return nil
}

// PressArchivedBack presses the Back button of the archived chats, returning
// to the main chat list. It presses a button only if it has the identifier
// BackButton, offers AXPress, and sits in a navigation bar whose heading is
// "Archived", so no other Back button is pressed. It returns ErrNotFound if
// there is no such button (for example, the archived chats are not showing).
func (a *App) PressArchivedBack() error {
	w, err := a.window()
	if err != nil {
		return err
	}
	defer C.wa_release(w)
	if err := toError(C.wa_press_archived_back(w)); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: archived back button", ErrNotFound)
		}
		return err
	}
	return nil
}

// barItem is what is read from one child of a navigation bar to find the
// archived chats' Back button.
type barItem struct{ heading, labeled, back, pressable bool }

// pickArchivedBack applies the rule PressArchivedBack uses to choose a Back
// button (see wa_pick_archived_back), returning its index or -1. It exists so
// tests can check the rule without WhatsApp.
func pickArchivedBack(items []barItem) int {
	if len(items) == 0 {
		return int(C.wa_pick_archived_back(nil, 0))
	}
	cs := make([]C.wa_bar_item, len(items))
	for i, it := range items {
		cs[i] = C.wa_bar_item{heading: C.bool(it.heading), labeled: C.bool(it.labeled), back: C.bool(it.back), pressable: C.bool(it.pressable)}
	}
	return int(C.wa_pick_archived_back(&cs[0], C.long(len(cs))))
}

// PressSend presses WhatsApp's send button (see wa_press_send): the one
// element in the window whose identifier is ChatBar_SendButton, provided it is
// a button that offers AXPress. Unverified: the identifier comes from a
// third-party project, not from a measurement of WhatsApp, so a live probe
// must confirm it (docs/safety.md). It returns ErrNotFound if there is no such
// button, ErrAmbiguous if there are two, and ErrBoxChanged if the message box,
// read straight before the press, does not hold exactly text; each time it
// presses nothing. An
// error wrapping ErrPressUncertain means the press was performed and failed,
// so the message may have been sent; any other error means it was not pressed.
//
// The caller must first confirm the open chat and that the message box holds
// exactly the text to send.
func (a *App) PressSend(text string) error {
	box, err := a.find(idComposer)
	if err != nil {
		return fmt.Errorf("find the message box: %w", noBox(err))
	}
	defer C.wa_release(box)
	w, err := a.window()
	if err != nil {
		return err
	}
	defer C.wa_release(w)
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	var pressed C.int
	err = toError(C.wa_press_send(w, box, cs, C.long(len(text)), &pressed))
	switch {
	case err == nil:
		return nil
	case pressed != 0:
		return fmt.Errorf("%w: %w", ErrPressUncertain, err)
	case errors.Is(err, ErrNotFound):
		return fmt.Errorf("%w: send button", ErrNotFound)
	}
	return err
}

// noBox turns a message box that is not there into ErrBoxChanged, so it is not
// taken for a missing send button.
func noBox(err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrBoxChanged
	}
	return err
}
