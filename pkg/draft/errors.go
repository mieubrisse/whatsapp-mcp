package draft

import "errors"

// Classes of refusal. Send's errors keep their wording; errors.Is says which
// class one belongs to, so the queue can tell a message that must wait from
// one that cannot be sent at all, and one that may have been sent from one
// that certainly was not.
var (
	// ErrInUse: WhatsApp may be in use, so nothing is opened or sent: it was
	// in the foreground within saveSettle, came to it or left it mid-send, or
	// is there and the Mac was used too recently. Every queued message waits.
	ErrInUse = errors.New("WhatsApp is, or just was, in use")
	// ErrRowOffScreen: WhatsApp is in front, and the chat cannot be opened by
	// a row already on screen. Only that chat's messages wait.
	ErrRowOffScreen = errors.New("the chat's row is not on screen")
	// ErrMicInUse: WhatsApp is in front, and the user may be dictating or
	// recording a voice note. Always also ErrInUse: every message waits.
	ErrMicInUse = errors.New("the user may be speaking")
	// ErrBackgroundOnly: WhatsApp is in front, and this message has been
	// stopped there too often, or found no send button there. Only its chat's
	// messages wait.
	ErrBackgroundOnly = errors.New("the message waits for WhatsApp to be in the background")
	// ErrBoxHasText: a message box or saved draft holds text, which may be
	// the user's. Alone, it is text in another chat's box, and every queued
	// message waits; with ErrChatHasText, it is the target chat's own.
	ErrBoxHasText = errors.New("a message box holds text")
	// ErrChatHasText: the text is in the target chat's own message box or
	// saved draft. Only that chat's messages wait; later messages to other
	// chats may go ahead.
	ErrChatHasText = errors.New("the chat's own message box holds text")
	// ErrBusy: another send held the lock for too long.
	ErrBusy = errors.New("another send is in progress")
	// ErrUnavailable: WhatsApp is not running, has no window, is not showing
	// its chat list, or this process may not use Accessibility.
	ErrUnavailable = errors.New("WhatsApp cannot be reached")
	// ErrCannotSend: the message cannot be sent to this chat however long it
	// waits (no such chat, a name that cannot identify it, no row to press).
	ErrCannotSend = errors.New("the message cannot be sent to this chat")
	// ErrNoSendButton: WhatsApp's send button was not found as exactly one
	// pressable button, so nothing was pressed. The message is tried again,
	// up to maxSendAttempts, since the button has shown on other tries.
	ErrNoSendButton = errors.New("WhatsApp's send button was not found")
	// ErrMaybeSent: the message may have been sent, because the send button's
	// press ran and returned an error, or because the text read back in the
	// box and then left it without a press (the user may have sent it). It
	// must never be sent again.
	ErrMaybeSent = errors.New("the message may have been sent")
	// ErrTextLeft: the text was set in a message box, a later check stopped
	// the send, and the text could not be removed. It may still be there.
	ErrTextLeft = errors.New("the text may still be in a message box")
	// errRemoved: a check stopped the send before the press, and no text this
	// try put in the box is left there: it was emptied again, it never landed,
	// or the try found the text already in the box and left it as it was.
	errRemoved = errors.New("the text was removed from the message box")
	// errTitleUnread: the open chat's title was missing, blank or unreadable,
	// so which chat is open is not known.
	errTitleUnread = errors.New("the open chat's title could not be read")
	// errLeftBox: the text read back in the box and then left it without a
	// press by the server, so the user may have sent it. Always also
	// ErrMaybeSent.
	errLeftBox = errors.New("the text left the message box without a press")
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
