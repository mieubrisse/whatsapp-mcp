package draft

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// Sending while WhatsApp is the frontmost app.
//
// The user may be reading a chat, and may start typing at any moment. So a
// send that starts with WhatsApp in front goes by stricter rules than one in
// the background:
//
//   - The message box of the open chat must be there and be empty. Any text in
//     it, the message's own included, makes every message wait.
//   - There must have been no keyboard or mouse input for frontQuiet before the
//     send began (saveSettle, to open another chat), and none since it began.
//   - Another chat is opened only by a row already on screen, never by link,
//     which erases a saved draft, and never by scrolling the list or opening
//     the Archived chats under the user. Afterwards the chat the user was
//     reading is opened again, unless the box holds text by then.
//   - A key typed once the text is in the box is kept: the message's text is
//     taken out from around it, and nothing is sent (takeOutOurs).
//
// A send that starts in the background keeps the background's rules, and stops
// if WhatsApp comes to the front.

const (
	// frontQuiet is how long the Mac must have had no keyboard or mouse input
	// before a message is sent in the chat open in front of the user: a pause,
	// so a send does not land as they begin to type.
	frontQuiet = 3 * time.Second
	// frontButtonWait bounds the wait for the send button in front, where the
	// text sits in a box the user may type in. In the sends timed so far the
	// button was there about 0.07 s after the text.
	frontButtonWait = time.Second
	// typingPause is the gap in input waited for before the message's text is
	// taken out from around the user's, and before going back to their chat.
	typingPause = 500 * time.Millisecond
	// typingPausePatience is how long going back waits for that gap. After it,
	// an empty box is enough: input that leaves no text is the mouse.
	typingPausePatience = 2 * time.Second
)

// sendTry is what one call of Send remembers about how it began. The first
// check of the frontmost app decides it (see mayNavigate).
type sendTry struct {
	decided bool
	inFront bool      // WhatsApp was the frontmost app when the send began
	start   time.Time // when that was
}

// startedInFront reports whether this send began with WhatsApp in front.
func (e *Env) startedInFront() bool { return e.try != nil && e.try.inFront }

// noInputFor refuses unless the Mac had no keyboard or mouse input for the
// time quiet before this send began, and has had none since.
func (e *Env) noInputFor(quiet time.Duration) error {
	idle, err := e.IdleSeconds()
	if err != nil {
		return mark(ErrInUse, fmt.Errorf("WhatsApp is the frontmost app and the Mac's idle time cannot be read (%w)", err))
	}
	// Taking the time after the read puts the last input a moment later than
	// it was, so this errs towards waiting.
	lastInput := time.Now().Add(-time.Duration(idle * float64(time.Second)))
	switch {
	case lastInput.After(e.try.start):
		return mark(ErrInUse, errors.New("the Mac was used while sending with WhatsApp in front, so the send stopped"))
	case lastInput.After(e.try.start.Add(-quiet)):
		return mark(ErrInUse, fmt.Errorf("WhatsApp is the frontmost app and the Mac was used %.0f s ago; in front, nothing is "+
			"sent until it has not been used for %s", idle, quiet))
	}
	return nil
}

// inputPaused reports whether there has been no input for typingPause.
func (e *Env) inputPaused() bool {
	idle, err := e.IdleSeconds()
	return err == nil && time.Duration(idle*float64(time.Second)) >= typingPause
}

// checkFrontBox refuses unless the open chat's message box is there and empty.
// With no chat open there is no box, and nothing to lose. A chat open without
// a message box may be one the user is recording a voice note in.
func checkFrontBox(ui UI) error {
	box, err := ui.ComposerValue()
	switch {
	case errors.Is(err, ax.ErrNotFound):
		if _, terr := ui.ChatTitle(); errors.Is(terr, ax.ErrNotFound) {
			return nil
		}
		return mark(ErrInUse, errors.New("WhatsApp is the frontmost app and the open chat shows no message box (a voice note "+
			"may be being recorded), so nothing is sent"))
	case err != nil:
		return uiError("read the open chat's message box", err)
	case box != "":
		return mark(ErrBoxHasText, errors.New("WhatsApp is the frontmost app and the message box of the open chat has text; it "+
			"was left as is, and every message waits until the user sends or clears it"))
	}
	return nil
}

// openInFront opens the message's chat for a send that began with WhatsApp in
// front, unless it is already open. It returns the title of the chat to go
// back to, "" if none was left. A title returned with an error means the
// switch may have happened anyway.
func (s *Sender) openInFront(ui UI, chat *store.Chat) (back string, err error) {
	title, err := ui.ChatTitle()
	switch {
	case err == nil && normalize(title) == normalize(chat.Name):
		return "", nil
	case errors.Is(err, ax.ErrNotFound): // no chat is open
	case err != nil:
		return "", uiError("read the open chat's title", err)
	default:
		back = title
	}
	row, err := frontRow(ui, chat.Name)
	if err != nil {
		return "", err
	}
	if back != "" {
		// Without its row there would be no way back to the user's chat.
		if _, err := frontRow(ui, back); err != nil {
			return "", err
		}
	}
	// WhatsApp may save the text the user left in a chat some time after they
	// leave it. In front there is no moment of leaving to count from, so the
	// last input stands in for it.
	if err := s.env.mayNavigate(); err != nil {
		return "", err
	}
	if err := s.env.noInputFor(s.env.saveSettle()); err != nil {
		return "", err
	}
	if err := checkFrontBox(ui); err != nil {
		return "", err
	}
	if err := ui.PressChatRow(row); err != nil {
		if errors.Is(err, ax.ErrNotFound) || errors.Is(err, ax.ErrAmbiguous) {
			return "", offScreen() // nothing was pressed
		}
		return back, uiError("open the chat", err)
	}
	return back, nil
}

// frontRow returns the one row on screen named name, or an error that has only
// this chat's messages wait.
func frontRow(ui UI, name string) (string, error) {
	rows, err := ui.VisibleChatRows()
	if err != nil {
		return "", uiError("read the chat list", err)
	}
	if row, err := matchRow(rows, name); err == nil && row != "" {
		return row, nil
	}
	return "", offScreen()
}

func offScreen() error {
	return mark(ErrRowOffScreen, errors.New("WhatsApp is the frontmost app, and the message's chat or the one the user is reading "+
		"is not on screen, as one row, in the chat list, which is not scrolled under them"))
}

// goBack opens the chat the user was reading again, after a send that switched
// away from it, however that send ended. It does so only while the message's
// chat is still the open one and its box reads empty: text there is the
// user's, or a message WhatsApp has not taken yet, and stays in front of them.
// It is best effort, and logs how it went.
func (s *Sender) goBack(ctx context.Context, ui UI, chat *store.Chat, back string) {
	ctx = context.WithoutCancel(ctx) // a stopping server still goes back
	start := time.Now()
	result := "timed out"
	for pressed := false; time.Since(start) < s.env.Timeout; _ = sleep(ctx, s.env.PollEvery) {
		title, err := ui.ChatTitle()
		if err != nil {
			continue // the window is being redrawn
		}
		if normalize(title) == normalize(back) {
			zap.L().Info("the chat the user was reading is open again", zap.Int64("chat_id", chat.ID),
				zap.Bool("pressed", pressed), zap.Duration("after", time.Since(start)))
			return
		}
		if normalize(title) != normalize(chat.Name) {
			result = "the user opened another chat"
			break
		}
		if pressed {
			continue
		}
		row, err := frontRow(ui, back)
		if err != nil {
			result = "its row is not on screen"
			continue
		}
		if !s.env.inputPaused() && time.Since(start) < min(typingPausePatience, s.env.Timeout/2) {
			continue
		}
		// The box is read last, straight before the press.
		if box, err := ui.ComposerValue(); err != nil || box != "" {
			result = "the message box is not empty"
			continue
		}
		pressed = ui.PressChatRow(row) == nil
		result = "the press did not open it"
	}
	zap.L().Warn("did not go back to the chat the user was reading", zap.Int64("chat_id", chat.ID), zap.String("why", result))
}

// withoutOurs returns box with ours taken off its start or its end, and
// whether that leaves only one answer. Text typed inside ours, or an ours that
// is no longer there whole, has none.
func withoutOurs(box, ours string) (string, bool) {
	after, atStart := strings.CutPrefix(box, ours)
	before, atEnd := strings.CutSuffix(box, ours)
	switch {
	case atStart && atEnd:
		return after, after == before
	case atStart:
		return after, true
	}
	return before, atEnd
}

// takeOutOurs takes the message's text out of a box the user has typed in
// since it was set, leaving what they typed, and reports whether it did. It
// waits for a pause in their typing, and each set goes ahead only if the box
// still holds what was just read (ax.ErrBoxChanged), so a key that lands in
// between is not written over.
func (s *Sender) takeOutOurs(ctx context.Context, ui UI, name, ours string) (done, emptied bool) {
	for deadline := time.Now().Add(s.env.Timeout); time.Now().Before(deadline); _ = sleep(ctx, s.env.PollEvery) {
		if stillOpen(ui, name) != nil {
			return false, false
		}
		box, err := ui.ComposerValue()
		if err != nil {
			return false, false
		}
		if box == "" {
			return false, true
		}
		theirs, ok := withoutOurs(box, ours)
		if !ok {
			return false, false
		}
		if !s.env.inputPaused() {
			continue
		}
		switch err := ui.SetComposerValue(box, theirs); {
		case errors.Is(err, ax.ErrBoxChanged):
			continue
		case err != nil:
			return false, false
		}
		return s.tookOut(ctx, ui, name, ours, theirs), false
	}
	return false, false
}

// tookOut waits for the box to read back as the user's text alone, or, as
// they may type on meanwhile, as text the message's is no longer part of.
func (s *Sender) tookOut(ctx context.Context, ui UI, name, ours, theirs string) bool {
	for deadline := time.Now().Add(s.env.Timeout); time.Now().Before(deadline); _ = sleep(ctx, s.env.PollEvery) {
		if box, err := ui.ComposerValue(); err == nil && (box == theirs || !strings.Contains(box, ours)) {
			return stillOpen(ui, name) == nil
		}
	}
	return false
}
