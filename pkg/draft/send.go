// Package draft sends WhatsApp messages the server's queue holds, through the
// WhatsApp app's Accessibility interface. It never synthesizes keyboard or
// mouse input, never brings WhatsApp forward, sends while WhatsApp is the
// frontmost app only into an empty message box and a pause in the user's input
// (infront.go), never writes over text it did not put in a message box, and
// sends only into a chat whose title it has confirmed, with the exact text
// read back from the box.
//
// The procedure (Sender.Send), in this order, refusing at the first check
// that fails:
//
//  1. Resolve the chat; refuse an empty text, a status or broadcast session,
//     an unnamed chat, or a name another listed chat shares.
//  2. Open WhatsApp through Accessibility; refuse if it has no window or no
//     chat list (locked).
//  3. Refuse if the frontmost app cannot be determined, if WhatsApp was it
//     within saveSettle, or, when it is WhatsApp now, if the Mac was used
//     within frontQuiet or since the send began (mayNavigate). This holds for
//     every send, the chat already open included.
//  4. Take the cross-process lock; repeat checks 2 and 3 under it.
//  5. Refuse if the chat has a saved draft other than the message's own text,
//     or one that cannot be read, on either of two reads savedDraftRecheck
//     apart, or if they differ.
//  6. Refuse if the message box of the open chat holds text other than the
//     message's own text, when the open chat is the message's chat. When it
//     is another chat, go on only if WhatsApp has already saved that text as
//     that chat's draft, on two reads that agree, so leaving the chat cannot
//     lose it (leave.go); otherwise refuse.
//  7. Navigate, unless the chat is already open: by link for a chat with a
//     phone number, otherwise by pressing its row (after the Archived entry,
//     for an archived chat, then going back to the main chat list; and after
//     scrolling the list to bring the row on screen, then scrolling it back).
//     A chat is always opened by its row when text is left behind in the chat
//     open before. mayNavigate runs again before each of these steps.
//     With WhatsApp in front, steps 6 and 7 are stricter: the open box must be
//     empty, and only a row on screen is pressed. The chat the user was
//     reading is opened again at the end (goBack).
//  8. Wait for the title to match; on timeout, stop without touching the box.
//  9. Refuse if the message box holds anything but nothing or the message's
//     own text, or comes to within the settle window (a saved draft restored
//     a moment after opening). Then check that the chat left behind still has
//     its saved draft.
//  10. Re-check mayNavigate, the title and the box, set the text unless the
//     box already holds exactly it, and require an exact read-back. A message
//     whose text an earlier try had to take back out has it put in another
//     way (puttext.go).
//  11. Wait for the send button to show as one pressable button.
//  12. Re-check mayNavigate, the title and the box once more, record the
//     press, make those checks again (taking the record back if one fails),
//     and press the send button.
//
// The set in step 10 and the press in step 12 each read the box once more in
// the same C call, straight before acting, and do nothing if it has changed.
// Text put in the box by link is the exception: see openTextLink.
//
// If a check fails after the text is set and before the press, the box is
// emptied, but only while the chat is still open and its box holds exactly
// the text this server set; with WhatsApp in front, text the user has typed
// before or after it since is left there on its own. Text that was in the box
// before the try is never emptied.
package draft

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// UI is the slice of WhatsApp's Accessibility surface sending uses. *ax.App
// satisfies it; tests use a fake.
type UI interface {
	Close()
	HasWindow() bool
	ChatTitle() (string, error)
	ComposerValue() (string, error)
	SetComposerValue(was, text string) error
	InsertComposerText(text string) error
	VisibleChatRows() ([]string, error)
	PressChatRow(string) error
	PressArchived() error
	ScrollRowIntoView(string) error
	PressArchivedBack() error
	SendButtonState() (ax.SendButton, error)
	Surroundings() ax.Surroundings
	PressSend(text string) error
}

// Env holds everything sending touches outside the store, so tests can inject fakes.
type Env struct {
	OpenUI      func() (UI, error)
	Frontmost   func() string           // bundle id of the frontmost app, "" if unknown
	IdleSeconds func() (float64, error) // seconds since the last keyboard or mouse input
	// MicInUse reports whether an app is recording from a microphone.
	MicInUse func() (bool, error)
	OpenLink func(phoneDigits string) error
	// OpenTextLink is OpenLink with text for the chat's message box.
	OpenTextLink func(phoneDigits, text string) error
	LockPath     string        // <state dir>/draft.lock
	PollEvery    time.Duration // title and read-back polling interval
	Timeout      time.Duration // how long to wait for the title or the read-back
	// IdleThreshold is how recently the Mac must have been used, while
	// WhatsApp is frontmost, to count WhatsApp as in use for the check-back
	// hint (whatsapp_active_for_s). Sending never relies on it.
	IdleThreshold time.Duration
	// FrontQuiet is how long the Mac must have had no keyboard or mouse input
	// before a message is sent in the chat open in front of the user;
	// frontQuiet when zero.
	FrontQuiet time.Duration
	// Settle is how long the message box must keep reading empty before the
	// text is set, so a saved draft WhatsApp restores a moment after the
	// chat opens is seen rather than overwritten.
	Settle time.Duration
	// SaveSettle is how long WhatsApp must have been out of the foreground
	// before anything is opened or sent; saveSettle when zero.
	SaveSettle time.Duration
	// SavedRecheck is the gap between the two reads of a chat's saved draft;
	// savedDraftRecheck when zero.
	SavedRecheck time.Duration
	// PermissionHint, when set, is the whole reason a message waits with when
	// macOS will not let this process use the permission sending needs. The
	// server sets it to name what holds that permission and what this macOS
	// calls it. It changes only the wording: nothing is sent either way.
	PermissionHint string
	// front records when WhatsApp was last seen frontmost. It is shared by
	// every copy of the Env; nil means it is not known, and nothing is ever
	// opened or sent.
	front *foreground
	// leaving says whether a send may switch away from text in the open
	// chat's box that WhatsApp has saved as that chat's draft. It is shared by
	// every copy of the Env, and turned off for good if a switch ever leaves
	// that saved draft changed; nil means never.
	leaving *leaveSwitch
	// try is how the current call of Send began; nil outside one.
	try *sendTry
}

// chats is the part of *store.Store sending reads. The last two are used only
// to confirm that a pressed message went out (see Queue).
type chats interface {
	Chat(ctx context.Context, id int64) (store.Chat, error)
	FindChats(ctx context.Context, nameOrNumber string) ([]store.Chat, error)
	PhoneNumber(ctx context.Context, chatID int64) (string, error)
	SavedDraft(ctx context.Context, chatID int64) (string, error)
	LatestMessageID(ctx context.Context, chatID int64) (int64, error)
	OutgoingTexts(ctx context.Context, chatID, afterID int64) ([]string, error)
}

// Sender sends messages. It is safe for concurrent use; sends are serialized
// by a file lock, across processes too.
type Sender struct {
	chats chats
	env   Env
}

// New returns a Sender reading chats from s.
func New(s *store.Store, env Env) *Sender { return &Sender{chats: s, env: env} } //nolint:gocritic // copied once at startup

// maxScrollSteps bounds how many times the chat list is scrolled down while
// looking for a chat's row. Each scroll moves the list about two rows
// (measured: with a limit of 100, a chat about 25 rows down was reached and one
// about 200 down was not), so this reaches about 3,000 rows down. The search
// stops sooner at the end of the list, which is where it usually ends.
const maxScrollSteps = 1500

// titleRedraw is how long an unreadable title is read again before the
// message's text is given up as left in the box.
const titleRedraw = time.Second

// lockWait bounds how long a send waits for the Accessibility lock.
const lockWait = 30 * time.Second

// recentUseWindow is how recently the Mac must have been used, while WhatsApp
// is the frontmost app, to count WhatsApp as in use for the check-back hint.
const recentUseWindow = 20 * time.Second

// DefaultEnv returns the real environment: native Accessibility, the active
// application (the one receiving keyboard input) as the frontmost app, the HID
// idle time, `open -g` for the link, and the lock in
// ~/Library/Application Support/whatsapp-mcp/.
func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	return Env{
		OpenUI: func() (UI, error) {
			app, err := ax.OpenApp()
			if err != nil {
				return nil, err // never a typed nil inside the interface
			}
			return app, nil
		},
		Frontmost:    ax.FrontmostBundleID,
		IdleSeconds:  IdleSeconds,
		MicInUse:     ax.MicInUse,
		OpenLink:     openLink,
		OpenTextLink: openTextLink,
		// The lock keeps its name from the drafting builds, so a server
		// still running one cannot race a sending one for the window.
		LockPath:      filepath.Join(home, "Library", "Application Support", "whatsapp-mcp", "draft.lock"),
		PollEvery:     100 * time.Millisecond,
		Timeout:       5 * time.Second,
		IdleThreshold: recentUseWindow,
		// Unmeasured: how late WhatsApp's restore can land is not known, so
		// the window is generous; a queued send is not latency-sensitive.
		Settle:       500 * time.Millisecond,
		SaveSettle:   saveSettle,
		FrontQuiet:   frontQuiet,
		SavedRecheck: savedDraftRecheck,
		front:        newForeground(time.Now),
		leaving:      newLeaveSwitch(),
	}
}

// openLink opens the one-to-one chat for a phone number in the background
// (`open -g`), which does not bring WhatsApp forward when it has a window.
func openLink(digits string) error { return openLinkWith(runCommand, digits) }

// openLinkWith builds the link command and runs it with run. The -g flag is
// what keeps WhatsApp in the background (SC12); a test pins the argv. No text
// is passed in the link.
func openLinkWith(run func(name string, args ...string) ([]byte, error), digits string) error {
	link, err := chatLink(digits)
	if err != nil {
		return err
	}
	out, err := run("/usr/bin/open", "-g", link)
	if err != nil {
		return fmt.Errorf("open the chat link: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// chatLink is the link that opens the one-to-one chat for a phone number.
func chatLink(digits string) (string, error) {
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return "", fmt.Errorf("phone number %q is not digits only", digits)
	}
	return "whatsapp://send?phone=" + digits, nil
}

// runCommand runs a program with a 10 s timeout and returns its combined output.
func runCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Send sets text in chat chatID's message box and presses WhatsApp's send
// button, after every check in the package comment. press records the press
// durably before it happens (see PressRecord).
//
// A nil error means the send button was pressed without error; whether the
// message went out is confirmed afterwards from WhatsApp's database. Errors:
//   - ErrMaybeSent: the press ran and returned an error, or the text read
//     back in the box and then left it without a press (errLeftBox: the user
//     may have sent it). Either way the message may have been sent, and it
//     must never be sent again.
//   - ErrTextLeft: the text was set, a later check failed, and the text could
//     not be removed, so it may still be in a message box.
//   - any other error: nothing was pressed, and no text this server set is
//     left in a box (it was never set, or it was removed: errors.Is(err,
//     errRemoved)).
func (s *Sender) Send(ctx context.Context, chatID int64, text string, press PressRecord) error {
	return s.sendAs(ctx, &sendTry{}, chatID, text, press)
}

// sendAs is Send, with how the send goes remembered in try. Whatever ends a
// send in front while the user is at the Mac counts as their interruption.
func (s *Sender) sendAs(ctx context.Context, try *sendTry, chatID int64, text string, press PressRecord) error {
	own := *s // this call's own, for env.try
	own.env.try = try
	return own.env.interrupted(own.send(ctx, chatID, text, press))
}

func (s *Sender) send(ctx context.Context, chatID int64, text string, press PressRecord) (err error) {
	defer func() { withPermissionHint(err, s.env.PermissionHint) }()
	chat, err := s.check(ctx, chatID, text)
	if err != nil {
		return err
	}
	ui, err := s.env.OpenUI()
	if err != nil {
		return openError(err)
	}
	defer ui.Close()
	if err := s.guard(ui); err != nil {
		return err
	}
	unlock, err := acquire(ctx, s.env.LockPath, lockWait, s.env.PollEvery, "message send")
	if err != nil {
		return err
	}
	defer unlock()
	// The checks may have gone stale while another send held the lock.
	if err := s.guard(ui); err != nil {
		return err
	}
	keepDraft, err := s.refuseText(ctx, ui, &chat, text)
	if err != nil {
		return err
	}
	if s.env.startedInFront() {
		if err := checkFrontBox(ui); err != nil {
			return err
		}
		back, err := s.openInFront(ctx, ui, &chat)
		if back != "" {
			// Under the lock, so no other send starts before it is done.
			defer s.goBack(ctx, ui, &chat, back)
		}
		if err != nil {
			return err
		}
		return s.fillAndPress(ctx, ui, &chat, text, press)
	}
	left, err := s.checkOpenBox(ctx, ui, &chat, text)
	if err != nil {
		return err
	}
	if left != nil {
		// Once a switch may have been made (an error from the row press
		// included), the chat left behind is checked however the send ends,
		// so a switch that changed its saved draft is never missed.
		defer func() {
			if left.tried {
				s.checkLeftBehind(ctx, left, chat.ID)
			}
		}()
	}
	if err := s.navigate(ctx, ui, &chat, left, keepDraft); err != nil {
		return err
	}
	return s.fillAndPress(ctx, ui, &chat, text, press)
}

// fillAndPress waits for the chat to be open with its box empty, or holding
// the message's text, then sets the text and presses send.
func (s *Sender) fillAndPress(ctx context.Context, ui UI, chat *store.Chat, text string, press PressRecord) error {
	if err := s.waitForTitle(ctx, ui, chat.Name); err != nil {
		return err
	}
	if err := s.waitEmpty(ctx, ui, chat.Name, text); err != nil {
		return err
	}
	return s.setAndPress(ctx, ui, chat, text, press)
}

// PressRecord is how Send has the press recorded durably. Record runs once
// the text is set and checked; if it fails, nothing is pressed. The last
// checks then run again, back to back with the press, since the record may
// take a while; if one fails, Undo runs, because nothing was pressed. If Undo
// fails, the record stands and the message must be treated as pressed.
type PressRecord struct {
	Record func() error
	Undo   func() error
}

// Check refuses, without touching WhatsApp, a text or chat that can never be
// sent: an empty text, or a chat whose name cannot identify it. The error
// wraps ErrCannotSend.
func (s *Sender) Check(ctx context.Context, chatID int64, text string) (store.Chat, error) {
	return s.check(ctx, chatID, text)
}

func (s *Sender) check(ctx context.Context, chatID int64, text string) (store.Chat, error) {
	if strings.TrimSpace(text) == "" {
		return store.Chat{}, mark(ErrCannotSend, errors.New("nothing to send: the text is empty"))
	}
	return s.resolve(ctx, chatID)
}

// resolve loads the chat and refuses one whose name cannot identify it.
func (s *Sender) resolve(ctx context.Context, chatID int64) (store.Chat, error) {
	chat, err := s.chats.Chat(ctx, chatID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Chat{}, mark(ErrCannotSend, fmt.Errorf("no chat has id %d; find the chat id with list_chats or find_contact", chatID))
	}
	if err != nil {
		return store.Chat{}, fmt.Errorf("read chat %d: %w", chatID, err)
	}
	if !chat.Type.Listed() {
		return store.Chat{}, mark(ErrCannotSend, fmt.Errorf("chat %d is not a chat the user can type into (it is a %s "+
			"session, which WhatsApp's chat list does not show); find the chat id with list_chats or find_contact",
			chatID, chat.Type))
	}
	chat.Name = titleOf(&chat)
	name := normalize(chat.Name)
	if name == "" {
		return store.Chat{}, mark(ErrCannotSend, fmt.Errorf("chat %d has no name, so its title cannot be confirmed in WhatsApp; "+
			"the user must send this one themselves",
			chatID))
	}
	similar, err := s.chats.FindChats(ctx, name)
	if err != nil {
		return store.Chat{}, fmt.Errorf("check chat %d's name is unique: %w", chatID, err)
	}
	ids := []string{fmt.Sprint(chat.ID)}
	for _, c := range similar {
		if c.ID != chat.ID && normalize(c.Name) == name {
			ids = append(ids, fmt.Sprint(c.ID))
		}
	}
	if len(ids) > 1 {
		return store.Chat{}, mark(ErrCannotSend, fmt.Errorf("chats %s are all named %q, so WhatsApp's title cannot tell them apart; "+
			"refusing rather than guessing. Ask the user to send it themselves or rename one", strings.Join(ids, ", "), chat.Name))
	}
	return chat, nil
}

// WhatsApp's database names the user's chat with themselves ownChatName, but
// its window titles it ownChatTitle. Both are WhatsApp's own English texts
// (read from version 26.49.75), not a name the user gave: the mark in front of
// "You" tells the chat from a contact the user saved as "You".
const (
	ownChatName  = string(leftToRightMark) + "You"
	ownChatTitle = "My notes (You)"
)

// titleOf returns the title WhatsApp's window gives chat, which every later
// check compares with exactly: its name, except for the user's own chat.
func titleOf(chat *store.Chat) string {
	if chat.Type == store.TypeDirect && chat.Name == ownChatName {
		return ownChatTitle
	}
	return chat.Name
}

// guard refuses when WhatsApp has no window, is not showing its chat list
// (for example while locked), or is, may be, or just was the frontmost app.
func (s *Sender) guard(ui UI) error {
	if !ui.HasWindow() {
		return mark(ErrUnavailable, errors.New("WhatsApp has no window open: ask the user to open a WhatsApp window "+
			"(Window menu, or its Dock icon); the message waits until then"))
	}
	// A locked WhatsApp (Lock App) still has a window, but shows no chat
	// list; refuse before anything navigates.
	rows, err := ui.VisibleChatRows()
	if (err == nil && len(rows) == 0) || errors.Is(err, ax.ErrNotFound) {
		return mark(ErrUnavailable, errors.New("WhatsApp isn't showing its chat list (it may be locked or on another screen); "+
			"the message waits until it is"))
	}
	if err != nil {
		return uiError("read the chat list", err)
	}
	return s.env.mayNavigate()
}

// notInUse refuses when WhatsApp is (or may be) the frontmost app and the Mac
// was used within the idle threshold. Sending never relies on it; the queue
// uses it to measure how long WhatsApp has been in use, for the check-back
// hint. The error wraps ErrInUse.
func (e *Env) notInUse() error {
	which := e.inFront()
	if which == "" {
		return nil
	}
	idle, err := e.IdleSeconds()
	if err != nil {
		return mark(ErrInUse, fmt.Errorf("%s and the Mac's idle time cannot be read (%v)", which, err))
	}
	if time.Duration(idle*float64(time.Second)) < e.IdleThreshold {
		return mark(ErrInUse, fmt.Errorf("%s and the Mac was used %.0f s ago", which, idle))
	}
	return nil
}

// refuseText refuses when the message's chat has a saved draft in the way
// (refuseSavedDraft) or, in front, when the open chat's box is not empty. The
// box comes first: reading the saved draft twice takes a while, and a message
// that only waits for the box to clear is not shown as being sent meanwhile.
func (s *Sender) refuseText(ctx context.Context, ui UI, chat *store.Chat, text string) (keepDraft bool, err error) {
	if s.env.startedInFront() {
		if err := checkFrontBox(ui); err != nil {
			return false, err
		}
	}
	return s.refuseSavedDraft(ctx, chat, text)
}

// refuseSavedDraft refuses when the chat has a saved draft other than the
// message's own text, or one that cannot be read: it may be the user's own
// text. Opening the chat by link would erase it, and opening it from the list
// restores it into the box. A saved draft that is exactly the message's text
// loses nothing when the message is sent, as long as the chat is opened by its
// row, which restores it, never by link, which erases it: keepDraft reports
// such a draft.
//
// WhatsApp may write a chat's saved draft some time after the user leaves the
// chat, so no answer rests on one read: the saved draft is read twice,
// savedDraftRecheck apart, and both reads must agree and be empty or the text.
func (s *Sender) refuseSavedDraft(ctx context.Context, chat *store.Chat, text string) (bool, error) {
	first, ferr := s.chats.SavedDraft(ctx, chat.ID)
	if err := sleep(ctx, s.env.savedRecheck()); err != nil {
		return false, err
	}
	saved, err := s.chats.SavedDraft(ctx, chat.ID)
	if saved != first || (err == nil) != (ferr == nil) {
		return false, chatHasText(fmt.Errorf("chat %q's saved draft read differently %s later, so the user may still be "+
			"writing it; it was left as is, and the message waits until it reads empty twice", chat.Name, s.env.savedRecheck()))
	}
	if err == nil && (saved == "" || saved == text && !s.env.startedInFront()) {
		return saved != "", nil
	}
	if err == nil && saved == text {
		return false, chatHasText(fmt.Errorf("WhatsApp is the frontmost app and chat %q has an unsent draft, which is this "+
			"message's text; the message waits until the user sends or clears it, or leaves WhatsApp", chat.Name))
	}
	reason := ""
	if err != nil {
		reason = fmt.Sprintf(" (%v)", err)
	}
	return false, chatHasText(fmt.Errorf("chat %q has an unsent draft other than this message's text%s, which may be the user's "+
		"own text; it was left as is, and the message waits until the user sends or clears it", chat.Name, reason))
}

// checkOpenBox looks at the message box of the chat open in WhatsApp. Text in
// the message's own chat's box waits for that chat alone (ErrChatHasText),
// unless it is exactly the message's text. Text in another chat's box may be
// left behind only when WhatsApp has already saved it as that chat's draft, so
// switching away cannot lose it: then it returns what is left behind. Any
// other text holds up every send (ErrBoxHasText alone): it may be the user's,
// not yet saved, and opening another chat could erase it.
func (s *Sender) checkOpenBox(ctx context.Context, ui UI, chat *store.Chat, text string) (*leftDraft, error) {
	box, err := ui.ComposerValue()
	switch {
	case errors.Is(err, ax.ErrNotFound): // no chat is open, so no box to lose
		return nil, nil
	case err != nil:
		return nil, uiError("read the open chat's message box", err)
	case box == "":
		return nil, nil
	}
	title, terr := ui.ChatTitle()
	if terr == nil && normalize(title) == normalize(chat.Name) {
		if box == text {
			return nil, nil // the message's own text: sent as it stands
		}
		return nil, chatHasText(fmt.Errorf("the message box in chat %q has text other than this message's, which may be "+
			"the user's; it was left as is, and the message waits until the user sends or clears it", chat.Name))
	}
	why := "the open chat's title could not be read"
	if terr == nil {
		var left *leftDraft
		if left, why, err = s.savedAsDraft(ctx, title, box); err != nil || left != nil {
			return left, err
		}
	}
	return nil, mark(ErrBoxHasText, fmt.Errorf("the message box of the chat open in WhatsApp has text, which may be the "+
		"user's, and opening another chat could lose it (%s); it was left as is, and every message waits until the user "+
		"sends or clears it, or opens another chat", why))
}

// chatHasText marks err as text in the target chat's own box or saved draft.
func chatHasText(err error) error { return mark(ErrBoxHasText, mark(ErrChatHasText, err)) }

// navigate opens the chat in the background unless it is already open. When
// left is not nil, text is being left behind in the open chat's box: the box
// must still hold exactly that text, and the chat is opened by its row, never
// by link, whose effect on the chat left behind is unmeasured. When keepDraft,
// the chat's own saved draft is the message's text, and it too is opened by
// its row, which restores the draft, never by link, which erases it.
func (s *Sender) navigate(ctx context.Context, ui UI, chat *store.Chat, left *leftDraft, keepDraft bool) error {
	title, err := ui.ChatTitle()
	switch {
	case err == nil && normalize(title) == normalize(chat.Name):
		return nil // already open: the live message box is checked next
	case err != nil && !errors.Is(err, ax.ErrNotFound): // ErrNotFound: no chat is open
		return uiError("read the open chat's title", err)
	}
	// The saved draft's two reads took a while: check again just before opening.
	if err := s.env.mayNavigate(); err != nil {
		return err
	}
	if left != nil {
		return s.leaveByRow(ctx, ui, chat, left)
	}
	if keepDraft {
		return s.openByRowOnly(ctx, ui, chat, func(err error) error {
			return chatHasText(fmt.Errorf("chat %q's saved draft is this message's text, and the chat can be opened "+
				"without erasing it only from its row, which was not found (%v); the message waits until the user "+
				"sends or clears it", chat.Name, err))
		})
	}
	phone, err := s.chats.PhoneNumber(ctx, chat.ID)
	switch {
	case err == nil:
		if err := s.env.OpenLink(phone); err != nil {
			return fmt.Errorf("open chat %q: %w", chat.Name, err)
		}
		return nil
	case errors.Is(err, store.ErrNoPhone):
		return s.openByRow(ctx, ui, chat)
	default:
		return fmt.Errorf("look up chat %d's phone number: %w", chat.ID, err)
	}
}

// openByRow presses the chat's row in the chat list, opening the archived
// chats first when it is archived and its row is not already showing.
func (s *Sender) openByRow(ctx context.Context, ui UI, chat *store.Chat) error {
	row, err := findRow(ui, chat.Name)
	if err != nil {
		return err
	}
	if row == "" && chat.Archived {
		var back func()
		row, back, err = s.openArchived(ctx, ui, chat)
		// Back to the main chat list once the row is pressed, or straight
		// away if it is not found.
		defer back()
		if err != nil {
			return err
		}
	}
	if row == "" {
		var back func()
		row, back, err = s.scrollToRow(ctx, ui, chat.Name)
		// The list is scrolled back once the row is pressed, or straight
		// away if it was not found; the press needs the row on screen.
		defer back()
		if err != nil {
			return err
		}
	}
	if row == "" {
		return notVisible(chat.Name)
	}
	// Scrolling may have taken a while: check again just before the press.
	if err := s.env.mayNavigate(); err != nil {
		return err
	}
	if err := ui.PressChatRow(row); err != nil {
		switch {
		case errors.Is(err, ax.ErrNotFound):
			return notVisible(chat.Name)
		case errors.Is(err, ax.ErrAmbiguous):
			return ambiguousRow(chat.Name)
		}
		return uiError("open the chat", err)
	}
	return nil
}

// openArchived opens the Archived list and waits for the chat's row in it.
//
// It returns the row ("" if not found) and back, which goes back to the main
// chat list from a list this opened, and does nothing otherwise; back must be
// called, after the row is pressed. back is skipped if the user has come to
// WhatsApp meanwhile (the rule scrolling back follows). It is best effort: the
// title and message box checks that follow the press cover anything it
// changes, and a failure only leaves the Archived list showing.
func (s *Sender) openArchived(ctx context.Context, ui UI, chat *store.Chat) (row string, back func(), err error) {
	back = func() {}
	if err := s.env.mayNavigate(); err != nil {
		return "", back, err
	}
	if err := ui.PressArchived(); err != nil {
		if errors.Is(err, ax.ErrNotFound) {
			return "", back, mark(ErrCannotSend, fmt.Errorf("chat %q is archived and WhatsApp's Archived entry is not visible; "+
				"ask the user to open Archived or unarchive the chat, or to send it themselves", chat.Name))
		}
		return "", back, uiError("open the archived chats", err)
	}
	back = func() {
		if s.env.mayNavigate() == nil {
			_ = ui.PressArchivedBack()
		}
	}
	row, err = s.pollRow(ctx, ui, chat.Name)
	return row, back, err
}

// findRow returns the visible row whose name matches, "" if none does, or an
// error if more than one does.
func findRow(ui UI, name string) (string, error) {
	rows, err := ui.VisibleChatRows()
	if err != nil {
		return "", uiError("read the chat list", err)
	}
	return matchRow(rows, name)
}

// matchRow returns the row whose name matches, "" if none does, or an error if
// more than one does.
func matchRow(rows []string, name string) (string, error) {
	match := ""
	for _, r := range rows {
		if normalize(r) == normalize(name) {
			if match != "" {
				return "", ambiguousRow(name)
			}
			match = r
		}
	}
	return match, nil
}

// scrollToRow looks for the chat's row below the rows on screen. WhatsApp
// exposes only the rows on screen and offers no scroll action on the list, so
// it asks WhatsApp to scroll the last row on screen fully into view, which
// should move the list on by about a row, and reads the rows again. It stops when
// the row shows, when the list stops moving (its end, or a WhatsApp that
// ignores the request), after maxScrollSteps, or when mayNavigate refuses. It
// never presses anything.
//
// It returns the row ("" if not found) and back, which scrolls the list back
// to where it was; back must be called, after the row is pressed.
func (s *Sender) scrollToRow(ctx context.Context, ui UI, name string) (row string, back func(), err error) {
	back = func() {}
	rows, err := ui.VisibleChatRows()
	if err != nil {
		return "", back, uiError("read the chat list", err)
	}
	if len(rows) == 0 {
		return "", back, nil
	}
	anchor := rows[0]
	for steps := 0; steps < maxScrollSteps; steps++ {
		if err := s.env.mayNavigate(); err != nil {
			// The user may be in WhatsApp: no more scrolling, back included.
			return "", func() {}, err
		}
		if err := ui.ScrollRowIntoView(rows[len(rows)-1]); err != nil {
			return "", back, uiError("scroll the chat list", err)
		}
		back = func() { s.scrollBack(ctx, ui, anchor, steps+1) }
		next, err := s.waitForRows(ctx, ui, rows)
		if err != nil {
			return "", back, err
		}
		if next == nil {
			return row, back, nil // the end of the list
		}
		rows = next
		if row, err = matchRow(rows, name); err != nil {
			return "", back, err
		}
		// A row found at the bottom edge may be cut off, with a row of
		// the same name just below it: scroll once more to see past it.
		if row != "" && row != rows[len(rows)-1] {
			return row, back, nil
		}
	}
	return row, back, nil
}

// scrollBack scrolls the chat list up until anchor, the row that was first on
// screen before scrolling, is first on screen again, by asking WhatsApp to
// scroll the first row on screen fully into view. It is best effort: the send
// does not depend on it, so it stops quietly at the first failure, when the
// list stops moving, after steps more scrolls than it took to get here, or
// when mayNavigate refuses.
func (s *Sender) scrollBack(ctx context.Context, ui UI, anchor string, steps int) {
	rows, err := ui.VisibleChatRows()
	for i := 0; i < 2*steps && err == nil && len(rows) > 0 && rows[0] != anchor; i++ {
		if s.env.mayNavigate() != nil || ui.ScrollRowIntoView(rows[0]) != nil {
			return
		}
		rows, err = s.waitForRows(ctx, ui, rows)
	}
}

// waitForRows polls the rows on screen until they differ from before, and
// returns them, or nil if they have not changed within the settle window.
func (s *Sender) waitForRows(ctx context.Context, ui UI, before []string) ([]string, error) {
	deadline := time.Now().Add(s.env.Settle)
	for {
		rows, err := ui.VisibleChatRows()
		if err != nil {
			return nil, uiError("read the chat list", err)
		}
		if !slices.Equal(rows, before) {
			return rows, nil
		}
		if !time.Now().Before(deadline) {
			return nil, nil
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return nil, err
		}
	}
}

// pollRow waits for the chat's row to show (the archived list renders a moment
// after it is opened).
func (s *Sender) pollRow(ctx context.Context, ui UI, name string) (string, error) {
	deadline := time.Now().Add(s.env.Timeout)
	for {
		row, err := findRow(ui, name)
		if err != nil || row != "" || !time.Now().Before(deadline) {
			return row, err
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return "", err
		}
	}
}

// waitForTitle polls the open chat's title until it matches name. Reads are
// retried only while an element is missing or being replaced mid-navigation.
func (s *Sender) waitForTitle(ctx context.Context, ui UI, name string) error {
	deadline := time.Now().Add(s.env.Timeout)
	var last string
	var lastErr error
	for {
		title, err := ui.ChatTitle()
		switch {
		case err == nil && normalize(title) == normalize(name):
			return nil
		case err == nil:
			last, lastErr = title, nil
		case errors.Is(err, ax.ErrNotFound) || errors.Is(err, ax.ErrNotRunning):
			lastErr = err
		default:
			return uiError("read the open chat's title", err)
		}
		if s.env.startedInFront() {
			// The user may be opening another chat: do not wait for one that
			// cannot come.
			if err := s.env.mayNavigate(); err != nil {
				return err
			}
		}
		if !time.Now().Before(deadline) {
			seen := fmt.Sprintf("the open chat is %q", normalize(last))
			switch {
			case errors.Is(lastErr, ax.ErrNotRunning):
				// Element churn after OpenUI succeeded, not a quit app (R8).
				seen = "WhatsApp's window changed while sending"
			case lastErr != nil:
				seen = fmt.Sprintf("the title could not be read (%v)", lastErr)
			}
			return fmt.Errorf("WhatsApp did not open chat %q within %s (%s); the message box was not touched",
				name, s.env.Timeout, seen)
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return err
		}
	}
}

// setAndPress checks the chat and its empty box once more, back to back with
// the set, sets the text once, requires an exact read-back, makes the last
// checks, records the press, makes the last checks again, and presses the
// send button. From the set on, any failure before the press empties the box
// if it holds exactly text (removeOurs), so no text of this server's is left
// behind unreported. Once the text has read back, a box found empty means the
// user may have sent it themselves, so the message is treated as maybe sent.
func (s *Sender) setAndPress(ctx context.Context, ui UI, chat *store.Chat, text string, press PressRecord) error {
	name := chat.Name
	way, phone := s.pickWay(ctx, chat, text)
	// Nothing slow between these reads and the set, so a chat switch has the
	// smallest window to land in.
	if err := s.env.mayNavigate(); err != nil {
		return err
	}
	take, err := s.putText(ctx, ui, chat, text, way, phone)
	if err != nil {
		return err
	}
	// From here the text has read back in the box.
	if err := s.waitSendButton(ctx, ui, chat, take); err != nil {
		return s.removeOurs(ctx, ui, take, true, err)
	}
	if err := s.lastChecks(ctx, ui, name, text); err != nil {
		return s.removeOurs(ctx, ui, take, true, err)
	}
	if err := press.Record(); err != nil {
		return s.removeOurs(ctx, ui, take, true, fmt.Errorf("record the send before pressing: %w", err))
	}
	// The record may have taken a while: the same checks again, and the press
	// straight after them.
	if err := s.lastChecks(ctx, ui, name, text); err != nil {
		return s.unpress(ctx, ui, take, press, err)
	}
	err = ui.PressSend(text)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ax.ErrBoxChanged):
		return s.unpress(ctx, ui, take, press, boxChanged(name))
	case errors.Is(err, ax.ErrPressUncertain):
		return mark(ErrMaybeSent, fmt.Errorf("pressing WhatsApp's send button in chat %q returned an error (%v), so the "+
			"message may have been sent; it is never sent again", name, err))
	case errors.Is(err, ax.ErrNotFound), errors.Is(err, ax.ErrAmbiguous):
		logNoSendButton(ui, chat.ID, zap.String("text_way", take.wayName()), zap.Bool("started_in_front", s.env.startedInFront()),
			zap.Bool("seen_before_press", true), zap.NamedError("press_error", err))
		return s.unpress(ctx, ui, take, press, mark(ErrNoSendButton, fmt.Errorf("WhatsApp's send button, seen a moment "+
			"before, was not found as exactly one pressable button when pressing (%v), so nothing was pressed", err)))
	}
	// Any other error came before the press action (ax.ErrPressUncertain
	// marks the ones after it), so nothing was pressed.
	return s.unpress(ctx, ui, take, press, uiError("press the send button", err))
}

// tryText is the text a try means to have in chat name's message box, and
// whether the try set it there itself (set) or found it there already.
type tryText struct {
	name, text string
	set        bool
	way        textWay // how it put the text there, when set
}

// wayName names how the text came to be in the box, for a log line.
func (t *tryText) wayName() string {
	if !t.set {
		return "already there"
	}
	return t.way.String()
}

// buttonGoneWait bounds how long the send button may take to go once the box is
// emptied. Unmeasured.
const buttonGoneWait = 2 * time.Second

// sendButtonWait bounds how long the send button may take to show once the
// text is in the box. WhatsApp shows it only while the box holds text, and may
// show it a moment after the text is set, so one read is not enough.
// Unmeasured: the server logs how long it took on every send.
// In front the wait is short: the user may type in the box meanwhile.
func (e *Env) sendButtonWait() time.Duration {
	if e.startedInFront() {
		return min(e.Timeout, frontButtonWait)
	}
	return e.Timeout
}

// waitSendButton reads the send button, pressing nothing, until it shows as
// one pressable button, so that a button WhatsApp shows a moment after the
// text is set is waited for rather than missed. It fails with
// ErrNoSendButton, saying what was found, when it has not shown in time, and
// logs what was around the message box (logNoSendButton).
func (s *Sender) waitSendButton(ctx context.Context, ui UI, chat *store.Chat, take *tryText) error {
	start := time.Now()
	deadline := start.Add(s.env.sendButtonWait())
	for reads := 1; ; reads++ {
		// The text sits in the box meanwhile: stop if the user comes back.
		if err := s.env.mayNavigate(); err != nil {
			return err
		}
		state, err := ui.SendButtonState()
		if err != nil {
			return uiError("look for the send button", err)
		}
		if state.Ready() {
			zap.L().Info("send button found", zap.Duration("after", time.Since(start)), zap.Int("reads", reads),
				zap.String("text_way", take.wayName()))
			return nil
		}
		if !time.Now().Before(deadline) {
			logNoSendButton(ui, chat.ID, zap.String("text_way", take.wayName()), zap.Bool("started_in_front", s.env.startedInFront()),
				zap.Duration("after", time.Since(start)), zap.Int("reads", reads), zap.Int("matches", state.Matches),
				zap.Bool("truncated", state.Truncated), zap.Bool("button", state.IsButton), zap.Bool("pressable", state.Pressable))
			return mark(ErrNoSendButton, fmt.Errorf("WhatsApp's send button did not show as one pressable button within %s "+
				"of the text being in chat %q's message box (%s), so nothing was pressed", s.env.sendButtonWait(), chat.Name,
				state.String()))
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return err
		}
	}
}

// lastChecks are the checks made just before the press: the server is not
// stopping, WhatsApp may be used, the chat is still open, and its box holds
// exactly text. The box is read last, so the press follows it at once.
func (s *Sender) lastChecks(ctx context.Context, ui UI, name, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.env.mayNavigate(); err != nil {
		return err
	}
	if err := stillOpen(ui, name); err != nil {
		return err
	}
	if box, err := ui.ComposerValue(); err != nil || box != text {
		return boxChanged(name)
	}
	return nil
}

func boxChanged(name string) error {
	return fmt.Errorf("the message box in chat %q changed just before sending", name)
}

// unpress removes the text after a recorded press that did not happen, then
// takes the record back. The record stands when the box was found empty (the
// user may have sent the text: ErrMaybeSent) or cannot be taken back; either
// way the message is treated as pressed and never sent again.
func (s *Sender) unpress(ctx context.Context, ui UI, take *tryText, press PressRecord, cause error) error {
	err := s.removeOurs(ctx, ui, take, true, cause)
	if errors.Is(err, ErrMaybeSent) {
		return err
	}
	if uerr := press.Undo(); uerr != nil {
		return fmt.Errorf("%w (and the recorded press could not be taken back: %v)", err, uerr)
	}
	return err
}

// readBack waits for the message box to hold exactly text, then confirms the
// chat did not change under it. seen reports whether the box was read holding
// text, on its own or with something typed beside it: it landed, so a box
// found empty later may mean the user sent it.
func (s *Sender) readBack(ctx context.Context, ui UI, name, text string) (seen bool, err error) {
	start := time.Now()
	deadline := start.Add(s.env.Timeout)
	for {
		got, err := ui.ComposerValue()
		if err != nil {
			return seen, uiError("read back the message box", err)
		}
		seen = seen || strings.Contains(got, text)
		if got == text {
			// The box read is not tied to a chat: confirm the chat did not
			// change under it.
			return true, stillOpen(ui, name)
		}
		if s.env.startedInFront() && (got != "" || time.Since(start) >= s.env.Settle) {
			// The user may be typing in it: do not wait for what cannot come.
			// An empty box gets a moment first, so text that shows late is not
			// taken for text that never landed.
			if err := s.env.mayNavigate(); err != nil {
				return seen, err
			}
		}
		if !time.Now().Before(deadline) {
			return seen, fmt.Errorf("the message box in chat %q did not read back exactly the text to send", name)
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return seen, err
		}
	}
}

// removeOurs undoes a set after cause stopped the send before the press: it
// empties chat take.name's message box, but only while that chat is still open
// and its box holds exactly take.text, and checks the box reads back empty.
// Text the try found in the box rather than set (take.set false) is left as it
// was. The result wraps cause and says plainly whether text may be left: with
// errRemoved when no text this try put there is left in the box (emptied, it
// never landed, or the try set none), with ErrTextLeft when it may be.
// If seen (the text was read back in the box) and the box is already empty,
// the user may have sent the text by hand, so the result is ErrMaybeSent and
// the message is never sent again: sending it would send it twice. They may do
// so before any read finds the text, so an empty box counts the same when they
// were at WhatsApp since the send began (userMayHaveSent).
// It runs even when ctx has ended, so a stopping server still cleans up.
func (s *Sender) removeOurs(ctx context.Context, ui UI, take *tryText, seen bool, cause error) error {
	ctx = context.WithoutCancel(ctx)
	if !take.set {
		return leaveFound(ui, take.name, cause)
	}
	u := &undo{s: s, ui: ui, take: take, cause: cause}
	if err := s.stillOpenSoon(ctx, ui, take.name); err != nil {
		return mark(ErrTextLeft, fmt.Errorf("%w. The text was set, but chat %q could not be confirmed open to remove it (%v), "+
			"so it may still be in the message box of that chat, or of the chat the user switched to: ask the user to check "+
			"both. It is never sent again", cause, take.name, err))
	}
	box, err := ui.ComposerValue()
	switch {
	case err != nil:
		return u.left("the box could not be read to remove it")
	case box == take.text:
		return u.empty(ctx)
	case box != "" && s.env.startedInFront():
		return u.besideTheirs(ctx)
	case box != "":
		return u.left("the box now holds other text, which may be the user's, so it was left alone")
	case !seen && take.way == wayLink:
		return u.late()
	case seen || s.env.userMayHaveSent():
		return goneFromBox(take.name, cause)
	}
	return u.removed(fmt.Sprintf("The text never reached chat %q's message box, so none of it is there", take.name))
}

// undo is one removeOurs: what it takes back, and why.
type undo struct {
	s     *Sender
	ui    UI
	take  *tryText
	cause error
}

func (u *undo) left(why string) error {
	return mark(ErrTextLeft, fmt.Errorf("%w. The text was set in chat %q's message box and %s, so it may still be "+
		"there: ask the user to check the chat. It is never sent again", u.cause, u.take.name, why))
}

// late is the result when the link was opened and its text had not shown in the
// box by the end of the try: WhatsApp may still put it there. If the user was at
// WhatsApp meanwhile, they may also have sent it before any read found it.
func (u *undo) late() error {
	if u.s.env.userMayHaveSent() {
		return mark(ErrMaybeSent, mark(errLeftBox, fmt.Errorf("%w. A link carrying the text was opened for chat %q, and the user "+
			"was at WhatsApp before the text was seen in its message box, so it may still appear there, or the user may have "+
			"sent it; it is never sent again", u.cause, u.take.name)))
	}
	return mark(ErrTextLeft, fmt.Errorf("%w. A link carrying the text was opened for chat %q and the text had not shown in its "+
		"message box when this try ended, so it may still appear there: ask the user to check the chat. It is never sent again",
		u.cause, u.take.name))
}

func (u *undo) removed(how string) error {
	return mark(errRemoved, fmt.Errorf("%w. %s", u.cause, how))
}

// besideTheirs takes the text out from around what the user has typed.
func (u *undo) besideTheirs(ctx context.Context) error {
	switch done, emptied := u.s.takeOutOurs(ctx, u.ui, u.take.name, u.take.text); {
	case done:
		return u.removed(fmt.Sprintf("The user typed in chat %q's message box meanwhile: the message's text was taken back "+
			"out, and theirs was left there", u.take.name))
	case emptied:
		return goneFromBox(u.take.name, u.cause)
	}
	return u.left("the box now holds other text too, which may be the user's, so it was left alone")
}

// empty empties the box, which was just read holding exactly the text, and
// checks it reads back empty.
func (u *undo) empty(ctx context.Context) error {
	name := u.take.name
	switch err := u.ui.SetComposerValue(u.take.text, ""); {
	case errors.Is(err, ax.ErrBoxChanged) && u.s.env.startedInFront():
		return u.besideTheirs(ctx)
	case errors.Is(err, ax.ErrBoxChanged):
		if box, err := u.ui.ComposerValue(); err == nil && box == "" && stillOpen(u.ui, name) == nil {
			return goneFromBox(name, u.cause)
		}
		return u.left("the box changed as it was being emptied, so it was left alone")
	case err != nil:
		return u.left("emptying the box failed")
	}
	if u.s.env.startedInFront() {
		return u.emptiedInFront(ctx)
	}
	deadline := time.Now().Add(u.s.env.Timeout)
	for {
		got, err := u.ui.ComposerValue()
		if err == nil && got == "" {
			return u.emptied(ctx)
		}
		if !time.Now().Before(deadline) {
			return u.left("the box did not read back empty after it was emptied")
		}
		if err := sleep(ctx, u.s.env.PollEvery); err != nil {
			return u.left("removing it was interrupted")
		}
	}
}

// emptied is the result once the box has read back empty in the background.
func (u *undo) emptied(ctx context.Context) error {
	if u.s.stillOpenSoon(ctx, u.ui, u.take.name) != nil {
		return u.left("the chat changed while it was removed")
	}
	if u.buttonStays(ctx) {
		return u.left("WhatsApp still shows its send button after the box was emptied, as if the text were there")
	}
	return u.removed(fmt.Sprintf("The text was taken back out of chat %q's message box, so none of it is left "+
		"there", u.take.name))
}

// buttonStays reports whether WhatsApp still shows its send button over the box
// just emptied. The button shows only while WhatsApp takes its box to hold text,
// so one that stays says that WhatsApp did not notice the text being taken out:
// it may keep it as the chat's draft, or send it when the button is next pressed.
// A button that cannot be read, or a box with other text in it by then, says
// nothing.
func (u *undo) buttonStays(ctx context.Context) bool {
	deadline := time.Now().Add(min(u.s.env.Timeout, buttonGoneWait))
	for {
		if state, err := u.ui.SendButtonState(); err != nil || !state.Ready() {
			return false
		}
		if !time.Now().Before(deadline) {
			box, err := u.ui.ComposerValue()
			return err == nil && (box == "" || box == u.take.text)
		}
		if err := sleep(ctx, u.s.env.PollEvery); err != nil {
			return false
		}
	}
}

// emptiedInFront checks that the box, just emptied, no longer holds the text.
// The user may already be typing in it, or have opened another chat.
func (u *undo) emptiedInFront(ctx context.Context) error {
	if !u.s.tookOut(ctx, u.ui, u.take.name, u.take.text, "") {
		return u.left("the box still read back with it after it was emptied")
	}
	return u.removed(fmt.Sprintf("The text was taken back out of chat %q's message box", u.take.name))
}

// leaveFound is removeOurs for text the try found in the box rather than set:
// the box is never touched. If it is empty now, the user may have sent the
// text, as when the try set it.
func leaveFound(ui UI, name string, cause error) error {
	if stillOpen(ui, name) == nil {
		if box, err := ui.ComposerValue(); err == nil && box == "" {
			return goneFromBox(name, cause)
		}
	}
	return mark(errRemoved, fmt.Errorf("%w. The text was already in chat %q's message box before this try, which did "+
		"not touch the box", cause, name))
}

// goneFromBox is the result when the text read back in the box and then left
// it without a press of the server's: the user may have sent it.
func goneFromBox(name string, cause error) error {
	return mark(ErrMaybeSent, mark(errLeftBox, fmt.Errorf("%w. The text was in chat %q's message box and has gone "+
		"from it without this server pressing send, so the user may have sent it; it is never sent again", cause, name)))
}

// waitEmpty requires the message box to read empty, or exactly the message's
// text, on every poll for the settle window. WhatsApp restores a chat's saved
// draft into the box a moment after the chat opens, possibly after the title
// has already changed, so one empty read is not proof the box will stay
// empty. Polling for the whole window, rather than one re-read at its end,
// catches a restore however many reads it lags by, as long as it lands within
// the window.
func (s *Sender) waitEmpty(ctx context.Context, ui UI, name, text string) error {
	deadline := time.Now().Add(s.env.Settle)
	for {
		current, err := ui.ComposerValue()
		if err != nil {
			return uiError("read the message box", err)
		}
		if current != "" && (current != text || s.env.startedInFront()) {
			return boxHasText(name)
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return err
		}
	}
}

// boxHasText is the wait for text in the message's own chat's box.
func boxHasText(name string) error {
	return chatHasText(fmt.Errorf("the message box in chat %q has text other than this message's, which may be "+
		"the user's; it was left as is, and the message waits until the user sends or clears it", name))
}

// stillOpen re-reads the title just before and after the message box is
// written, so a chat switch in between is caught rather than sent into.
func stillOpen(ui UI, name string) error {
	title, err := ui.ChatTitle()
	if err != nil {
		return mark(errTitleUnread, uiError("re-check the open chat", err))
	}
	if normalize(title) == "" {
		return mark(errTitleUnread, errors.New("the open chat's title read as empty while sending"))
	}
	if normalize(title) != normalize(name) {
		return fmt.Errorf("WhatsApp switched from chat %q to another chat while sending", name)
	}
	return nil
}

// stillOpenSoon is stillOpen, given a moment while the title cannot be read, as
// when WhatsApp redraws its window. It is for taking text back out of the box,
// which one missed read must not stop.
func (s *Sender) stillOpenSoon(ctx context.Context, ui UI, name string) error {
	for deadline := time.Now().Add(min(titleRedraw, s.env.Timeout)); ; {
		err := stillOpen(ui, name)
		if !errors.Is(err, errTitleUnread) || !time.Now().Before(deadline) {
			return err
		}
		if err := sleep(ctx, s.env.PollEvery); err != nil {
			return err
		}
	}
}

// openError explains a failure to reach WhatsApp at all.
func openError(err error) error {
	switch {
	case errors.Is(err, ax.ErrNotRunning):
		return mark(ErrUnavailable, errors.New("WhatsApp is not running; the message waits until it is"))
	case errors.Is(err, ax.ErrNotTrusted):
		return mark(ErrUnavailable, &notTrustedError{})
	}
	return fmt.Errorf("reach WhatsApp: %w", err)
}

// notTrustedError is ax.ErrNotTrusted explained for the user: with hint, the
// server's own words (see Env.PermissionHint), otherwise the default advice.
type notTrustedError struct{ hint string }

func (e *notTrustedError) Error() string {
	if e.hint != "" {
		return e.hint
	}
	return "this server may not use Accessibility: grant Accessibility to the app that " +
		"runs it (System Settings > Privacy & Security > Accessibility) and restart it; the message waits until then"
}

// withPermissionHint gives hint to the notTrustedError in err, if there is one.
func withPermissionHint(err error, hint string) {
	var nt *notTrustedError
	if hint != "" && errors.As(err, &nt) {
		nt.hint = hint
	}
}

// uiError explains a failed Accessibility call made after WhatsApp was reached.
func uiError(what string, err error) error {
	switch {
	case errors.Is(err, ax.ErrNotRunning):
		// After OpenUI succeeded this is almost always one element vanishing
		// as WhatsApp redraws, not WhatsApp quitting, so ax's wording is not
		// passed on.
		return fmt.Errorf("WhatsApp's window changed while sending (could not %s)", what)
	case errors.Is(err, ax.ErrNoWindow):
		return mark(ErrUnavailable, fmt.Errorf("WhatsApp's window closed while sending (could not %s)", what))
	case errors.Is(err, ax.ErrNotTrusted):
		return openError(err)
	case errors.Is(err, ax.ErrNotFound):
		return fmt.Errorf("could not %s: an element WhatsApp normally shows is missing (%v)", what, err)
	}
	return fmt.Errorf("could not %s: %w", what, err)
}

func notVisible(name string) error {
	return mark(ErrCannotSend, fmt.Errorf("chat %q is not visible in WhatsApp's chat list, even after scrolling it; "+
		"ask the user to open or pin it, or to send it themselves", name))
}

func ambiguousRow(name string) error {
	return mark(ErrCannotSend, fmt.Errorf("more than one visible chat in WhatsApp's list is named %q; refusing rather than guessing. "+
		"Ask the user to send it themselves", name))
}

// Direction marks WhatsApp puts in some labels.
const (
	leftToRightMark = rune(0x200E)
	rightToLeftMark = rune(0x200F)
)

// normalize strips the left-to-right and right-to-left marks WhatsApp puts in
// some labels, then surrounding spaces. Everything else must match exactly.
func normalize(s string) string {
	s = strings.NewReplacer(string(leftToRightMark), "", string(rightToLeftMark), "").Replace(s)
	return strings.TrimSpace(s)
}

// sleep waits d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
