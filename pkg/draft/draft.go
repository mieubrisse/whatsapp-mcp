// Package draft places a reply draft in WhatsApp's message box for the user to
// review and send themselves. It never sends, never types or clicks, never brings
// WhatsApp forward, never overwrites text already in a message box, and puts
// text only into a chat whose title it has confirmed.
//
// The procedure is the design's "Drafting" section, in this order, refusing at
// the first check that fails:
//
//  1. Resolve the chat; refuse an empty text, a status or broadcast session,
//     an unnamed chat, or a name another listed chat shares.
//  2. Open WhatsApp through Accessibility; refuse if it has no window or no
//     chat list (locked), before any navigation (the link would bring a
//     windowless WhatsApp to the front).
//  3. Refuse if WhatsApp is (or may be) frontmost and the Mac was used within
//     the idle threshold.
//  4. Take the cross-process draft lock; repeat checks 2 and 3 under it.
//  5. Navigate, unless the chat is already open: by link for a chat with a
//     phone number, otherwise by pressing its row (after the Archived entry,
//     for an archived chat, then going back to the main chat list; and after
//     scrolling the list to bring the row on screen, then scrolling it back).
//     Never while WhatsApp is, or may be, frontmost, or was within
//     saveSettle (mayNavigate): the draft waits instead. Either way, refuse
//     first if the chat has a saved draft or one that cannot be read, on
//     either of two reads savedDraftRecheck apart.
//  6. Wait for the title to match; on timeout, stop without touching the box.
//  7. Refuse if the message box is not empty, or stops being empty within
//     the settle window (a saved draft restored a moment after opening).
//  8. Re-check the title, set the text, require an exact read-back, and
//     re-check the title again.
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

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
)

// UI is the slice of WhatsApp's Accessibility surface drafting uses. *ax.App
// satisfies it; tests use a fake.
type UI interface {
	Close()
	HasWindow() bool
	ChatTitle() (string, error)
	ComposerValue() (string, error)
	SetComposerValue(string) error
	VisibleChatRows() ([]string, error)
	PressChatRow(string) error
	PressArchived() error
	ScrollRowIntoView(string) error
	PressArchivedBack() error
}

// Env holds everything drafting touches outside the store, so tests can inject fakes.
type Env struct {
	OpenUI      func() (UI, error)
	Frontmost   func() string           // bundle id of the frontmost app, "" if unknown
	IdleSeconds func() (float64, error) // seconds since the last keyboard or mouse input
	OpenLink    func(phoneDigits string) error
	LockPath    string        // <state dir>/draft.lock
	PollEvery   time.Duration // title and read-back polling interval
	Timeout     time.Duration // how long to wait for the title or the read-back
	// IdleThreshold is how long the Mac must be idle before drafting while
	// WhatsApp is frontmost.
	IdleThreshold time.Duration
	// Settle is how long the message box must keep reading empty before the
	// draft is set, so a saved draft WhatsApp restores a moment after the
	// chat opens is seen rather than overwritten.
	Settle time.Duration
	// SaveSettle is how long WhatsApp must have been out of the foreground
	// before drafting opens another chat; saveSettle when zero.
	SaveSettle time.Duration
	// ScrollFor bounds how long drafting spends scrolling the chat list down
	// to look for a chat's row, and separately how long it spends scrolling
	// it back, so one draft cannot hold the drafting lock for minutes.
	ScrollFor time.Duration
	// SavedRecheck is the gap between the two reads of a chat's saved draft
	// before drafting opens it; savedDraftRecheck when zero.
	SavedRecheck time.Duration
	// PermissionHint, when set, is the whole message a draft is refused with
	// when macOS will not let this process use the drafting permission. The
	// server sets it to name what holds that permission (the client's app, or
	// the server launcher) and what this macOS calls it. It changes only the
	// wording: the draft is refused either way.
	PermissionHint string
	// front records when WhatsApp was last seen frontmost. It is shared by
	// every copy of the Env; nil means it is not known, and no other chat is
	// ever opened.
	front *foreground
}

// chats is the part of *store.Store drafting reads. The last two are used
// only to learn what became of a placed draft (see Queue).
type chats interface {
	Chat(ctx context.Context, id int64) (store.Chat, error)
	FindChats(ctx context.Context, nameOrNumber string) ([]store.Chat, error)
	PhoneNumber(ctx context.Context, chatID int64) (string, error)
	SavedDraft(ctx context.Context, chatID int64) (string, error)
	LatestMessageID(ctx context.Context, chatID int64) (int64, error)
	OutgoingTexts(ctx context.Context, chatID, afterID int64) ([]string, error)
}

// Drafter places drafts. It is safe for concurrent use; drafts are serialized
// by a file lock, across processes too.
type Drafter struct {
	chats chats
	env   Env
}

// New returns a Drafter reading chats from s.
func New(s *store.Store, env Env) *Drafter { return &Drafter{chats: s, env: env} } //nolint:gocritic // copied once at startup

// maxScrollSteps bounds how many times the chat list is scrolled down while
// looking for a chat's row. Each scroll moves the list about two rows
// (measured: with a limit of 100, a chat about 25 rows down was reached and one
// about 200 down was not), so this reaches about 3,000 rows down. The search
// stops sooner at the end of the list, which is where it usually ends.
const maxScrollSteps = 1500

// lockWait bounds how long a draft waits for another one to finish.
const lockWait = 30 * time.Second

// recentUseWindow is how recently the Mac must have been used, while WhatsApp
// is the frontmost app, for drafting to treat the user as using WhatsApp and
// wait. Unmeasured; generous on purpose, since a queued draft only waits.
const recentUseWindow = 3 * time.Minute

// scrollFor is the real ScrollFor. Unmeasured: how long one scroll takes, and
// so how far down the list this reaches. It keeps a draft's scrolling, down
// and back, to about the time another draft waits for the lock (lockWait).
const scrollFor = 15 * time.Second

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
		Frontmost:     ax.FrontmostBundleID,
		IdleSeconds:   IdleSeconds,
		OpenLink:      openLink,
		LockPath:      filepath.Join(home, "Library", "Application Support", "whatsapp-mcp", "draft.lock"),
		PollEvery:     100 * time.Millisecond,
		Timeout:       5 * time.Second,
		IdleThreshold: recentUseWindow,
		// Unmeasured: how late WhatsApp's restore can land is not known, so
		// the window is generous; a draft is not latency-sensitive.
		Settle:       500 * time.Millisecond,
		SaveSettle:   saveSettle,
		ScrollFor:    scrollFor,
		SavedRecheck: savedDraftRecheck,
		front:        newForeground(time.Now),
	}
}

// openLink opens the one-to-one chat for a phone number in the background
// (`open -g`), which does not bring WhatsApp forward when it has a window.
func openLink(digits string) error { return openLinkWith(runCommand, digits) }

// openLinkWith builds the link command and runs it with run. The -g flag is
// what keeps WhatsApp in the background (SC12); a test pins the argv.
func openLinkWith(run func(name string, args ...string) ([]byte, error), digits string) error {
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return fmt.Errorf("phone number %q is not digits only", digits)
	}
	out, err := run("/usr/bin/open", "-g", "whatsapp://send?phone="+digits)
	if err != nil {
		return fmt.Errorf("open the chat link: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// runCommand runs a program with a 10 s timeout and returns its combined output.
func runCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// Outcome is a placed and verified draft.
type Outcome struct {
	ChatID         int64
	ChatName, Text string
	Verified       bool
}

// Draft puts text in the message box of chat chatID, or returns an error that
// says what the user or the assistant should do. A nil error means the box was read back
// and holds exactly text.
func (d *Drafter) Draft(ctx context.Context, chatID int64, text string) (Outcome, error) {
	chat, err := d.check(ctx, chatID, text)
	if err != nil {
		return Outcome{}, err
	}
	return d.run(ctx, &chat, text, nil)
}

// replacement is a change to a draft this server already placed: old is the
// text it placed, which the chat's message box (or its saved draft) must
// still hold exactly.
type replacement struct {
	old string
}

// Replace puts text in place of old, a draft this server placed, in chat
// chatID's message box; an empty text empties the box. It runs every check
// Draft runs, with one exception: where Draft requires an empty message box
// and no saved draft, Replace requires the box, or the chat's saved draft
// when the chat is not open, to hold exactly old (or, once it has opened the
// chat, nothing, since opening by link erases the saved draft it checked).
// Any other text refuses with ErrNotOurs and is left alone.
func (d *Drafter) Replace(ctx context.Context, chatID int64, old, text string) (Outcome, error) {
	if old == "" {
		return Outcome{}, errors.New("there is no placed draft to replace")
	}
	chat, err := d.resolve(ctx, chatID)
	if err != nil {
		return Outcome{}, err
	}
	return d.run(ctx, &chat, text, &replacement{old: old})
}

// run opens chat and sets its message box to text, after every check; rep
// is nil for a new draft.
func (d *Drafter) run(ctx context.Context, chat *store.Chat, text string, rep *replacement) (_ Outcome, err error) {
	defer func() { withPermissionHint(err, d.env.PermissionHint) }()
	ui, err := d.env.OpenUI()
	if err != nil {
		return Outcome{}, openError(err)
	}
	defer ui.Close()
	if err := d.guard(ui); err != nil {
		return Outcome{}, err
	}

	unlock, err := acquire(ctx, d.env.LockPath, lockWait, d.env.PollEvery, "draft")
	if err != nil {
		return Outcome{}, err
	}
	defer unlock()
	// The checks may have gone stale while another draft held the lock.
	if err := d.guard(ui); err != nil {
		return Outcome{}, err
	}

	navigated, err := d.navigate(ctx, ui, chat, rep)
	if err != nil {
		return Outcome{}, err
	}
	if err := d.waitForTitle(ctx, ui, chat.Name); err != nil {
		return Outcome{}, err
	}
	if err := d.place(ctx, ui, chat.Name, text, rep, navigated); err != nil {
		return Outcome{}, err
	}
	return Outcome{ChatID: chat.ID, ChatName: chat.Name, Text: text, Verified: true}, nil
}

// check refuses an empty text or a chat whose name cannot identify it, without
// touching WhatsApp, and returns the chat.
func (d *Drafter) check(ctx context.Context, chatID int64, text string) (store.Chat, error) {
	if text == "" {
		return store.Chat{}, errors.New("nothing to draft: the text is empty")
	}
	return d.resolve(ctx, chatID)
}

// resolve loads the chat and refuses one whose name cannot identify it.
func (d *Drafter) resolve(ctx context.Context, chatID int64) (store.Chat, error) {
	chat, err := d.chats.Chat(ctx, chatID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Chat{}, mark(ErrCannotPlace, fmt.Errorf("no chat has id %d; find the chat id with list_chats or find_contact", chatID))
	}
	if err != nil {
		return store.Chat{}, fmt.Errorf("read chat %d: %w", chatID, err)
	}
	if !chat.Type.Listed() {
		return store.Chat{}, mark(ErrCannotPlace, fmt.Errorf("chat %d is not a chat the user can type into (it is a %s "+
			"session, which WhatsApp's chat list does not show); find the chat id with list_chats or find_contact",
			chatID, chat.Type))
	}
	name := normalize(chat.Name)
	if name == "" {
		return store.Chat{}, mark(ErrCannotPlace, fmt.Errorf("chat %d has no name, so its title cannot be confirmed in WhatsApp; "+
			"the user must draft this one themselves",
			chatID))
	}
	similar, err := d.chats.FindChats(ctx, name)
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
		return store.Chat{}, mark(ErrCannotPlace, fmt.Errorf("chats %s are all named %q, so WhatsApp's title cannot tell them apart; "+
			"refusing rather than guessing. Ask the user to draft it themselves or rename one", strings.Join(ids, ", "), chat.Name))
	}
	return chat, nil
}

// guard refuses when WhatsApp has no window, is not showing its chat list
// (for example while locked), or when the user may be using it.
func (d *Drafter) guard(ui UI) error {
	if !ui.HasWindow() {
		return mark(ErrUnavailable, errors.New("WhatsApp has no window open: ask the user to open a WhatsApp window "+
			"(Window menu, or its Dock icon), then try again"))
	}
	// A locked WhatsApp (Lock App) still has a window, but shows no chat
	// list; refuse before anything navigates.
	rows, err := ui.VisibleChatRows()
	if (err == nil && len(rows) == 0) || errors.Is(err, ax.ErrNotFound) {
		return mark(ErrUnavailable, errors.New("WhatsApp isn't showing its chat list (it may be locked or on another screen); "+
			"open or unlock it and ask again"))
	}
	if err != nil {
		return uiError("read the chat list", err)
	}
	return d.notInUse()
}

// notInUse refuses when WhatsApp is (or may be) the frontmost app and the Mac
// was used within the idle threshold: the user may be using WhatsApp.
func (d *Drafter) notInUse() error { return d.env.notInUse() }

// notInUse is Drafter.notInUse for an Env alone, so the queue can watch for
// WhatsApp being in use without a store. The error wraps ErrInUse.
func (e *Env) notInUse() error {
	which := e.inFront()
	if which == "" {
		return nil
	}
	idle, err := e.IdleSeconds()
	if err != nil {
		return mark(ErrInUse, fmt.Errorf("%s and the Mac's idle time cannot be read (%v), so the user may be using WhatsApp; "+
			"try again later", which, err))
	}
	if time.Duration(idle*float64(time.Second)) < e.IdleThreshold {
		return mark(ErrInUse, fmt.Errorf("%s and the Mac was used %.0f s ago, so the user may be using it; try again in a few minutes",
			which, idle))
	}
	return nil
}

// navigate opens the chat in the background unless it is already open, and
// reports whether it opened it.
func (d *Drafter) navigate(ctx context.Context, ui UI, chat *store.Chat, rep *replacement) (bool, error) {
	title, err := ui.ChatTitle()
	switch {
	case err == nil && normalize(title) == normalize(chat.Name):
		return false, nil // already open: the live message box is checked below
	case err != nil && !errors.Is(err, ax.ErrNotFound): // ErrNotFound: no chat is open
		return false, uiError("read the open chat's title", err)
	}
	// Another chat must be opened: never while WhatsApp is, or just was, in front.
	if err := d.env.mayNavigate(); err != nil {
		return false, err
	}

	phone, err := d.chats.PhoneNumber(ctx, chat.ID)
	switch {
	case err == nil:
		return true, d.openByLink(ctx, ui, chat, phone, rep)
	case errors.Is(err, store.ErrNoPhone):
		return true, d.openByRow(ctx, ui, chat, rep)
	default:
		return false, fmt.Errorf("look up chat %d's phone number: %w", chat.ID, err)
	}
}

// openByLink opens a one-to-one chat by link. The link clears the chat's saved
// draft, so any sign of one (including one that cannot be read) refuses, as
// does text in the open chat's message box.
func (d *Drafter) openByLink(ctx context.Context, ui UI, chat *store.Chat, phone string, rep *replacement) error {
	if err := d.refuseSavedDraft(ctx, chat, "opening it by link would erase it", rep); err != nil {
		return err
	}
	// Text being typed in the open chat may not be saved to ZSAVEDINPUT yet, and the link can
	// target that same chat (its title need not match the stored name), which would erase it.
	open, err := ui.ComposerValue()
	switch {
	case errors.Is(err, ax.ErrNotFound): // no chat is open, so no box to lose
	case err != nil:
		return uiError("read the open chat's message box", err)
	case open != "":
		return mark(ErrBoxHasText, fmt.Errorf("the message box of the chat open in WhatsApp has text, which may be the user's, "+
			"and opening chat %q by link could erase it. Ask the user to send or clear it, or to open the chat themselves, "+
			"then try again", chat.Name))
	}
	// The saved draft's two reads took a while: check again just before opening.
	if err := d.mayChangeView(); err != nil {
		return err
	}
	if err := d.env.OpenLink(phone); err != nil {
		return fmt.Errorf("open chat %q: %w", chat.Name, err)
	}
	return nil
}

// refuseSavedDraft refuses when the chat has a saved draft, or one that
// cannot be read: it may be the user's own text. why says what opening the chat
// would do to it. When replacing, it refuses unless the saved draft is exactly
// the text this server placed: that is the one text it may open the chat over.
//
// WhatsApp may write a chat's saved draft some time after the user leaves the
// chat, so no answer rests on one read: the saved draft is read twice,
// savedDraftRecheck apart. If the two reads differ, the draft waits
// (ErrBoxHasText), whether it is new or a replacement; only two reads that
// agree are checked.
func (d *Drafter) refuseSavedDraft(ctx context.Context, chat *store.Chat, why string, rep *replacement) error {
	first, ferr := d.chats.SavedDraft(ctx, chat.ID)
	if err := sleep(ctx, d.env.savedRecheck()); err != nil {
		return err
	}
	saved, err := d.chats.SavedDraft(ctx, chat.ID)
	if saved != first || (err == nil) != (ferr == nil) {
		return mark(ErrBoxHasText, fmt.Errorf("chat %q's saved draft read differently %s later, so the user may still be "+
			"writing it; it was left as is, and the draft waits until it reads the same twice", chat.Name, d.env.savedRecheck()))
	}
	return d.checkSavedDraft(chat, saved, err, why, rep)
}

// checkSavedDraft is one read of refuseSavedDraft: saved and err are what
// reading the chat's saved draft returned.
func (d *Drafter) checkSavedDraft(chat *store.Chat, saved string, err error, why string, rep *replacement) error {
	if rep != nil {
		if err == nil && saved == rep.old {
			return nil
		}
		return notOurs(chat.Name)
	}
	if err == nil && saved == "" {
		return nil
	}
	reason := ""
	if err != nil {
		reason = fmt.Sprintf(" (%v)", err)
	}
	return mark(ErrBoxHasText, fmt.Errorf("chat %q has an unsent draft%s; %s. "+
		"Ask the user to send or clear it, or to open the chat themselves, then try again", chat.Name, reason, why))
}

// openByRow presses the chat's row in the chat list, opening the archived
// chats first when it is archived and its row is not already showing. A saved
// draft refuses, as for the link: WhatsApp restores it into the box on open.
func (d *Drafter) openByRow(ctx context.Context, ui UI, chat *store.Chat, rep *replacement) error {
	if err := d.refuseSavedDraft(ctx, chat,
		"WhatsApp restores it into the message box when the chat opens, and a draft placed then could overwrite it", rep); err != nil {
		return err
	}
	// The saved draft's two reads took a while: check again before changing the view.
	if err := d.mayChangeView(); err != nil {
		return err
	}
	row, err := findRow(ui, chat.Name)
	if err != nil {
		return err
	}
	if row == "" && chat.Archived {
		var back func()
		row, back, err = d.openArchived(ctx, ui, chat)
		// Back to the main chat list once the row is pressed, or straight
		// away if it is not found.
		defer back()
		if err != nil {
			return err
		}
	}
	if row == "" {
		var back func()
		row, back, err = d.scrollToRow(ctx, ui, chat.Name)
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
	if err := d.mayChangeView(); err != nil {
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
func (d *Drafter) openArchived(ctx context.Context, ui UI, chat *store.Chat) (row string, back func(), err error) {
	back = func() {}
	if err := ui.PressArchived(); err != nil {
		if errors.Is(err, ax.ErrNotFound) {
			return "", back, mark(ErrCannotPlace, fmt.Errorf("chat %q is archived and WhatsApp's Archived entry is not visible; "+
				"ask the user to open Archived or unarchive the chat, then try again", chat.Name))
		}
		return "", back, uiError("open the archived chats", err)
	}
	back = func() {
		if d.mayChangeView() == nil {
			_ = ui.PressArchivedBack()
		}
	}
	row, err = d.pollRow(ctx, ui, chat.Name)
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
// ignores the request), after maxScrollSteps or Env.ScrollFor, or when the user may be using
// WhatsApp or mayNavigate refuses. It never presses anything.
//
// It returns the row ("" if not found) and back, which scrolls the list back
// to where it was; back must be called, after the row is pressed.
func (d *Drafter) scrollToRow(ctx context.Context, ui UI, name string) (row string, back func(), err error) {
	back = func() {}
	rows, err := ui.VisibleChatRows()
	if err != nil {
		return "", back, uiError("read the chat list", err)
	}
	if len(rows) == 0 {
		return "", back, nil
	}
	anchor := rows[0]
	deadline := time.Now().Add(d.env.ScrollFor)
	for steps := 0; steps < maxScrollSteps && time.Now().Before(deadline); steps++ {
		if err := d.mayChangeView(); err != nil {
			// The user may be in WhatsApp: no more scrolling, back included.
			return "", func() {}, err
		}
		if err := ui.ScrollRowIntoView(rows[len(rows)-1]); err != nil {
			return "", back, uiError("scroll the chat list", err)
		}
		back = func() { d.scrollBack(ctx, ui, anchor, steps+1) }
		next, err := d.waitForRows(ctx, ui, rows)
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
// scroll the first row on screen fully into view. It is best effort: the draft
// does not depend on it, so it stops quietly at the first failure, when the
// list stops moving, after steps more scrolls than it took to get here, or
// when the user may be using WhatsApp or mayNavigate refuses.
func (d *Drafter) scrollBack(ctx context.Context, ui UI, anchor string, steps int) {
	rows, err := ui.VisibleChatRows()
	deadline := time.Now().Add(d.env.ScrollFor)
	for i := 0; i < 2*steps && err == nil && len(rows) > 0 && rows[0] != anchor && time.Now().Before(deadline); i++ {
		if d.mayChangeView() != nil || ui.ScrollRowIntoView(rows[0]) != nil {
			return
		}
		rows, err = d.waitForRows(ctx, ui, rows)
	}
}

// waitForRows polls the rows on screen until they differ from before, and
// returns them, or nil if they have not changed within the settle window.
func (d *Drafter) waitForRows(ctx context.Context, ui UI, before []string) ([]string, error) {
	deadline := time.Now().Add(d.env.Settle)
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
		if err := sleep(ctx, d.env.PollEvery); err != nil {
			return nil, err
		}
	}
}

// pollRow waits for the chat's row to show (the archived list renders a moment
// after it is opened).
func (d *Drafter) pollRow(ctx context.Context, ui UI, name string) (string, error) {
	deadline := time.Now().Add(d.env.Timeout)
	for {
		row, err := findRow(ui, name)
		if err != nil || row != "" || !time.Now().Before(deadline) {
			return row, err
		}
		if err := sleep(ctx, d.env.PollEvery); err != nil {
			return "", err
		}
	}
}

// waitForTitle polls the open chat's title until it matches name. Reads are
// retried only while an element is missing or being replaced mid-navigation.
func (d *Drafter) waitForTitle(ctx context.Context, ui UI, name string) error {
	deadline := time.Now().Add(d.env.Timeout)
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
		if !time.Now().Before(deadline) {
			seen := fmt.Sprintf("the open chat is %q", normalize(last))
			switch {
			case errors.Is(lastErr, ax.ErrNotRunning):
				// Element churn after OpenUI succeeded, not a quit app (R8).
				seen = "WhatsApp's window changed while drafting"
			case lastErr != nil:
				seen = fmt.Sprintf("the title could not be read (%v)", lastErr)
			}
			return fmt.Errorf("WhatsApp did not open chat %q within %s (%s); the message box was not touched. "+
				"Try again; if it keeps failing, ask the user to open the chat themselves", name, d.env.Timeout, seen)
		}
		if err := sleep(ctx, d.env.PollEvery); err != nil {
			return err
		}
	}
}

// place refuses a non-empty message box, sets the text once, and waits for an
// exact read-back. The text is never set twice.
//
// When replacing, the box must instead hold exactly the text this server
// placed (or nothing, once the chat was opened: the link erases the saved
// draft that was checked to be ours), and anything else refuses.
func (d *Drafter) place(ctx context.Context, ui UI, name, text string, rep *replacement, navigated bool) error {
	wait := d.waitEmpty
	if rep != nil {
		wait = func(ctx context.Context, ui UI, name string) error {
			return d.waitOurs(ctx, ui, name, rep.old, navigated)
		}
	}
	if err := wait(ctx, ui, name); err != nil {
		return err
	}
	if err := stillOpen(ui, name); err != nil {
		return err
	}
	// The settle window takes a moment, and the user may have come back to
	// WhatsApp or typed meanwhile: look once more, as close to the write as
	// possible.
	if err := d.notInUse(); err != nil {
		return err
	}
	if err := lastLook(ui, name, rep, navigated); err != nil {
		return err
	}
	// From here on the text may be in a message box, so every error is
	// ErrUnverified: the draft must never be set again.
	if err := ui.SetComposerValue(text); err != nil {
		return mark(ErrUnverified, uiError("set the message box", err))
	}
	return mark(ErrUnverified, d.readBack(ctx, ui, name, text))
}

// readBack waits for the message box to hold exactly text, then confirms the
// chat did not change under the draft.
func (d *Drafter) readBack(ctx context.Context, ui UI, name, text string) error {
	deadline := time.Now().Add(d.env.Timeout)
	for {
		got, err := ui.ComposerValue()
		if err != nil {
			return uiError("read back the message box", err)
		}
		if got == text {
			// The box read is not tied to a chat: confirm the chat did not
			// change under the draft.
			if err := stillOpen(ui, name); err != nil {
				return fmt.Errorf("%w. The draft may be in the wrong chat: ask the user to check both before sending anything", err)
			}
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("the draft did not verify: the message box in chat %q holds %q instead of the draft. "+
				"Ask the user to check it before sending anything", name, got)
		}
		if err := sleep(ctx, d.env.PollEvery); err != nil {
			return err
		}
	}
}

// waitEmpty requires the message box to read empty on every poll for the
// settle window. WhatsApp restores a chat's saved draft into the box a moment
// after the chat opens, possibly after the title has already changed, so one
// empty read is not proof the box will stay empty. Polling for the whole
// window, rather than one re-read at its end, catches a restore however many
// reads it lags by, as long as it lands within the window.
func (d *Drafter) waitEmpty(ctx context.Context, ui UI, name string) error {
	deadline := time.Now().Add(d.env.Settle)
	for {
		current, err := ui.ComposerValue()
		if err != nil {
			return uiError("read the message box", err)
		}
		if current != "" {
			return mark(ErrBoxHasText, fmt.Errorf("the message box in chat %q already has text, which may be the user's; "+
				"it was left as is. Ask the user to send or clear it, then try again", name))
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		if err := sleep(ctx, d.env.PollEvery); err != nil {
			return err
		}
	}
}

// waitOurs is waitEmpty for a replacement: on every poll for the settle
// window the message box must hold exactly old, the text this server placed,
// or be empty if the chat was just opened. The comparison is exact.
func (d *Drafter) waitOurs(ctx context.Context, ui UI, name, old string, navigated bool) error {
	deadline := time.Now().Add(d.env.Settle)
	for {
		current, err := ui.ComposerValue()
		if err != nil {
			return uiError("read the message box", err)
		}
		if current != old && (current != "" || !navigated) {
			return notOurs(name)
		}
		if !time.Now().Before(deadline) {
			return nil
		}
		if err := sleep(ctx, d.env.PollEvery); err != nil {
			return err
		}
	}
}

// lastLook reads the message box once more, right before it is written, and
// refuses on the same terms as waitEmpty (no replacement) or waitOurs.
func lastLook(ui UI, name string, rep *replacement, navigated bool) error {
	current, err := ui.ComposerValue()
	if err != nil {
		return uiError("read the message box", err)
	}
	switch {
	case rep == nil && current != "":
		return mark(ErrBoxHasText, fmt.Errorf("the message box in chat %q already has text, which may be the user's; "+
			"it was left as is. Ask the user to send or clear it, then try again", name))
	case rep != nil && current != rep.old && (current != "" || !navigated):
		return notOurs(name)
	}
	return nil
}

// notOurs refuses to replace a draft whose box no longer holds exactly the
// text this server placed.
func notOurs(name string) error {
	return mark(ErrNotOurs, fmt.Errorf("the message box in chat %q no longer holds exactly the draft this server placed "+
		"(the user may have edited, sent or cleared it), so it was left as is", name))
}

// stillOpen re-reads the title just before and after the message box is
// written, so a chat switch in between is caught rather than drafted into.
func stillOpen(ui UI, name string) error {
	title, err := ui.ChatTitle()
	if err != nil {
		return uiError("re-check the open chat", err)
	}
	if normalize(title) != normalize(name) {
		return fmt.Errorf("WhatsApp switched from chat %q to %q while drafting; try again", name, normalize(title))
	}
	return nil
}

// openError explains a failure to reach WhatsApp at all.
func openError(err error) error {
	switch {
	case errors.Is(err, ax.ErrNotRunning):
		return mark(ErrUnavailable, errors.New("WhatsApp is not running: ask the user to open WhatsApp, then try again"))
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
	return "this server may not use Accessibility: grant Accessibility to the app that runs your MCP client " +
		"(System Settings > Privacy & Security > Accessibility), restart it, then try again"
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
		return fmt.Errorf("WhatsApp's window changed while drafting; try again (could not %s)", what)
	case errors.Is(err, ax.ErrNoWindow):
		return fmt.Errorf("WhatsApp's window closed while drafting: ask the user to open a WhatsApp window, then try again (%s)", what)
	case errors.Is(err, ax.ErrNotTrusted):
		return openError(err)
	case errors.Is(err, ax.ErrNotFound):
		return fmt.Errorf("could not %s: an element WhatsApp normally shows is missing (%v). "+
			"Ask the user to check WhatsApp is showing its chat list and a chat, then try again", what, err)
	}
	return fmt.Errorf("could not %s: %w; try again", what, err)
}

func notVisible(name string) error {
	return mark(ErrCannotPlace, fmt.Errorf("chat %q is not visible in WhatsApp's chat list; open or pin it and ask again", name))
}

func ambiguousRow(name string) error {
	return mark(ErrCannotPlace, fmt.Errorf("more than one visible chat in WhatsApp's list is named %q; refusing rather than guessing. "+
		"Ask the user to draft it themselves", name))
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

// boxText reads what chat chatID's message box holds, changing nothing: the
// live box when the chat is the one open in WhatsApp, otherwise the draft
// WhatsApp saved for it. known is false when it cannot tell.
func (d *Drafter) boxText(ctx context.Context, chatID int64, name string) (text string, known bool) {
	ui, err := d.env.OpenUI()
	if err != nil {
		return "", false
	}
	defer ui.Close()
	title, err := ui.ChatTitle()
	switch {
	case err == nil && normalize(title) == normalize(name):
		box, err := ui.ComposerValue()
		return box, err == nil
	case err != nil && !errors.Is(err, ax.ErrNotFound): // ErrNotFound: no chat is open
		return "", false
	}
	saved, err := d.chats.SavedDraft(ctx, chatID)
	return saved, err == nil
}
