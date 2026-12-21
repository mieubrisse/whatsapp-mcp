package draft

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
	"github.com/swade1987/whatsapp-mcp/pkg/store"
	"github.com/swade1987/whatsapp-mcp/pkg/store/storetest"
)

// Fixture chats.
const (
	idAlice     int64 = 1 // direct, phone 447700900001
	idTeam      int64 = 2 // group, visible in the chat list
	idOldGroup  int64 = 3 // archived group
	idDave      int64 = 4 // direct, phone, saved draft "hi"
	idHidden    int64 = 5 // group, not in the visible chat list
	idUnreadble int64 = 6 // direct, phone, saved draft that cannot be read
	idTwinA     int64 = 7 // nameTwin, shares its name with idTwinB
	idTwinB     int64 = 8 // nameTwin
	idMarked    int64 = 9 // group "Zoë 🎉 \"Q\"", its row and title carry direction marks
)

const (
	nameAlice    = "Alice"
	nameDave     = "Dave"
	nameTwin     = "Twin"
	nameTeam     = "Team"
	nameSomebody = "Somebody"
	nameElse     = "Somebody Else"
	nameOldGroup = "Old Group"
	nameHidden   = "Hidden Group"
)

// Log names of fake calls used in several tests.
const (
	opPress  = "PressChatRow"
	opScroll = "ScrollRowIntoView"
	opSet    = "SetComposerValue"
)

// otherApp is the bundle id of an app that is not WhatsApp.
const otherApp = "com.example.Editor"

const (
	lrm = string(rune(0x200E))
	rlm = string(rune(0x200F))
)

type call struct {
	ui  int // which UI handle (0 for environment calls)
	op  string
	arg string
}

// fakeApp is a fake WhatsApp: one window shared by every UI handle opened on it.
type fakeApp struct {
	mu        sync.Mutex
	log       []call
	window    bool
	title     string
	composers map[string]string // message box text, by chat title
	mainRows  []string
	archRows  []string
	archived  bool              // the archived list is showing
	rowTitle  map[string]string // title a row opens, when it differs from the row
	linkTitle map[string]string // title the link opens, by phone digits
	lag       int               // ChatTitle reads before a navigation shows
	pending   string
	readDelay time.Duration
	setFilter func(string) string // what the box holds after a set
	afterRead func(a *fakeApp)    // runs after each ComposerValue read, to simulate the user switching chats
	errs      map[string]error    // injected errors, by op
	nextID    int
	titleN    int   // ChatTitle reads so far
	titleFail error // returned by every ChatTitle read after the first
	// restore is text WhatsApp restores into a chat's box when it opens, by
	// title; it lands after restoreReads ComposerValue reads of that chat.
	restore      map[string]string
	restoreReads int
	restoreSeen  map[string]int
	// shown is how many rows of a list are on screen (0: all of them), and
	// mainOff and archOff how far each list is scrolled, in rows.
	shown            int
	mainOff, archOff int
	scrollStuck      bool             // scrolling has no effect
	onScroll         func(a *fakeApp) // runs after each scroll
	onPress          func(a *fakeApp) // runs after each row press
	maxOff           int              // the furthest either list was scrolled
	// churnAfterPress makes a new chat arrive at the top of the main list on
	// every read once a row has been pressed, so the list never settles.
	churnAfterPress bool
	arrived         int
	// scrollLimit, when set, is a hard cap on scrolls: one more calls
	// fatal, so a loop that never ends fails the test instead of hanging it.
	scrollLimit int
	scrolls     int
	fatal       func(format string, args ...any)
	backTitle   string // the chat the Archived list's Back button switches to, if any
}

func (a *fakeApp) record(ui int, op, arg string) error {
	a.log = append(a.log, call{ui, op, arg})
	return a.errs[op]
}

func (a *fakeApp) navigate(title string) {
	if a.lag == 0 {
		a.title = title
		return
	}
	a.pending = title
}

func (a *fakeApp) ops() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, c := range a.log {
		out = append(out, c.op)
	}
	return out
}

func (a *fakeApp) called(op string) bool {
	for _, o := range a.ops() {
		if o == op {
			return true
		}
	}
	return false
}

type fakeUI struct {
	app *fakeApp
	id  int
}

func (u *fakeUI) Close() {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	_ = u.app.record(u.id, "Close", "")
}

func (u *fakeUI) HasWindow() bool {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	_ = u.app.record(u.id, "HasWindow", "")
	return u.app.window
}

func (u *fakeUI) ChatTitle() (string, error) {
	time.Sleep(u.app.readDelay)
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, "ChatTitle", ""); err != nil {
		return "", err
	}
	u.app.titleN++
	if u.app.titleFail != nil && u.app.titleN > 1 {
		return "", u.app.titleFail
	}
	if u.app.pending != "" {
		u.app.lag--
		if u.app.lag <= 0 {
			u.app.title, u.app.pending = u.app.pending, ""
		}
	}
	if u.app.title == "" {
		return "", fmt.Errorf("%w: no chat is open", ax.ErrNotFound)
	}
	return u.app.title, nil
}

func (u *fakeUI) ComposerValue() (string, error) {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, "ComposerValue", ""); err != nil {
		return "", err
	}
	if u.app.title == "" {
		return "", fmt.Errorf("%w: no message box, no chat is open", ax.ErrNotFound)
	}
	if r, ok := u.app.restore[u.app.title]; ok {
		if u.app.restoreSeen[u.app.title] >= u.app.restoreReads {
			u.app.composers[u.app.title] = r
			delete(u.app.restore, u.app.title)
		}
		u.app.restoreSeen[u.app.title]++
	}
	v := u.app.composers[u.app.title]
	if u.app.afterRead != nil {
		u.app.afterRead(u.app)
	}
	return v, nil
}

func (u *fakeUI) SetComposerValue(s string) error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, opSet, s); err != nil {
		return err
	}
	if u.app.setFilter != nil {
		s = u.app.setFilter(s)
	}
	u.app.composers[u.app.title] = s
	return nil
}

// list returns the list showing and a pointer to its scroll offset.
func (u *fakeUI) list() (rows []string, off *int) {
	if u.app.archived {
		return u.app.archRows, &u.app.archOff
	}
	return u.app.mainRows, &u.app.mainOff
}

// rows returns the rows on screen: the only ones WhatsApp exposes.
func (u *fakeUI) rows() []string {
	all, off := u.list()
	if u.app.shown == 0 {
		return all
	}
	end := min(*off+u.app.shown, len(all))
	return all[*off:end]
}

// ScrollRowIntoView models WhatsApp scrolling a partly hidden edge row fully
// into view: the last row on screen moves the list down one row, the first
// moves it up one. Only a row on screen can be scrolled to.
func (u *fakeUI) ScrollRowIntoView(name string) error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, opScroll, name); err != nil {
		return err
	}
	u.app.scrolls++
	if u.app.scrollLimit > 0 && u.app.scrolls > u.app.scrollLimit {
		u.app.fatal("more than %d scrolls: a scroll loop does not end", u.app.scrollLimit)
	}
	rows := u.rows()
	i := slices.Index(rows, name)
	if i < 0 {
		return fmt.Errorf("%w: chat row %q", ax.ErrNotFound, name)
	}
	all, off := u.list()
	switch {
	case u.app.scrollStuck:
	case i == len(rows)-1 && *off+len(rows) < len(all):
		*off++
	case i == 0 && *off > 0:
		*off--
	}
	u.app.maxOff = max(u.app.maxOff, *off)
	if u.app.onScroll != nil {
		u.app.onScroll(u.app)
	}
	return nil
}

func (u *fakeUI) VisibleChatRows() ([]string, error) {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, "VisibleChatRows", ""); err != nil {
		return nil, err
	}
	if u.app.churnAfterPress && slices.ContainsFunc(u.app.log, func(c call) bool { return c.op == opPress }) {
		u.app.arrived++
		u.app.mainRows = append([]string{fmt.Sprintf("New %d", u.app.arrived)}, u.app.mainRows...)
	}
	return append([]string(nil), u.rows()...), nil
}

func (u *fakeUI) PressChatRow(name string) error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, opPress, name); err != nil {
		return err
	}
	if u.app.onPress != nil {
		u.app.onPress(u.app)
	}
	n := 0
	for _, r := range u.rows() {
		if r == name {
			n++
		}
	}
	switch {
	case n == 0:
		return fmt.Errorf("%w: chat row %q", ax.ErrNotFound, name)
	case n > 1:
		return ax.ErrAmbiguous
	}
	title := name
	if t, ok := u.app.rowTitle[name]; ok {
		title = t
	}
	u.app.navigate(title)
	return nil
}

// PressArchivedBack models the Archived list's Back button: it returns to the
// main chat list, and backTitle, when set, models it also switching chats.
func (u *fakeUI) PressArchivedBack() error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, "PressArchivedBack", ""); err != nil {
		return err
	}
	if !u.app.archived {
		return fmt.Errorf("%w: archived back button", ax.ErrNotFound)
	}
	u.app.archived = false
	if u.app.backTitle != "" {
		u.app.title = u.app.backTitle
	}
	return nil
}

func (u *fakeUI) PressArchived() error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, "PressArchived", ""); err != nil {
		return err
	}
	if u.app.archived {
		return fmt.Errorf("%w: archived entry", ax.ErrNotFound)
	}
	u.app.archived = true
	return nil
}

// fakeChats stands in for the store.
type fakeChats struct {
	chats  map[int64]store.Chat
	phones map[int64]string
	drafts map[int64]string
	dErrs  map[int64]error
	msgs   []fakeMsg // every chat's messages, in ID order
	// afterSaved runs after each SavedDraft read, to model WhatsApp writing a
	// saved draft late.
	afterSaved func(f *fakeChats, id int64)
}

// fakeMsg is one message in fakeChats.
type fakeMsg struct {
	id, chatID int64
	fromMe     bool
	text       string
}

// receive adds a message to a chat, from the user when fromMe.
func (f *fakeChats) receive(chatID int64, fromMe bool, text string) {
	f.msgs = append(f.msgs, fakeMsg{id: int64(len(f.msgs) + 100), chatID: chatID, fromMe: fromMe, text: text})
}

func (f *fakeChats) LatestMessageID(_ context.Context, chatID int64) (int64, error) {
	var latest int64
	for _, m := range f.msgs {
		if m.chatID == chatID {
			latest = m.id
		}
	}
	return latest, nil
}

func (f *fakeChats) OutgoingTexts(_ context.Context, chatID, afterID int64) ([]string, error) {
	var out []string
	for _, m := range f.msgs {
		if m.chatID == chatID && m.fromMe && m.id > afterID {
			out = append(out, m.text)
		}
	}
	return out, nil
}

func (f *fakeChats) Chat(_ context.Context, id int64) (store.Chat, error) {
	c, ok := f.chats[id]
	if !ok {
		return store.Chat{}, store.ErrNotFound
	}
	return c, nil
}

func (f *fakeChats) FindChats(_ context.Context, name string) ([]store.Chat, error) {
	var out []store.Chat
	for _, c := range f.chats {
		if strings.Contains(strings.ToLower(c.Name), strings.ToLower(name)) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeChats) PhoneNumber(_ context.Context, id int64) (string, error) {
	if p, ok := f.phones[id]; ok {
		return p, nil
	}
	return "", store.ErrNoPhone
}

func (f *fakeChats) SavedDraft(_ context.Context, id int64) (string, error) {
	saved, err := f.drafts[id], f.dErrs[id]
	if f.afterSaved != nil {
		f.afterSaved(f, id)
	}
	return saved, err
}

type harness struct {
	d     *Drafter
	app   *fakeApp
	chats *fakeChats
	env   *Env
	front string
	idle  float64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{front: otherApp, idle: 0}
	h.app = &fakeApp{
		window:      true,
		title:       nameSomebody,
		composers:   map[string]string{},
		mainRows:    []string{nameSomebody, nameAlice, nameTeam, nameDave, nameTwin, nameTwin, lrm + "Zoë 🎉 \"Q\"" + lrm},
		archRows:    []string{nameOldGroup},
		rowTitle:    map[string]string{},
		linkTitle:   map[string]string{"447700900001": nameAlice, "447700900004": nameDave, "447700900006": "Unreadable"},
		errs:        map[string]error{},
		restore:     map[string]string{},
		restoreSeen: map[string]int{},
	}
	h.chats = &fakeChats{
		chats: map[int64]store.Chat{
			idAlice:     {ID: idAlice, Name: nameAlice, Type: store.TypeDirect},
			idTeam:      {ID: idTeam, Name: nameTeam, Type: store.TypeGroup},
			idOldGroup:  {ID: idOldGroup, Name: nameOldGroup, Type: store.TypeGroup, Archived: true},
			idDave:      {ID: idDave, Name: nameDave, Type: store.TypeDirect},
			idHidden:    {ID: idHidden, Name: nameHidden, Type: store.TypeGroup},
			idUnreadble: {ID: idUnreadble, Name: "Unreadable", Type: store.TypeDirect},
			idTwinA:     {ID: idTwinA, Name: nameTwin, Type: store.TypeGroup},
			idTwinB:     {ID: idTwinB, Name: nameTwin, Type: store.TypeGroup},
			idMarked:    {ID: idMarked, Name: "Zoë 🎉 \"Q\"", Type: store.TypeGroup},
		},
		phones: map[int64]string{idAlice: "447700900001", idDave: "447700900004", idUnreadble: "447700900006"},
		drafts: map[int64]string{idDave: "hi"},
		dErrs:  map[int64]error{idUnreadble: store.ErrUnreadableDraft},
	}
	h.env = &Env{
		OpenUI: func() (UI, error) {
			h.app.mu.Lock()
			defer h.app.mu.Unlock()
			h.app.nextID++
			return &fakeUI{app: h.app, id: h.app.nextID}, nil
		},
		Frontmost:   func() string { return h.front },
		IdleSeconds: func() (float64, error) { return h.idle, nil },
		OpenLink: func(digits string) error {
			h.app.mu.Lock()
			defer h.app.mu.Unlock()
			_ = h.app.record(0, "OpenLink", digits)
			h.app.navigate(h.app.linkTitle[digits])
			return nil
		},
		LockPath:      filepath.Join(t.TempDir(), "state", "draft.lock"),
		PollEvery:     time.Millisecond,
		Timeout:       200 * time.Millisecond,
		IdleThreshold: 3 * time.Minute,
		Settle:        50 * time.Millisecond,
		SaveSettle:    saveSettle,
		ScrollFor:     time.Minute,
		SavedRecheck:  time.Millisecond,
		// Never seen in front, so other chats can be opened; the queue
		// harness runs this record on its own clock.
		front: &foreground{now: time.Now},
	}
	h.d = &Drafter{chats: h.chats, env: *h.env}
	return h
}

// draft runs one draft with the harness's current environment.
func (h *harness) draft(id int64, text string) (Outcome, error) {
	h.d.env = *h.env
	return h.d.Draft(context.Background(), id, text)
}

// navigated reports whether anything that can change the open chat was called.
func (h *harness) navigated() bool {
	return h.app.called("OpenLink") || h.app.called(opPress) || h.app.called("PressArchived")
}

func TestHappyPathVerified(t *testing.T) {
	h := newHarness(t)
	h.app.lag = 3 // the title updates a moment after the link opens
	out, err := h.draft(idAlice, "hello Alice")
	require.NoError(t, err)
	assert.Equal(t, Outcome{ChatID: idAlice, ChatName: nameAlice, Text: "hello Alice", Verified: true}, out)
	assert.Equal(t, "hello Alice", h.app.composers[nameAlice])
	assert.Empty(t, h.app.composers[nameSomebody], "other chats untouched")
	assert.True(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opPress))
	assert.True(t, h.app.called("Close"), "the UI handle is closed")
}

func TestHappyPathWithRealStore(t *testing.T) {
	s, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := newHarness(t)
	h.d = New(s, *h.env)
	out, err := h.draft(storetest.ChatDirect, "hi")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.Equal(t, nameAlice, out.ChatName)
}

func TestOpenChatUsesLiveBoxNotLink(t *testing.T) {
	h := newHarness(t)
	h.app.title = lrm + nameDave
	out, err := h.draft(idDave, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.False(t, h.navigated(), "an already-open chat is not navigated to")
}

func TestRefusesWithoutWindowBeforeNavigating(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam, idOldGroup} {
		h := newHarness(t)
		h.app.window = false
		_, err := h.draft(id, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "open a WhatsApp window")
		assert.False(t, h.navigated(), "chat %d: navigated without a window", id)
		assert.False(t, h.app.called(opSet))
	}
}

func TestRefusesWhenFrontmostAndActive(t *testing.T) {
	h := newHarness(t)
	h.front = ax.BundleID
	h.idle = 10
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "try again")
	assert.False(t, h.navigated())
	assert.False(t, h.app.called(opSet))
}

func TestRefusesWhenIdleUnreadableAndFrontmost(t *testing.T) {
	h := newHarness(t)
	h.front = ax.BundleID
	h.env.IdleSeconds = func() (float64, error) { return 0, errors.New("no ioreg") }
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.False(t, h.navigated())
}

// TestFrontmostButIdlePlacesOnlyInTheOpenChat: with WhatsApp in front and the Mac idle past the
// idle window, a draft for the chat already open is placed, and one for any other chat waits:
// no chat is ever switched under a user who may be reading or watching something in WhatsApp.
func TestFrontmostButIdlePlacesOnlyInTheOpenChat(t *testing.T) {
	for _, front := range []string{ax.BundleID, ""} { // "": cannot be determined, may be WhatsApp
		h := newHarness(t)
		h.front, h.idle = front, 600
		h.app.title = nameAlice
		out, err := h.draft(idAlice, "x")
		require.NoError(t, err, "front %q", front)
		assert.True(t, out.Verified)
		assert.False(t, h.navigated())

		h = newHarness(t)
		h.front, h.idle = front, 600
		_, err = h.draft(idAlice, "x")
		require.ErrorIs(t, err, ErrInUse, "front %q", front)
		require.ErrorIs(t, err, errNavigationWaits)
		assert.Contains(t, err.Error(), "would open another chat")
		assert.False(t, h.navigated(), "front %q: navigated while WhatsApp is in front", front)
		assert.False(t, h.app.called(opSet))
	}
}

// TestUserComesBackJustBeforeTheWrite: WhatsApp is in front with the chat open and the Mac idle,
// but the user starts using the Mac after the box was checked empty. The draft is not written:
// the in-use check runs again right before the write.
func TestUserComesBackJustBeforeTheWrite(t *testing.T) {
	h := newHarness(t)
	h.front, h.idle = ax.BundleID, 600
	h.app.title = nameAlice
	h.env.IdleSeconds = func() (float64, error) {
		h.app.mu.Lock()
		defer h.app.mu.Unlock()
		reads := 0
		for _, c := range h.app.log {
			if c.op == "ComposerValue" {
				reads++
			}
		}
		if reads >= 3 { // the user starts typing once the settle window's reads are under way
			return 0, nil
		}
		return 600, nil
	}
	_, err := h.draft(idAlice, "x")
	require.ErrorIs(t, err, ErrInUse)
	assert.False(t, h.app.called(opSet), "nothing is written once the user is back")
}

// TestTextArrivingJustBeforeTheWriteRefuses: text that lands in the box after the settle window's
// last read, and before the write, is seen by one last read and left alone.
func TestTextArrivingJustBeforeTheWriteRefuses(t *testing.T) {
	h := newHarness(t)
	h.app.title = nameAlice
	h.env.Settle = 0 // one read in the settle window, so the next read is the last look
	h.app.restore = map[string]string{nameAlice: "the user's own words"}
	h.app.restoreReads = 1
	_, err := h.draft(idAlice, "x")
	require.ErrorIs(t, err, ErrBoxHasText)
	assert.False(t, h.app.called(opSet), "the user's text is not written over")
}

func TestUnknownFrontmostTreatedAsWhatsApp(t *testing.T) {
	h := newHarness(t)
	h.front = ""
	h.idle = 10
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "try again")
	assert.False(t, h.navigated())
}

func TestRefusesWhenSavedDraftExists(t *testing.T) {
	h := newHarness(t)
	_, err := h.draft(idDave, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsent draft")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
}

func TestRefusesWhenSavedDraftUnreadable(t *testing.T) {
	h := newHarness(t)
	_, err := h.draft(idUnreadble, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsent draft")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
}

func TestRefusesWhenComposerHasText(t *testing.T) {
	h := newHarness(t)
	h.app.composers[nameTeam] = "the user's half-written reply"
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already has text")
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, "the user's half-written reply", h.app.composers[nameTeam])
}

func TestRefusesDuplicateNames(t *testing.T) {
	h := newHarness(t)
	_, err := h.draft(idTwinA, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "7")
	assert.Contains(t, err.Error(), "8")
	assert.False(t, h.app.called("HasWindow"), "refused before touching WhatsApp")
	assert.False(t, h.navigated())
}

func TestTitleTimeoutLeavesComposerAlone(t *testing.T) {
	h := newHarness(t)
	h.app.linkTitle["447700900001"] = nameElse // the link opens the wrong chat
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not open")
	ops := h.app.ops()
	assert.Less(t, lastIndexOf(ops, "ComposerValue"), indexOf(ops, "OpenLink"), "box read after the failed navigation: %v", ops)
	assert.False(t, h.app.called(opSet))
}

func TestTitleMatchIgnoresDirectionMarks(t *testing.T) {
	h := newHarness(t)
	name := "Zoë 🎉 \"Q\""
	h.app.rowTitle[lrm+name+lrm] = rlm + " " + name + lrm + " "
	out, err := h.draft(idMarked, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)

	// Exact otherwise: a different character is a different chat.
	h = newHarness(t)
	h.app.rowTitle[lrm+name+lrm] = "Zoe 🎉 \"Q\""
	_, err = h.draft(idMarked, "x")
	require.Error(t, err)
	assert.False(t, h.app.called(opSet))
}

func TestArchivedGroupPressesArchivedThenRow(t *testing.T) {
	h := newHarness(t)
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	ops := h.app.ops()
	ia, ir := indexOf(ops, "PressArchived"), indexOf(ops, opPress)
	require.GreaterOrEqual(t, ia, 0)
	require.Greater(t, ir, ia, "Archived is pressed before the row: %v", ops)
	assert.False(t, h.app.called("OpenLink"))
}

func TestNotVisibleGroupError(t *testing.T) {
	h := newHarness(t)
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list; open or pin it and ask again")
	assert.False(t, h.app.called(opSet))
}

func TestAmbiguousRowRefuses(t *testing.T) {
	h := newHarness(t)
	h.app.errs[opPress] = ax.ErrAmbiguous
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than one")
	assert.False(t, h.app.called(opSet))
}

func TestReadBackMismatchIsError(t *testing.T) {
	h := newHarness(t)
	h.app.setFilter = func(s string) string { return s[:len(s)-1] }
	_, err := h.draft(idTeam, "hello")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"hell"`)
	n := 0
	for _, o := range h.app.ops() {
		if o == opSet {
			n++
		}
	}
	assert.Equal(t, 1, n, "no retry that could compound")
}

func TestWindowChurnReportedAsChange(t *testing.T) {
	h := newHarness(t)
	h.app.errs["ComposerValue"] = fmt.Errorf("%w: %w", ax.ErrNotRunning, ax.AXError(-25202))
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WhatsApp's window changed while drafting; try again")
	assert.NotContains(t, err.Error(), "not running")
	assert.False(t, h.app.called(opSet))
}

func TestErrorsNameTheFix(t *testing.T) {
	cases := []struct {
		name string
		set  func(h *harness)
		id   int64
		want string
	}{
		{"not running", func(h *harness) {
			h.env.OpenUI = func() (UI, error) { return nil, ax.ErrNotRunning }
		}, idAlice, "open WhatsApp"},
		{"not trusted", func(h *harness) {
			h.env.OpenUI = func() (UI, error) { return nil, ax.ErrNotTrusted }
		}, idAlice, "grant Accessibility to the app that runs your MCP client"},
		{"no window", func(h *harness) { h.app.window = false }, idAlice, "open a WhatsApp window"},
		{"active", func(h *harness) { h.front, h.idle = ax.BundleID, 1 }, idAlice, "try again"},
		{"saved draft", func(*harness) {}, idDave, "send or clear it"},
		{"composer", func(h *harness) { h.app.composers[nameTeam] = "x" }, idTeam, "send or clear it"},
		{"duplicate", func(*harness) {}, idTwinA, "rename one"},
		{"unknown chat", func(*harness) {}, 999, "list_chats"},
		{"not visible", func(*harness) {}, idHidden, "open or pin it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			c.set(h)
			_, err := h.draft(c.id, "x")
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

// TestNotTrustedNamesThePermissionHint: the server that runs the drafter knows who holds the drafting
// permission and what macOS calls it, so its hint replaces the default advice, whichever call failed.
// The draft is still refused, and nothing in WhatsApp is touched.
func TestNotTrustedNamesThePermissionHint(t *testing.T) {
	const hint = "grant the drafting permission to the test launcher"
	for name, set := range map[string]func(h *harness){
		"open": func(h *harness) { h.env.OpenUI = func() (UI, error) { return nil, ax.ErrNotTrusted } },
		"later call": func(h *harness) {
			h.app.errs = map[string]error{"ChatTitle": ax.ErrNotTrusted}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			set(h)
			h.env.PermissionHint = hint
			_, err := h.draft(idAlice, "x")
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrUnavailable)
			assert.Contains(t, err.Error(), hint)
			assert.NotContains(t, err.Error(), "the app that runs your MCP client")
			assert.False(t, h.app.called(opSet))
		})
	}
}

func TestRefusesEmptyText(t *testing.T) {
	h := newHarness(t)
	_, err := h.draft(idTeam, "")
	require.Error(t, err)
	assert.False(t, h.app.called("HasWindow"))
}

func TestLockSerialises(t *testing.T) {
	h := newHarness(t)
	h.app.readDelay = 2 * time.Millisecond
	h.app.lag = 2
	h.env.Timeout = 5 * time.Second
	h.d.env = *h.env
	// All three open by row: each draft leaves its text in the open chat's box, and the link
	// path rightly refuses while the open box has text (TestLinkPathRefusesWhenOpenBoxHasText).
	delete(h.chats.phones, idAlice)
	ids := []int64{idAlice, idTeam, idMarked}
	var wg sync.WaitGroup
	errs := make([]error, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.d.Draft(context.Background(), id, fmt.Sprintf("draft %d", id))
		}()
	}
	wg.Wait()
	// Every UI call made under the lock (all but the window checks and Close)
	// must come from one handle at a time: once a handle's run is interrupted
	// by another's, it never appears again.
	h.app.mu.Lock()
	finished := map[int]bool{}
	last := -1
	for _, c := range h.app.log {
		// HasWindow and VisibleChatRows are the guard's calls, which also run
		// before the lock is taken.
		if c.ui == 0 || c.op == "HasWindow" || c.op == "VisibleChatRows" || c.op == "Close" {
			continue
		}
		if c.ui != last {
			if !assert.False(t, finished[c.ui], "handle %d resumed after another handle ran: interleaved", c.ui) {
				break
			}
			if last != -1 {
				finished[last] = true
			}
			last = c.ui
		}
	}
	h.app.mu.Unlock()
	for i, err := range errs {
		require.NoError(t, err, "draft %d", ids[i])
	}
}

func TestLockReleasedAfterRefusal(t *testing.T) {
	h := newHarness(t)
	h.app.composers[nameTeam] = "busy"
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	out, err := h.draft(idMarked, "y") // by row: Team's box still has text, which the link path refuses
	require.NoError(t, err)
	assert.True(t, out.Verified)
}

func lastIndexOf(xs []string, x string) int {
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i] == x {
			return i
		}
	}
	return -1
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

func TestParseIdle(t *testing.T) {
	secs, err := parseIdle([]byte("    | |     \"HIDIdleTime\" = 37320589458\n"))
	require.NoError(t, err)
	assert.InDelta(t, 37.320589458, secs, 1e-9)
	_, err = parseIdle([]byte("nothing here"))
	require.Error(t, err)
}

func TestChatSwitchBeforeSetRefuses(t *testing.T) {
	h := newHarness(t)
	h.app.afterRead = func(a *fakeApp) { a.title = nameSomebody } // switched right after the empty-box check
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "switched")
	assert.False(t, h.app.called(opSet))
	assert.Empty(t, h.app.composers[nameSomebody])
}

func TestChatSwitchAfterSetReported(t *testing.T) {
	h := newHarness(t)
	h.app.afterRead = func(a *fakeApp) {
		for _, c := range a.log {
			if c.op == opSet { // the read-back
				a.title = nameSomebody
			}
		}
	}
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "switched")
	assert.True(t, h.app.called(opSet), "the switch must come after the set to test the post-set check")
}

func TestRefusesWhenChatListMissing(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam, idOldGroup} {
		h := newHarness(t)
		h.app.errs["VisibleChatRows"] = fmt.Errorf("%w: ChatListView_TableView", ax.ErrNotFound)
		_, err := h.draft(id, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(),
			"WhatsApp isn't showing its chat list (it may be locked or on another screen); open or unlock it and ask again")
		assert.False(t, h.navigated(), "chat %d: navigated while the chat list was missing", id)
		assert.False(t, h.app.called("ChatTitle"))
		assert.False(t, h.app.called(opSet))
	}
}

func TestRefusesWhenChatListEmpty(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = nil
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isn't showing its chat list")
	assert.False(t, h.navigated())
}

func TestOpenLinkUsesBackgroundFlag(t *testing.T) {
	var argv []string
	run := func(name string, args ...string) ([]byte, error) {
		argv = append([]string{name}, args...)
		return nil, nil
	}
	require.NoError(t, openLinkWith(run, "447700900001"))
	assert.Equal(t, []string{"/usr/bin/open", "-g", "whatsapp://send?phone=447700900001"}, argv)

	argv = nil
	for _, bad := range []string{"", "44 77", "447&text=hi", "+44"} {
		require.Error(t, openLinkWith(run, bad), bad)
	}
	assert.Nil(t, argv, "nothing runs for a number that is not digits only")
}

func TestTitleTimeoutChurnWording(t *testing.T) {
	h := newHarness(t)
	h.app.linkTitle["447700900001"] = nameSomebody // never reaches Alice
	h.app.titleFail = fmt.Errorf("%w: %w", ax.ErrNotRunning, ax.AXError(-25202))
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WhatsApp's window changed while drafting")
	assert.NotContains(t, err.Error(), "not running")
	assert.False(t, h.app.called(opSet))
}

func TestRowPathRefusesWhenSavedDraftExists(t *testing.T) {
	for _, id := range []int64{idTeam, idOldGroup} {
		h := newHarness(t)
		h.chats.drafts[id] = "the user's group draft"
		_, err := h.draft(id, "x")
		require.Error(t, err, "chat %d", id)
		assert.Contains(t, err.Error(), "unsent draft")
		assert.Contains(t, err.Error(), "send or clear it")
		assert.False(t, h.navigated(), "chat %d: navigated despite a saved draft", id)
		assert.False(t, h.app.called(opSet))
	}
}

func TestRowPathRefusesWhenSavedDraftUnreadable(t *testing.T) {
	h := newHarness(t)
	h.chats.dErrs[idTeam] = store.ErrUnreadableDraft
	_, err := h.draft(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsent draft")
	assert.False(t, h.navigated())
	assert.False(t, h.app.called(opSet))
}

// TestLaggingDraftRestoreIsNotOverwritten models WhatsApp restoring a chat's
// saved draft into the box a moment after the title changes, when the store
// has not caught up (no saved draft in ZSAVEDINPUT). Whenever the restore
// lands within the settle window, the draft must refuse without setting.
func TestLaggingDraftRestoreIsNotOverwritten(t *testing.T) {
	for _, n := range []int{1, 2, 3, 5, 10} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			h := newHarness(t)
			h.app.restore[nameTeam] = "the user's restored text"
			h.app.restoreReads = n
			// A settle window far longer than these lags need (ten 1 ms polls), so the restore
			// lands inside it even on a loaded machine. It costs no time when the check works:
			// waitEmpty returns as soon as it reads the restored text.
			h.env.Settle = 5 * time.Second
			out, err := h.draft(idTeam, "x")
			require.Error(t, err)
			assert.False(t, out.Verified)
			assert.Contains(t, err.Error(), "already has text")
			assert.False(t, h.app.called(opSet), "set over a restoring draft")
			assert.Equal(t, "the user's restored text", h.app.composers[nameTeam])
		})
	}
}

// TestRefusesStatusAndBroadcastSessions: neither is a chat the user can type into, and their
// names shadow real chats ("Alice" here), so drafting refuses them before touching WhatsApp,
// and they do not make a real chat's name look shared.
func TestRefusesStatusAndBroadcastSessions(t *testing.T) {
	s, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	for _, id := range []int64{storetest.ChatStatus, storetest.ChatStatusBroadcast, storetest.ChatBroadcastList} {
		h := newHarness(t)
		h.d = New(s, *h.env)
		_, err := h.draft(id, "x")
		require.Error(t, err, "chat %d", id)
		assert.Contains(t, err.Error(), "not a chat")
		assert.False(t, h.app.called("HasWindow"), "chat %d: touched WhatsApp", id)
	}
}

// TestIdleSecondsRunsIoregByAbsolutePath: a PATH entry ahead of /usr/sbin must not be able to
// stand in for ioreg and report the Mac idle while the user is using it.
func TestIdleSecondsRunsIoregByAbsolutePath(t *testing.T) {
	var argv []string
	run := func(name string, args ...string) ([]byte, error) {
		argv = append([]string{name}, args...)
		return []byte(`"HIDIdleTime" = 5000000000`), nil
	}
	secs, err := idleSecondsWith(run)
	require.NoError(t, err)
	assert.InDelta(t, 5.0, secs, 1e-9)
	assert.Equal(t, []string{"/usr/sbin/ioreg", "-c", "IOHIDSystem", "-d", "4"}, argv)
}

// TestLinkPathRefusesWhenOpenBoxHasText: text the user is typing in the open chat may not be in
// ZSAVEDINPUT yet, and the link can target that very chat (its title need not match the stored
// name), which would wipe it. So the link is not opened while the open chat's box has text.
func TestLinkPathRefusesWhenOpenBoxHasText(t *testing.T) {
	h := newHarness(t)
	h.app.title = "Alice (work)"
	h.app.composers["Alice (work)"] = "the user half-way through a reply"
	h.app.linkTitle["447700900001"] = "Alice (work)"
	_, err := h.draft(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has text")
	assert.Contains(t, err.Error(), "send or clear it")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, "the user half-way through a reply", h.app.composers["Alice (work)"])
}

func TestLinkPathProceedsWhenNoChatIsOpen(t *testing.T) {
	h := newHarness(t)
	h.app.title = ""
	h.app.lag = 2
	out, err := h.draft(idAlice, "hello")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.True(t, h.app.called("OpenLink"))
}

// TestGuardsRecheckedUnderTheLock: the checks can go stale while another draft holds the lock,
// so they run again once it is taken. Here the first check passes and the situation changes
// before the locked one: the user brings WhatsApp forward, or closes its window.
func TestGuardsRecheckedUnderTheLock(t *testing.T) {
	t.Run("WhatsApp became active", func(t *testing.T) {
		h := newHarness(t)
		h.idle = 5
		calls := 0
		h.env.Frontmost = func() string {
			calls++
			if calls == 1 {
				return otherApp
			}
			return ax.BundleID
		}
		_, err := h.draft(idAlice, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "WhatsApp is the frontmost app")
		assert.Equal(t, 2, calls, "checked before and under the lock")
		assert.False(t, h.navigated())
		assert.False(t, h.app.called(opSet))
	})
	t.Run("window closed", func(t *testing.T) {
		h := newHarness(t)
		h.env.Frontmost = func() string {
			h.app.window = false // closes after the first check has read it
			return otherApp
		}
		_, err := h.draft(idTeam, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "open a WhatsApp window")
		assert.False(t, h.navigated())
		assert.False(t, h.app.called(opSet))
	})
}

// longList returns n filler chat names followed by extra.
func longList(n int, extra ...string) []string {
	var rows []string
	for i := range n {
		rows = append(rows, fmt.Sprintf("Filler %d", i))
	}
	return append(rows, extra...)
}

// pressed returns the argument of every PressChatRow call.
func (a *fakeApp) pressed() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, c := range a.log {
		if c.op == opPress {
			out = append(out, c.arg)
		}
	}
	return out
}

// TestScrollsToGroupBelowTheVisibleRows: a group whose row is scrolled out of view is brought
// into view by scrolling the chat list, its row alone is pressed, and the list is scrolled back.
func TestScrollsToGroupBelowTheVisibleRows(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden, "Filler after")
	h.app.shown = 8
	out, err := h.draft(idHidden, "hello group")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.Equal(t, "hello group", h.app.composers[nameHidden])
	assert.Equal(t, []string{nameHidden}, h.app.pressed(), "only the chat's row is pressed")
	assert.True(t, h.app.called(opScroll))
	assert.Equal(t, 0, h.app.mainOff, "the chat list is scrolled back to where it was")
}

// TestScrollsToGroupFarDownALongList: a chat hundreds of rows down, as in a busy account with
// hundreds of chats, is reached and drafted into, and the list is scrolled back.
func TestScrollsToGroupFarDownALongList(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(900, nameHidden, "Filler after")
	h.app.shown = 8
	out, err := h.draft(idHidden, "hello group")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.Equal(t, []string{nameHidden}, h.app.pressed(), "only the chat's row is pressed")
	assert.Equal(t, 0, h.app.mainOff, "the chat list is scrolled back to where it was")
}

// TestScrollBackReturnsToAnEarlierPosition: the list was not at its top, so scrolling back stops
// where the user left it, not at the top.
func TestScrollBackReturnsToAnEarlierPosition(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden)
	h.app.shown = 8
	h.app.mainOff = 5
	_, err := h.draft(idHidden, "x")
	require.NoError(t, err)
	assert.Equal(t, 5, h.app.mainOff)
}

// TestScrollToMissingChatStopsAtTheEnd: a chat that is not in the list at all is looked for
// down to the end of the list, then refused as not visible, with the list scrolled back.
func TestScrollToMissingChatStopsAtTheEnd(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30)
	h.app.shown = 8
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list")
	assert.Empty(t, h.app.pressed(), "nothing is pressed")
	assert.Equal(t, 30-8, h.app.maxOff, "the list is searched to its end")
	assert.Equal(t, 0, h.app.mainOff, "the chat list is scrolled back")
	assert.False(t, h.app.called(opSet))
}

// TestScrollThatDoesNothingRefuses: if WhatsApp ignores the scroll, drafting refuses as before
// after one try rather than looping.
func TestScrollThatDoesNothingRefuses(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden)
	h.app.shown = 8
	h.app.scrollStuck = true
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list")
	assert.Empty(t, h.app.pressed())
	n := 0
	for _, o := range h.app.ops() {
		if o == opScroll {
			n++
		}
	}
	assert.Equal(t, 1, n, "a list that does not move is not scrolled again")
}

// TestScrollStopsAtTheStepLimit: a list that keeps changing without ever showing the chat (new
// chats arriving, say) is not scrolled forever.
func TestScrollStopsAtTheStepLimit(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(maxScrollSteps * 3)
	h.app.shown = 8
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list")
	assert.Equal(t, maxScrollSteps, h.app.maxOff, "scrolled down exactly the step limit")
	assert.Equal(t, 0, h.app.mainOff, "the chat list is scrolled back")
}

// TestScrollStopsAtTheTimeLimit: a list so long that the step limit is far away still stops
// scrolling down once ScrollFor has passed, refuses as not visible, and scrolls back.
func TestScrollStopsAtTheTimeLimit(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(maxScrollSteps * 3)
	h.app.shown = 8
	h.env.ScrollFor = 50 * time.Millisecond
	h.app.onScroll = func(*fakeApp) { time.Sleep(5 * time.Millisecond) }
	start := time.Now()
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list")
	assert.Positive(t, h.app.maxOff, "it scrolled before the limit")
	assert.Less(t, h.app.maxOff, maxScrollSteps/10, "it stopped long before the step limit")
	assert.Less(t, time.Since(start), 2*time.Second, "the draft call returned promptly")
}

// TestScrollBackStopsAtTheTimeLimit: scrolling back is best effort and bounded in time too, so a
// list that moves back slowly is left where it is rather than holding the drafting lock.
func TestScrollBackStopsAtTheTimeLimit(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(60, nameHidden)
	h.app.shown = 8
	h.env.ScrollFor = 500 * time.Millisecond
	down := true
	h.app.onScroll = func(a *fakeApp) {
		if a.mainOff >= a.maxOff && down {
			return // scrolling down is fast
		}
		down = false
		time.Sleep(20 * time.Millisecond) // scrolling back is slow
	}
	_, err := h.draft(idHidden, "x")
	require.NoError(t, err)
	assert.Positive(t, h.app.mainOff, "scrolling back stopped before reaching the top")
	assert.Less(t, h.app.mainOff, h.app.maxOff, "it did scroll back some of the way")
}

// TestScrollStopsWhenTheUserComesToWhatsApp: if the user brings WhatsApp forward and uses it
// mid-scroll, drafting stops at once, presses nothing, and does not scroll under them.
func TestScrollStopsWhenTheUserComesToWhatsApp(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden)
	h.app.shown = 8
	h.idle = 5
	h.app.onScroll = func(a *fakeApp) {
		if a.mainOff == 3 {
			h.front = ax.BundleID
		}
	}
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WhatsApp is the frontmost app")
	assert.Empty(t, h.app.pressed())
	assert.Equal(t, 3, h.app.mainOff, "no scrolling once the user is in WhatsApp")
	assert.False(t, h.app.called(opSet))
}

// TestScrollRefusesTwoRowsWithTheName: rows found by scrolling get the same uniqueness check
// as rows already on screen.
func TestScrollRefusesTwoRowsWithTheName(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(20, nameHidden, nameHidden)
	h.app.shown = 8
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than one")
	assert.Empty(t, h.app.pressed())
	assert.Equal(t, 0, h.app.mainOff, "the chat list is scrolled back")
}

// TestScrollsTheArchivedList: an archived group scrolled out of the Archived list is reached by
// opening Archived, then scrolling that list.
func TestScrollsTheArchivedList(t *testing.T) {
	h := newHarness(t)
	h.app.archRows = longList(25, nameOldGroup)
	h.app.shown = 8
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.Equal(t, []string{nameOldGroup}, h.app.pressed())
	ops := h.app.ops()
	assert.Less(t, indexOf(ops, "PressArchived"), indexOf(ops, opScroll), "Archived is opened before scrolling: %v", ops)
	assert.Equal(t, 0, h.app.archOff, "the archived list is scrolled back")
	assert.Equal(t, 0, h.app.mainOff, "the main list is not scrolled")
}

// TestScrollErrorStops: a failed scroll ends the search with an error that says what failed, and
// nothing is pressed.
func TestScrollErrorStops(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden)
	h.app.shown = 8
	n := 0
	h.app.onScroll = func(a *fakeApp) {
		n++
		if n == 3 {
			a.errs[opScroll] = ax.AXError(-25204)
		}
	}
	_, err := h.draft(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scroll the chat list")
	assert.Empty(t, h.app.pressed())
	assert.False(t, h.app.called(opSet))
}

// TestVisibleRowIsNotScrolledTo: a row already on screen is pressed without any scrolling.
func TestVisibleRowIsNotScrolledTo(t *testing.T) {
	h := newHarness(t)
	h.app.shown = 4
	_, err := h.draft(idTeam, "x")
	require.NoError(t, err)
	assert.False(t, h.app.called(opScroll))
}

// TestScrollBackStopsWhenTheUserComesToWhatsApp: scrolling back is not done under a user who has
// come to WhatsApp after the chat's row was pressed.
func TestScrollBackStopsWhenTheUserComesToWhatsApp(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden, "Filler after")
	h.app.shown = 8
	h.idle = 5
	h.app.onScroll = func(a *fakeApp) {
		if slices.ContainsFunc(a.log, func(c call) bool { return c.op == opPress }) { // a.mu is held
			h.front = ax.BundleID // arrives during the first scroll back
		}
	}
	_, err := h.draft(idHidden, "x")
	// The scroll back runs once the row is pressed, before the text is written, so the user
	// is back before the write and the draft is not written under them.
	require.ErrorIs(t, err, ErrInUse)
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, h.app.maxOff-1, h.app.mainOff, "one scroll back, then none once the user is in WhatsApp")
}

// TestScrollBackIsBoundedOnAListThatNeverSettles: if the list keeps changing while it is scrolled
// back (new chats arriving at the top), so the row that was first never comes back to the top,
// scrolling back stops after twice as many scrolls as the search took.
func TestScrollBackIsBoundedOnAListThatNeverSettles(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30, nameHidden, "Filler after")
	h.app.shown = 8
	h.app.churnAfterPress = true
	h.app.scrollLimit, h.app.fatal = 1000, t.Fatalf
	out, err := h.draft(idHidden, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	down, back := 0, 0
	for _, c := range h.app.log {
		switch c.op {
		case opPress:
			down, back = back, 0 // scrolls so far were the search
		case opScroll:
			back++
		}
	}
	require.Positive(t, down)
	assert.Equal(t, 2*down, back, "scroll back stops at twice the search's scrolls")
}

// TestArchivedChatReturnsToTheChatList: after opening the Archived list to reach a chat, drafting
// goes back to the main chat list. It does so straight after pressing the chat's row, before the
// title and message box checks, so those checks cover anything going back changes.
func TestArchivedChatReturnsToTheChatList(t *testing.T) {
	h := newHarness(t)
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.False(t, h.app.archived, "the main chat list is showing again")
	ops := h.app.ops()
	ir, ib, is := indexOf(ops, "PressChatRow"), indexOf(ops, "PressArchivedBack"), indexOf(ops, "SetComposerValue")
	require.GreaterOrEqual(t, ib, 0, "Back was not pressed: %v", ops)
	assert.Less(t, ir, ib, "Back after the row: %v", ops)
	assert.Less(t, ib, is, "Back before the draft is placed: %v", ops)
	assert.Less(t, lastIndexOf(ops, "PressArchivedBack"), lastIndexOf(ops, "ChatTitle"), "the title is checked after Back: %v", ops)
}

// TestArchivedChatNotFoundStillReturns: when the chat's row is not in the Archived list either,
// drafting refuses and still goes back to the main chat list.
func TestArchivedChatNotFoundStillReturns(t *testing.T) {
	h := newHarness(t)
	h.app.archRows = []string{"Someone Else"}
	_, err := h.draft(idOldGroup, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible")
	assert.False(t, h.app.archived, "the main chat list is showing again")
	assert.False(t, h.app.called("PressChatRow"))
}

// TestArchivedListLeftAsTheUserHadIt: drafting goes back only from an Archived list it opened
// itself. If the user already had it open, it is left open.
func TestArchivedListLeftAsTheUserHadIt(t *testing.T) {
	h := newHarness(t)
	h.app.archived = true
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	assert.True(t, h.app.archived)
	assert.False(t, h.app.called("PressArchived"))
	assert.False(t, h.app.called("PressArchivedBack"))
}

// TestNoBackForChatsNotReachedThroughArchived: chats opened by link or from the main list never
// press Back.
func TestNoBackForChatsNotReachedThroughArchived(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam} {
		h := newHarness(t)
		_, err := h.draft(id, "x")
		require.NoError(t, err)
		assert.False(t, h.app.called("PressArchivedBack"), "chat %d", id)
	}
}

// TestBackFailureDoesNotStopTheDraft: going back is best effort; if Back cannot be pressed the
// draft is still placed and verified, with the Archived list left showing.
func TestBackFailureDoesNotStopTheDraft(t *testing.T) {
	h := newHarness(t)
	h.app.errs["PressArchivedBack"] = fmt.Errorf("%w: archived back button", ax.ErrNotFound)
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
}

// TestBackThatSwitchesChatsIsCaught: if going back also switched the open chat, the title check
// that follows refuses, and the message box is never touched.
func TestBackThatSwitchesChatsIsCaught(t *testing.T) {
	h := newHarness(t)
	h.app.backTitle = nameSomebody
	_, err := h.draft(idOldGroup, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not open")
	assert.False(t, h.app.called("SetComposerValue"))
}

// TestArchivedListScrolledBackBeforeGoingBack: a chat reached by opening Archived and scrolling
// that list has the list scrolled back while it is still showing, and only then is Back pressed.
// The other order would scroll the main chat list instead.
func TestArchivedListScrolledBackBeforeGoingBack(t *testing.T) {
	h := newHarness(t)
	h.app.archRows = longList(25, nameOldGroup)
	h.app.shown = 8
	out, err := h.draft(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, out.Verified)
	ops := h.app.ops()
	ip, ib := indexOf(ops, opPress), indexOf(ops, "PressArchivedBack")
	require.GreaterOrEqual(t, ib, 0, "Back was not pressed: %v", ops)
	assert.Less(t, ip, lastIndexOf(ops, opScroll), "the list is scrolled back after the row press")
	assert.Less(t, lastIndexOf(ops, opScroll), ib, "every scroll back comes before Back")
	assert.Less(t, ip, ib, "Back after the row: %v", ops)
	assert.Equal(t, 0, h.app.archOff, "the archived list is scrolled back")
	assert.Equal(t, 0, h.app.mainOff, "the main list is not scrolled")
	assert.False(t, h.app.archived, "the main chat list is showing again")
}

// TestNoBackWhenTheUserComesToWhatsApp: going back from the Archived list is not done under a user
// who has come to WhatsApp after the chat's row was pressed, the same rule scrolling back follows.
func TestNoBackWhenTheUserComesToWhatsApp(t *testing.T) {
	h := newHarness(t)
	h.idle = 5
	h.app.onPress = func(*fakeApp) { h.front = ax.BundleID }
	_, _ = h.draft(idOldGroup, "x")
	assert.True(t, h.app.called("PressArchived"), "the chat was reached through Archived")
	assert.Equal(t, []string{nameOldGroup}, h.app.pressed())
	assert.False(t, h.app.called("PressArchivedBack"), "Back is not pressed while the user is in WhatsApp")
	assert.True(t, h.app.archived, "the Archived list is left showing")
}
