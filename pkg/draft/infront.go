package draft

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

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
//     the Archived chats under the user. Afterwards the chat the user was reading
//     is opened again, unless the box holds text by then.
//   - Nothing is done while an app is recording from a microphone, as the user
//     may be dictating, or recording a voice note.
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
	// typingPausePatience is how long either waits for that gap. After it, the
	// text is taken out without one, as each set still goes ahead only if the
	// box holds what was just read; and an empty box is enough to go back, as
	// input that leaves no text is the mouse.
	typingPausePatience = 2 * time.Second
)

// sendTry is what one call of Send remembers about how it began. The first
// check of the frontmost app decides it (see mayNavigate).
type sendTry struct {
	decided bool
	inFront bool      // WhatsApp was the frontmost app when the send began
	start   time.Time // when that was
	acted   bool      // it has pressed a row or set the box in front of the user
	put     bool      // it has put the message's text in a box, or tried to
	// textTries is how many earlier tries of the message had to take its text
	// back out of the box, which decides how this one puts it in (pickWay).
	textTries int
	leftText  bool // this try left the user's text behind in another chat's box
	// backgroundOnly keeps this send to the background's rules (Queue sets it
	// for a message the user has interrupted in front too often).
	backgroundOnly bool
}

// startedInFront reports whether this send began with WhatsApp in front.
func (e *Env) startedInFront() bool { return e.try != nil && e.try.inFront }

// userPaused refuses unless the user, with WhatsApp in front of them, is
// neither typing nor clicking, nor may be speaking.
func (e *Env) userPaused() error {
	if err := e.noInputFor(e.frontQuiet()); err != nil {
		return err
	}
	return e.notSpeaking()
}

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

// inputSinceStart reports whether the Mac had input since this send began, or
// may have had: an idle time that cannot be read counts as input.
func (e *Env) inputSinceStart() bool {
	idle, err := e.IdleSeconds()
	return err != nil || time.Now().Add(-time.Duration(idle*float64(time.Second))).After(e.try.start)
}

// userMayHaveSent reports whether the user may have pressed Return in WhatsApp
// since this send began: in front, on any input; in the background, once
// WhatsApp has been, or may have been, the frontmost app.
func (e *Env) userMayHaveSent() bool {
	if e.startedInFront() {
		return e.inputSinceStart()
	}
	if e.inFront() != "" || e.front == nil || e.try == nil {
		return true
	}
	away, seen := e.front.awayFor()
	return seen && away <= time.Since(e.try.start)
}

// interrupted puts err, which ended a send in front, in class ErrInUse when
// the user was at the Mac meanwhile: whatever failed (the chat they switched
// away from, say) may have failed for that, so the message waits. An err that
// says the text may be sent or left in a box keeps its own class alone.
func (e *Env) interrupted(err error) error {
	if err == nil || !e.startedInFront() || waits(err) || errors.Is(err, ErrMaybeSent) || errors.Is(err, ErrTextLeft) || !e.inputSinceStart() {
		return err
	}
	return mark(ErrInUse, err)
}

// stoppedByUser reports whether err ended this send because the user was at
// the Mac, after it had changed something in front of them.
func (t *sendTry) stoppedByUser(err error) bool {
	return t.inFront && t.acted && errors.Is(err, ErrInUse)
}

// notSpeaking refuses while an app records from a microphone. Dictated words
// land in whichever chat is open when the user stops speaking, with no key
// pressed until then. And while a voice note is recorded, the open chat's box
// may still read empty, and its send button may be the one that sends the note.
func (e *Env) notSpeaking() error {
	inUse, err := e.MicInUse()
	switch {
	case err != nil:
		return speaking(fmt.Errorf("WhatsApp is the frontmost app and whether an app is using the microphone cannot be read (%w)", err))
	case inUse:
		return speaking(errors.New("WhatsApp is the frontmost app and an app is using the microphone, so the user may be " +
			"dictating or recording a voice note; nothing is sent until it stops"))
	}
	return nil
}

func speaking(err error) error { return mark(ErrInUse, mark(ErrMicInUse, err)) }

// inputPaused reports whether there has been no input for typingPause.
func (e *Env) inputPaused() bool {
	idle, err := e.IdleSeconds()
	return err == nil && time.Duration(idle*float64(time.Second)) >= typingPause
}

// pausePatience is typingPausePatience, or less when Timeout is short.
func (e *Env) pausePatience() time.Duration { return min(typingPausePatience, e.Timeout/2) }

// checkFrontBox refuses unless the open chat's message box is there and empty.
// With no chat open there is no box, and nothing to lose. A chat open without
// a message box may be one the user is recording a voice note in, or one they
// cannot write to, such as a group they have left: every message waits.
func checkFrontBox(ui UI) error {
	box, err := ui.ComposerValue()
	switch {
	case errors.Is(err, ax.ErrNotFound):
		if _, terr := ui.ChatTitle(); errors.Is(terr, ax.ErrNotFound) {
			return nil
		}
		return mark(ErrUnavailable, errors.New("WhatsApp is the frontmost app and the open chat shows no message box (a voice note "+
			"may be being recorded, or it is a chat nobody can write to); every message waits until the user opens another chat or "+
			"leaves WhatsApp"))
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
func (s *Sender) openInFront(ctx context.Context, ui UI, chat *store.Chat) (back string, err error) {
	title, err := frontTitle(ui)
	if err != nil || normalize(title) == normalize(chat.Name) {
		return "", err
	}
	back = title
	row, err := frontRow(ui, chat.Name)
	if err != nil {
		return "", err
	}
	if back != "" {
		// Without its row there would be no way back to the user's chat.
		if err := s.wayBack(ctx, ui, back); err != nil {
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
	s.env.try.acted = true
	if err := ui.PressChatRow(row); err != nil {
		if errors.Is(err, ax.ErrNotFound) || errors.Is(err, ax.ErrAmbiguous) {
			return "", offScreen() // nothing was pressed
		}
		return back, uiError("open the chat", err)
	}
	return back, nil
}

// frontTitle returns the title of the chat open in front of the user, "" if no
// chat is open. A title missed as WhatsApp redraws its window is an error:
// taken for no chat, it would leave the user in the message's chat with no way
// back to theirs.
func frontTitle(ui UI) (string, error) {
	title, err := ui.ChatTitle()
	switch {
	case errors.Is(err, ax.ErrNotFound):
		// With no chat open there is no message box either.
		if _, err := ui.ComposerValue(); !errors.Is(err, ax.ErrNotFound) {
			return "", noTitle()
		}
		return "", nil
	case err != nil:
		return "", uiError("read the open chat's title", err)
	case normalize(title) == "":
		return "", noTitle()
	}
	return title, nil
}

func noTitle() error {
	return mark(ErrUnavailable, errors.New("WhatsApp is the frontmost app and the open chat's title cannot be read"))
}

// wayBack refuses unless the open chat, titled title, can be opened again by a
// row on screen. WhatsApp shows the open chat's row twice, as two elements
// with one frame, so the number of rows says nothing about whether two chats
// share the name; the list of chats does. Once another chat is open, its row
// shows once, and goBack requires that.
func (s *Sender) wayBack(ctx context.Context, ui UI, title string) error {
	named, err := s.chatsNamed(ctx, title)
	if err != nil {
		return fmt.Errorf("look up the open chat: %w", err)
	}
	rows, err := ui.VisibleChatRows()
	if err != nil {
		return uiError("read the chat list", err)
	}
	if len(named) != 1 || !slices.ContainsFunc(rows, func(r string) bool { return normalize(r) == normalize(title) }) {
		return offScreen()
	}
	return nil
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
// chat is still the open one, its box reads empty or it has none, and nothing
// records: text there is the user's, or a message WhatsApp has not taken yet,
// and stays in front of them, as does a voice note under way. It is best effort, and logs how it went.
func (s *Sender) goBack(ctx context.Context, ui UI, chat *store.Chat, back string) {
	ctx = context.WithoutCancel(ctx) // a stopping server still goes back
	start := time.Now()
	result := "timed out"
	// switched is whether the message's chat has been seen open.
	for pressed, switched := false, false; time.Since(start) < s.env.Timeout; _ = sleep(ctx, s.env.PollEvery) {
		title, err := ui.ChatTitle()
		if err != nil || normalize(title) == "" {
			continue // the window is being redrawn
		}
		if normalize(title) == normalize(back) {
			// Their title may still show for a moment after the row of the
			// message's chat was pressed: that is not being back.
			if !pressed && !switched && time.Since(start) < s.env.Timeout/2 {
				continue
			}
			zap.L().Info("the chat the user was reading is open", zap.Int64("chat_id", chat.ID),
				zap.Bool("pressed", pressed), zap.Duration("after", time.Since(start)))
			return
		}
		if normalize(title) != normalize(chat.Name) {
			result = "the user opened another chat"
			break
		}
		switched = true
		if pressed {
			continue
		}
		row, err := frontRow(ui, back)
		if err != nil {
			result = "its row is not on screen"
			continue
		}
		if !s.env.inputPaused() && time.Since(start) < s.env.pausePatience() {
			continue
		}
		// The box is read last, straight before the press.
		if !s.nothingToLeave(ui) {
			result = "the message box is not empty, or an app is using the microphone"
			continue
		}
		pressed = ui.PressChatRow(row) == nil
		result = "the press did not open it"
	}
	zap.L().Warn("did not go back to the chat the user was reading", zap.Int64("chat_id", chat.ID), zap.String("why", result))
}

// nothingToLeave reports whether no voice note can be under way in the open
// chat, and its message box reads empty, or it has none (a group the user has
// left, or where only admins write). The box is read last.
func (s *Sender) nothingToLeave(ui UI) bool {
	if s.env.notSpeaking() != nil {
		return false
	}
	box, err := ui.ComposerValue()
	return err == nil && box == "" || errors.Is(err, ax.ErrNotFound)
}

// withoutOurs returns box with ours taken out of it, where it stands in it
// whole, and whether that leaves only one answer. Text typed inside ours, or
// an ours that is no longer there whole, has none. Nor has one inside a word
// ("ok" in "look here"): that is a word of the user's, not the message.
func withoutOurs(box, ours string) (string, bool) {
	theirs, found := "", false
	for _, i := range placesOf(ours, box) {
		rest := box[:i] + box[i+len(ours):]
		if found && rest != theirs {
			return "", false
		}
		theirs, found = rest, true
	}
	return theirs, found
}

// placesOf returns where in box ours stands as withoutOurs means it.
func placesOf(ours, box string) (at []int) {
	for i := 0; i+len(ours) <= len(box); i++ {
		if box[i:i+len(ours)] == ours && !insideWord(box, i, i+len(ours)) {
			at = append(at, i)
		}
	}
	return at
}

// insideWord reports whether box[from:to] has text on both sides of it and is
// joined to a word on either. At the start or the end of the box it may be: the
// user has then typed straight on from it.
func insideWord(box string, from, to int) bool {
	if from == 0 || to == len(box) {
		return false
	}
	joined := func(at int) bool {
		before, _ := utf8.DecodeLastRuneInString(box[:at])
		after, _ := utf8.DecodeRuneInString(box[at:])
		return inWord(before) && inWord(after)
	}
	return joined(from) || joined(to)
}

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// takeOutOurs takes the message's text out of a box the user has typed in
// since it was set, leaving what they typed, and reports whether it did. It
// waits a little for a pause in their typing, and each set goes ahead only if the box
// still holds what was just read (ax.ErrBoxChanged), so a key that lands in
// between is not written over.
func (s *Sender) takeOutOurs(ctx context.Context, ui UI, name, ours string) (done, emptied bool) {
	start := time.Now()
	for ; time.Since(start) < s.env.Timeout; _ = sleep(ctx, s.env.PollEvery) {
		if s.stillOpenSoon(ctx, ui, name) != nil {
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
		if !s.env.inputPaused() && time.Since(start) < s.env.pausePatience() {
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

// tookOut waits, after a set in front that took the message's text out of the
// box, for the box to read back as what was kept, or without the message's
// text, whatever the user has typed in it by then. Once they have opened another chat there is nothing more to read:
// the set found the box as it was last read and went through. Should the text be
// there all the same, the next try finds it as that chat's draft, and waits.
func (s *Sender) tookOut(ctx context.Context, ui UI, name, ours, kept string) bool {
	for deadline := time.Now().Add(s.env.Timeout); time.Now().Before(deadline); _ = sleep(ctx, s.env.PollEvery) {
		if title, err := ui.ChatTitle(); err == nil && normalize(title) != "" && normalize(title) != normalize(name) {
			return true
		}
		if box, err := ui.ComposerValue(); err == nil && (box == kept || len(placesOf(ours, box)) == 0) {
			return true
		}
	}
	return false
}
