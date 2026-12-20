package draft

import "errors"

// Classes of refusal. Draft's errors keep their wording; errors.Is says which
// class one belongs to, so the queue can tell a draft that must wait from one
// that cannot be placed at all.
var (
	// ErrInUse: WhatsApp is (or may be) the frontmost app and the Mac was
	// used within the idle threshold, so the user may be using it.
	ErrInUse = errors.New("the user may be using WhatsApp")
	// ErrBoxHasText: the chat's message box, its saved draft, or the box of
	// the chat open in WhatsApp holds text, which may be the user's or an
	// earlier draft.
	ErrBoxHasText = errors.New("a message box holds text")
	// ErrBusy: another draft held the lock for too long.
	ErrBusy = errors.New("another draft is in progress")
	// ErrUnavailable: WhatsApp is not running, has no window, is not showing
	// its chat list, or this process may not use Accessibility.
	ErrUnavailable = errors.New("WhatsApp cannot be reached")
	// ErrUnverified: the message box was set (or may have been) but the
	// draft did not verify. The text may be in a message box, so the draft
	// must never be placed again.
	ErrUnverified = errors.New("the draft was set but did not verify")
	// ErrNotOurs: replacing a placed draft, the message box (or the chat's
	// saved draft) no longer holds exactly the text this server placed, so
	// it is left alone.
	ErrNotOurs = errors.New("the message box no longer holds this server's draft")
	// ErrCannotPlace: the draft cannot be placed in this chat however long it
	// waits (no such chat, a name that cannot identify it, no row to press).
	ErrCannotPlace = errors.New("the draft cannot be placed in this chat")
)

// classified is an error that also belongs to a class, without changing its
// message.
type classified struct {
	class, err error
}

func (c *classified) Error() string   { return c.err.Error() }
func (c *classified) Unwrap() []error { return []error{c.class, c.err} }

// mark puts err in class. A nil err stays nil.
func mark(class, err error) error {
	if err == nil {
		return nil
	}
	return &classified{class: class, err: err}
}
