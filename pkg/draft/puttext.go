package draft

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// textWay is how a try puts the message's text in the message box.
//
// WhatsApp shows its send button only once it notices that its box holds text,
// and it does not always notice text set through Accessibility: on some tries
// the box reads back exactly the text and no button shows. Why is not known. So
// a message whose text had to be taken back out is not put in the same way
// again: each later try uses the next way. The first is the one that has worked
// on real sends; the other two are not yet measured on real WhatsApp.
type textWay int

const (
	// wayValue sets the box's whole value (SetComposerValue).
	wayValue textWay = iota
	// wayInsert inserts the text at the box's insertion point, as an input
	// method would (InsertComposerText).
	wayInsert
	// wayLink opens the chat's link with the text in it, so WhatsApp fills its
	// own box. It comes last because it is the only one that cannot check the
	// box in the same call: see openTextLink.
	wayLink
)

// String is the way's name in log lines.
func (w textWay) String() string {
	switch w {
	case wayInsert:
		return "insert"
	case wayLink:
		return "link"
	}
	return "value"
}

// maxLinkText is the longest text, in bytes, passed in a link. Unmeasured: how
// much of a long one WhatsApp keeps, and a text cut short would be left in the
// box, as it no longer reads as this server's.
const maxLinkText = 2000

// pickWay chooses how this try puts text in chat's box, from how many tries
// had to take theirs back out, and returns the phone number wayLink needs. The
// link is for one-to-one chats, and never used with WhatsApp in front, nor when
// this try left text behind in another chat (see leaveByRow).
func (s *Sender) pickWay(ctx context.Context, chat *store.Chat, text string) (way textWay, phone string) {
	tries, leftText := 0, false
	if s.env.try != nil {
		tries, leftText = s.env.try.textTries, s.env.try.leftText
	}
	switch {
	case tries == 0:
		return wayValue, ""
	case tries < int(wayLink) || s.env.startedInFront() || leftText || len(text) > maxLinkText:
		return wayInsert, ""
	}
	phone, err := s.chats.PhoneNumber(ctx, chat.ID)
	if err != nil {
		return wayInsert, "" // a group, or a number that cannot be read
	}
	return wayLink, phone
}

// putText makes chat's message box hold exactly text, which it must read back,
// putting it there by way. When the box already holds exactly the text (left by
// an earlier try, or the user's), it is sent as it stands, and never emptied:
// this try did not put it there. Text other than that waits for this chat
// alone. Any other failure is removeOurs's result.
func (s *Sender) putText(ctx context.Context, ui UI, chat *store.Chat, text string, way textWay, phone string) (*tryText, error) {
	name := chat.Name
	if err := stillOpen(ui, name); err != nil {
		return nil, err
	}
	take := &tryText{name: name, text: text, set: true, way: way}
	switch box, err := ui.ComposerValue(); {
	case err != nil:
		return nil, uiError("read the message box", err)
	case box == text && !s.env.startedInFront():
		take.set = false
		return take, nil
	case box != "":
		return nil, boxHasText(name)
	}
	if s.env.try != nil {
		s.env.try.acted, s.env.try.put = true, true
	}
	if way == wayLink {
		return s.putByLink(ctx, ui, chat, take, phone)
	}
	put := func() error { return ui.SetComposerValue("", text) }
	if way == wayInsert {
		put = func() error { return ui.InsertComposerText(text) }
	}
	switch err := put(); {
	case errors.Is(err, ax.ErrBoxChanged):
		return nil, boxHasText(name) // typed since the read: nothing was set
	case errors.Is(err, ax.ErrNotFound), errors.Is(err, ax.ErrNoWindow):
		return nil, uiError("find the message box to set", err) // no box, so nothing was set
	case err != nil:
		logNotPut(chat.ID, way, zap.NamedError("set_error", err))
		// The set may have landed anyway.
		return nil, s.removeOurs(ctx, ui, take, false, uiError("set the message box", err))
	}
	if seen, err := s.readBack(ctx, ui, name, text); err != nil {
		logNotPut(chat.ID, way, zap.Bool("seen", seen))
		return nil, s.removeOurs(ctx, ui, take, seen, err)
	}
	return take, nil
}

// putByLink puts the text in the box by link. The caller has just read the box
// empty with the chat open. From the moment the link is opened the text may
// arrive at any time, so every failure goes through removeOurs, which never
// takes a box that reads empty for one the text stayed out of (tryText.way).
func (s *Sender) putByLink(ctx context.Context, ui UI, chat *store.Chat, take *tryText, phone string) (*tryText, error) {
	if err := s.env.OpenTextLink(phone, take.text); err != nil {
		logNotPut(chat.ID, wayLink)
		return nil, s.removeOurs(ctx, ui, take, false, fmt.Errorf("open the link that carries the text to chat %q: %w", chat.Name, err))
	}
	if seen, err := s.awaitLinkText(ctx, ui, take); err != nil {
		logNotPut(chat.ID, wayLink, zap.Bool("seen", seen))
		return nil, s.removeOurs(ctx, ui, take, seen, err)
	}
	return take, nil
}

// awaitLinkText is readBack for text a link carries. WhatsApp may redraw its
// window as it follows the link, so an element that is missing meanwhile is
// read again; and it stops if the user comes back to WhatsApp.
func (s *Sender) awaitLinkText(ctx context.Context, ui UI, take *tryText) (seen bool, err error) {
	deadline := time.Now().Add(s.env.Timeout)
	for {
		if err := s.env.mayNavigate(); err != nil {
			return seen, err
		}
		box, err := ui.ComposerValue()
		switch {
		case err == nil:
			seen = seen || strings.Contains(box, take.text)
			// The box read is not tied to a chat: confirm the link opened no other.
			if box == take.text && s.stillOpenSoon(ctx, ui, take.name) == nil {
				return true, nil
			}
		case !errors.Is(err, ax.ErrNotFound) && !errors.Is(err, ax.ErrNotRunning):
			return seen, uiError("read back the message box", err)
		}
		if !time.Now().Before(deadline) {
			return seen, fmt.Errorf("the message box in chat %q did not read back exactly the text to send", take.name)
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return seen, err
		}
	}
}

// logNotPut logs that a try could not make the box hold the text, and by which
// way. extra must hold neither the text nor a name.
func logNotPut(chatID int64, way textWay, extra ...zap.Field) {
	zap.L().Warn("message text not put in the box",
		append([]zap.Field{zap.Int64("chat_id", chatID), zap.Stringer("text_way", way)}, extra...)...)
}

// openTextLink opens the one-to-one chat for a phone number in the background
// with text in its message box. It sends nothing: WhatsApp fills its box and
// waits for its send button. Unlike the two Accessibility ways it cannot read
// the box in the same call, so text typed in the moment between the caller's
// read and WhatsApp following the link could be written over. The caller
// allows it only while WhatsApp is not in front and has not been for
// saveSettle.
func openTextLink(digits, text string) error { return openTextLinkWith(runCommand, digits, text) }

// openTextLinkWith builds the command and runs it with run. The text is
// percent-encoded, so nothing in it can add to the link. The error never holds
// what `open` printed, which repeats the link and so the text.
func openTextLinkWith(run func(name string, args ...string) ([]byte, error), digits, text string) error {
	link, err := chatLink(digits)
	if err != nil {
		return err
	}
	// QueryEscape writes a space as "+", which a link handler may keep as a plus.
	escaped := strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
	if _, err := run("/usr/bin/open", "-g", link+"&text="+escaped); err != nil {
		return errors.New("macOS could not open the link")
	}
	return nil
}
