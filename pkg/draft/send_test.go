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
	opInsert = "InsertComposerText"
	opText   = "OpenTextLink"
	opSend   = "PressSend"
	opButton = "SendButtonState"
	opAround = "Surroundings"
)

// daveDraft is Dave's saved draft in the fixture.
const daveDraft = "hi"

// usersWords stands for text the user typed, which must never be touched.
const usersWords = "the user's words"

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
	titleN    int // ChatTitle reads so far
	// blankTitles is how many of the next ChatTitle reads give "" and no error.
	blankTitles  int
	onBlankTitle func(a *fakeApp) // runs on each such read
	titleFail    error            // returned by every ChatTitle read after the first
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
	// onSend, when set, receives the open chat's title and the box's text on
	// each press of the send button that sends; the harness records it as a
	// message from the user. sendIgnored makes the press do nothing.
	onSend      func(title, text string)
	sendIgnored bool
	// beforeSend runs at the start of each PressSend, to model the user
	// arriving just before the press.
	beforeSend func(a *fakeApp)
	beforeSet  func(a *fakeApp)
	setErr     error // returned by a set of the box that lands all the same
	pressErr   error // returned by a row press that opens the chat all the same
	// setAfterSend is what the user types as soon as a send empties the box.
	setAfterSend string
	noBox        bool            // the open chat shows no message box
	boxless      map[string]bool // chats that have none, by title
	// selectedTwice lists the open chat's row twice, as WhatsApp does.
	selectedTwice bool
	// The send button shows while the open chat's box holds text, after
	// buttonLag reads of it; button, when set, is what every read finds.
	buttonLag int
	// deaf lists the ways of putting text in the box (opSet, opInsert, opText)
	// WhatsApp does not notice: the text is there and no button shows. putBy is
	// the way last used. linkFill, when set, is what the text link does to the
	// box instead of filling it.
	deaf        []string
	putBy       string
	linkFill    func(a *fakeApp, text string)
	buttonReads int
	button      *ax.SendButton
	around      ax.Surroundings // what a read of the window's surroundings gives
	aroundBox   string          // what the open chat's box held at the last such read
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
	if u.app.blankTitles > 0 {
		u.app.blankTitles--
		if u.app.onBlankTitle != nil {
			u.app.onBlankTitle(u.app)
		}
		return "", nil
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
	if u.app.title == "" || u.app.noBox || u.app.boxless[u.app.title] {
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

// SetComposerValue sets the box only while it still holds was, as wa_set_value
// does. beforeSet runs first, to model a key typed just before it.
func (u *fakeUI) SetComposerValue(was, s string) error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if u.app.beforeSet != nil {
		u.app.beforeSet(u.app)
	}
	if u.app.composers[u.app.title] != was {
		_ = u.app.record(u.id, "SetRefused", s)
		return ax.ErrBoxChanged
	}
	if err := u.app.record(u.id, opSet, s); err != nil {
		return err
	}
	if u.app.setFilter != nil {
		s = u.app.setFilter(s)
	}
	u.app.composers[u.app.title], u.app.putBy = s, opSet
	return u.app.setErr
}

// InsertComposerText inserts only into an empty box, as wa_insert_text does.
func (u *fakeUI) InsertComposerText(s string) error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if u.app.beforeSet != nil {
		u.app.beforeSet(u.app)
	}
	if u.app.composers[u.app.title] != "" {
		_ = u.app.record(u.id, "InsertRefused", s)
		return ax.ErrBoxChanged
	}
	if err := u.app.record(u.id, opInsert, s); err != nil {
		return err
	}
	u.app.composers[u.app.title], u.app.putBy = s, opInsert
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
	if u.app.shown != 0 {
		all = all[*off:min(*off+u.app.shown, len(all))]
	}
	if i := slices.Index(all, u.app.title); u.app.selectedTwice && i >= 0 {
		return slices.Insert(slices.Clone(all), i, u.app.title)
	}
	return all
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
	return u.app.pressErr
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

// PressSend models WhatsApp's send button: it sends the open chat's box text
// (if any) and empties the box. errs[opSend] is returned before anything is
// sent, as a button that is not found would be, unless it wraps
// ax.ErrPressUncertain, which models a press that ran and failed.
func (u *fakeUI) PressSend(text string) error {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if u.app.beforeSend != nil {
		u.app.beforeSend(u.app)
	}
	err := u.app.record(u.id, opSend, "")
	if err != nil && !errors.Is(err, ax.ErrPressUncertain) {
		return err
	}
	if !u.app.buttonShowing() {
		return fmt.Errorf("%w: send button", ax.ErrNotFound)
	}
	if u.app.composers[u.app.title] != text {
		_ = u.app.record(u.id, "PressRefused", "")
		return ax.ErrBoxChanged
	}
	if box := u.app.composers[u.app.title]; box != "" && !u.app.sendIgnored {
		if u.app.onSend != nil {
			u.app.onSend(u.app.title, box)
		}
		u.app.composers[u.app.title] = u.app.setAfterSend
	}
	return err
}

// buttonShowing reports whether the send button shows as one pressable button
// now, as far as the lag and the override say; the box is not consulted.
func (a *fakeApp) buttonShowing() bool {
	if a.button != nil {
		return a.button.Ready()
	}
	if slices.Contains(a.deaf, a.putBy) {
		return false
	}
	return a.buttonReads > a.buttonLag
}

// SendButtonState models reading the send button: it shows as one pressable
// button while the open chat's box holds text, once buttonLag reads have
// passed.
func (u *fakeUI) SendButtonState() (ax.SendButton, error) {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	if err := u.app.record(u.id, opButton, ""); err != nil {
		return ax.SendButton{}, err
	}
	u.app.buttonReads++
	if u.app.button != nil {
		return *u.app.button, nil
	}
	if u.app.composers[u.app.title] == "" || !u.app.buttonShowing() {
		return ax.SendButton{}, nil
	}
	return ax.SendButton{Matches: 1, IsButton: true, Pressable: true}, nil
}

// Surroundings models reading the window and the elements near the message box.
func (u *fakeUI) Surroundings() ax.Surroundings {
	u.app.mu.Lock()
	defer u.app.mu.Unlock()
	_ = u.app.record(u.id, opAround, "")
	u.app.aroundBox = u.app.composers[u.app.title]
	return u.app.around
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
	d     *Sender
	app   *fakeApp
	chats *fakeChats
	env   *Env
	front string
	idle  float64
	mic   bool // an app is recording from a microphone
	// recorded and undone count calls of the press record's Record and Undo;
	// recordErr makes Record fail.
	recorded  int
	undone    int
	recordErr error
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
			idSomebody:  {ID: idSomebody, Name: nameSomebody, Type: store.TypeDirect},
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
		drafts: map[int64]string{idDave: daveDraft},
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
		MicInUse:    func() (bool, error) { return h.mic, nil },
		OpenLink: func(digits string) error {
			h.app.mu.Lock()
			defer h.app.mu.Unlock()
			_ = h.app.record(0, "OpenLink", digits)
			h.app.navigate(h.app.linkTitle[digits])
			return nil
		},
		OpenTextLink: func(digits, text string) error {
			h.app.mu.Lock()
			defer h.app.mu.Unlock()
			if err := h.app.record(0, opText, text); err != nil {
				return err
			}
			h.app.navigate(h.app.linkTitle[digits])
			if h.app.linkFill != nil {
				h.app.linkFill(h.app, text)
				return nil
			}
			h.app.composers[h.app.linkTitle[digits]], h.app.putBy = text, opText
			return nil
		},
		LockPath:      filepath.Join(t.TempDir(), "state", "draft.lock"),
		PollEvery:     time.Millisecond,
		Timeout:       200 * time.Millisecond,
		IdleThreshold: 3 * time.Minute,
		Settle:        50 * time.Millisecond,
		SaveSettle:    saveSettle,
		SavedRecheck:  time.Millisecond,
		// Never seen in front, so other chats can be opened; the queue
		// harness runs this record on its own clock.
		front: &foreground{now: time.Now},
	}
	h.d = &Sender{chats: h.chats, env: *h.env}
	ids := map[string]int64{}
	for id, c := range h.chats.chats {
		ids[c.Name] = id
	}
	h.app.onSend = func(title, text string) {
		if id, ok := ids[normalize(title)]; ok {
			h.chats.receive(id, true, text)
		}
	}
	return h
}

// send runs one send with the harness's current environment. It counts the
// press hook's calls in h.recorded, and fails the hook with h.recordErr.
func (h *harness) send(id int64, text string) error {
	h.d.env = *h.env
	return h.d.Send(context.Background(), id, text, PressRecord{
		Record: func() error {
			h.recorded++
			return h.recordErr
		},
		Undo: func() error {
			h.undone++
			return nil
		},
	})
}

// sentTexts returns the texts the user's side has sent to chat id.
func (h *harness) sentTexts(id int64) []string {
	out, _ := h.chats.OutgoingTexts(context.Background(), id, 0)
	return out
}

// navigated reports whether anything that can change the open chat was called.
func (h *harness) navigated() bool {
	return h.app.called("OpenLink") || h.app.called(opPress) || h.app.called("PressArchived")
}

func TestHappyPathVerified(t *testing.T) {
	h := newHarness(t)
	h.app.lag = 3 // the title updates a moment after the link opens
	err := h.send(idAlice, "hello Alice")
	require.NoError(t, err)
	assert.Equal(t, []string{"hello Alice"}, h.sentTexts(idAlice))
	assert.Empty(t, h.app.composers[nameAlice], "the press emptied the box")
	assert.Empty(t, h.sentTexts(1000), "nothing else sent")
	assert.Equal(t, 1, h.recorded, "the press is recorded once")
	assert.Empty(t, h.app.composers[nameSomebody], "other chats untouched")
	assert.True(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opPress))
	assert.True(t, h.app.called("Close"), "the UI handle is closed")
	ops := h.app.ops()
	assert.Equal(t, 1, countOp(ops, opSend), "pressed once")
	assert.Equal(t, opSend, ops[len(ops)-2], "nothing after the press but Close: %v", ops)
}

// TestRecordedBeforeThePress: the press hook runs after every check and before the press, and a
// failing hook means nothing is pressed and the box is emptied.
func TestRecordedBeforeThePress(t *testing.T) {
	h := newHarness(t)
	pressedAtRecord := true
	h.d.env = *h.env
	err := h.d.Send(context.Background(), idAlice, "x", PressRecord{
		Record: func() error {
			pressedAtRecord = h.app.called(opSend)
			return nil
		},
		Undo: func() error { return nil },
	})
	require.NoError(t, err)
	assert.False(t, pressedAtRecord, "recorded before the press")

	h = newHarness(t)
	h.recordErr = errors.New("disk full")
	err = h.send(idAlice, "x")
	require.ErrorIs(t, err, errRemoved)
	assert.Contains(t, err.Error(), "disk full")
	assert.False(t, h.app.called(opSend))
	assert.Empty(t, h.app.composers[nameAlice], "our text was removed")
	assert.Empty(t, h.sentTexts(idAlice))
}

// TestSendButtonMissingSendsNothing: no send button (WhatsApp changed) fails closed: nothing is
// pressed, no key is sent instead, and our text is taken back out of the box.
func TestSendButtonMissingSendsNothing(t *testing.T) {
	for _, e := range []error{fmt.Errorf("%w: send button", ax.ErrNotFound), ax.ErrAmbiguous} {
		h := newHarness(t)
		h.app.errs[opSend] = e
		err := h.send(idAlice, "x")
		require.ErrorIs(t, err, ErrNoSendButton)
		require.ErrorIs(t, err, errRemoved)
		assert.Empty(t, h.sentTexts(idAlice))
		assert.Empty(t, h.app.composers[nameAlice])
		assert.Equal(t, 1, countOp(h.app.ops(), opSend), "one try, no fallback")
	}
}

// TestUncertainPressIsMaybeSent: a press that ran and errored may have sent, so the text is not
// touched afterwards and the error says it may have gone.
func TestUncertainPressIsMaybeSent(t *testing.T) {
	h := newHarness(t)
	h.app.errs[opSend] = fmt.Errorf("%w: %w", ax.ErrPressUncertain, ax.AXError(-25200))
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrMaybeSent)
	require.NotErrorIs(t, err, errRemoved)
	assert.Equal(t, []string{"x"}, h.sentTexts(idAlice), "the fake sent it")
	assert.Equal(t, 1, countOp(h.app.ops(), opSet), "the box is not touched after the press")
}

// TestOtherPressErrorRemovesOurText: a press error that is neither missing nor uncertain (the
// window closing, say) removes our text when it is still there.
func TestOtherPressErrorRemovesOurText(t *testing.T) {
	h := newHarness(t)
	h.app.errs[opSend] = ax.AXError(-25204)
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, errRemoved)
	assert.Empty(t, h.app.composers[nameAlice])
	assert.Empty(t, h.sentTexts(idAlice))
}

// TestUserArrivingBeforeThePressStopsIt: WhatsApp coming forward after the text is set stops the
// send before the press, and our text is removed.
func TestUserArrivingBeforeThePressStopsIt(t *testing.T) {
	h := newHarness(t)
	h.app.afterRead = func(a *fakeApp) {
		if slices.ContainsFunc(a.log, func(c call) bool { return c.op == opSet }) {
			h.front = ax.BundleID
		}
	}
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrInUse)
	require.ErrorIs(t, err, errRemoved, "the box held exactly our text, so it was emptied")
	assert.False(t, h.app.called(opSend))
	assert.Zero(t, h.recorded)
	assert.Empty(t, h.app.composers[nameAlice])
}

// TestChatSwitchWhileRecordingPressesNothing: the last checks run again after the press is
// recorded, so a chat switch while the record is written stops the press, and the record is taken
// back. Without that, the press would send whatever the newly open chat's box holds.
func TestChatSwitchWhileRecordingPressesNothing(t *testing.T) {
	h := newHarness(t)
	h.app.composers[nameTeam] = usersWords
	h.d.env = *h.env
	err := h.d.Send(context.Background(), idAlice, "x", PressRecord{
		Record: func() error {
			h.app.mu.Lock()
			h.app.title = nameTeam // the user clicks another chat
			h.app.mu.Unlock()
			return nil
		},
		Undo: func() error {
			h.undone++
			return nil
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "switched")
	assert.False(t, h.app.called(opSend))
	assert.Equal(t, 1, h.undone, "the record is taken back")
	assert.Equal(t, usersWords, h.app.composers[nameTeam])
	assert.Empty(t, h.sentTexts(idTeam))
	assert.Empty(t, h.sentTexts(1000))
}

// TestFrontmostAfterRecordIsUndone: WhatsApp coming forward while the press is recorded stops the
// press and takes the record back.
func TestFrontmostAfterRecordIsUndone(t *testing.T) {
	h := newHarness(t)
	h.d.env = *h.env
	err := h.d.Send(context.Background(), idAlice, "x", PressRecord{
		Record: func() error { h.front = ax.BundleID; return nil },
		Undo: func() error {
			h.undone++
			return errors.New("database locked")
		},
	})
	require.ErrorIs(t, err, ErrInUse)
	assert.Contains(t, err.Error(), "could not be taken back")
	assert.False(t, h.app.called(opSend))
	assert.Equal(t, 1, h.undone)
}

// TestChatSwitchJustBeforeSetIsCaught: the open chat and its empty box are read again with
// nothing slow in between and the set, so a switch after the settle window is seen before the
// set, and the other chat's box is never written.
func TestChatSwitchJustBeforeSetIsCaught(t *testing.T) {
	h := newHarness(t)
	reads := 0
	h.app.afterRead = func(a *fakeApp) {
		if a.title == nameAlice {
			reads++
		}
	}
	h.env.Frontmost = func() string {
		if reads > 0 && !slices.ContainsFunc(h.app.log, func(c call) bool { return c.op == opSet }) {
			h.app.title = nameSomebody // lands while the frontmost app is asked, just before the set
			h.app.composers[nameSomebody] = usersWords
		}
		return otherApp
	}
	err := h.send(idAlice, "x")
	require.Error(t, err)
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, usersWords, h.app.composers[nameSomebody])
}

// TestUserTextAfterSetIsLeftAlone: if the box holds other text after our set (the user typed),
// nothing is pressed and the user's text is left; the error says our text may be there.
func TestUserTextAfterSetIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	reads := 0
	h.app.afterRead = func(a *fakeApp) {
		if slices.ContainsFunc(a.log, func(c call) bool { return c.op == opSet }) {
			reads++
			if reads == 1 { // just after the read-back, before the last check
				a.composers[nameAlice] = "x and the user's words"
			}
		}
	}
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrTextLeft)
	assert.False(t, h.app.called(opSend))
	assert.Equal(t, "x and the user's words", h.app.composers[nameAlice])
	assert.Equal(t, 1, countOp(h.app.ops(), opSet), "never written over")
}

// TestRefusesWhitespaceOnlyText: there is nothing to send.
func TestRefusesWhitespaceOnlyText(t *testing.T) {
	h := newHarness(t)
	err := h.send(idTeam, " \n\t")
	require.ErrorIs(t, err, ErrCannotSend)
	assert.False(t, h.app.called("HasWindow"))
}

func countOp(ops []string, op string) int {
	n := 0
	for _, o := range ops {
		if o == op {
			n++
		}
	}
	return n
}

func TestHappyPathWithRealStore(t *testing.T) {
	s, err := store.Open(storetest.Build(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := newHarness(t)
	h.d = New(s, *h.env)
	err = h.send(storetest.ChatDirect, "hi")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
	assert.Equal(t, []string{"hi"}, h.sentTexts(idAlice), "sent in the chat titled Alice")
}

func TestOpenChatUsesLiveBoxNotLink(t *testing.T) {
	h := newHarness(t)
	h.app.title = lrm + nameAlice
	err := h.send(idAlice, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
	assert.False(t, h.navigated(), "an already-open chat is not navigated to")
}

func TestRefusesWithoutWindowBeforeNavigating(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam, idOldGroup} {
		h := newHarness(t)
		h.app.window = false
		err := h.send(id, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "open a WhatsApp window")
		assert.False(t, h.navigated(), "chat %d: navigated without a window", id)
		assert.False(t, h.app.called(opSet))
	}
}

func TestRefusesWhenFrontmostAndActive(t *testing.T) {
	h := newHarness(t)
	h.front = ax.BundleID
	h.idle = 1
	err := h.send(idAlice, "x")
	require.ErrorIs(t, err, ErrInUse)
	assert.Contains(t, err.Error(), "the Mac was used 1 s ago")
	assert.False(t, h.navigated())
	assert.False(t, h.app.called(opSet))
}

func TestRefusesWhenIdleUnreadableAndFrontmost(t *testing.T) {
	h := newHarness(t)
	h.front = ax.BundleID
	h.env.IdleSeconds = func() (float64, error) { return 0, errors.New("no ioreg") }
	err := h.send(idAlice, "x")
	require.Error(t, err)
	assert.False(t, h.navigated())
}

// TestUnknownFrontmostSendsNothing: when the frontmost app cannot be determined, however long the
// Mac has been idle, nothing is sent, the chat already open included.
func TestUnknownFrontmostSendsNothing(t *testing.T) {
	for _, open := range []string{nameAlice, nameSomebody} {
		h := newHarness(t)
		h.front, h.idle = "", 600
		h.app.title = open
		require.ErrorIs(t, h.send(idAlice, "x"), ErrInUse, "open %q", open)
		assert.False(t, h.navigated())
		assert.False(t, h.app.called(opSet))
		assert.False(t, h.app.called(opSend))
	}
}

func TestUnknownFrontmostTreatedAsWhatsApp(t *testing.T) {
	h := newHarness(t)
	h.front = ""
	h.idle = 10
	err := h.send(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "frontmost app cannot be determined")
	assert.False(t, h.navigated())
}

func TestRefusesWhenSavedDraftExists(t *testing.T) {
	h := newHarness(t)
	err := h.send(idDave, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsent draft")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
}

func TestRefusesWhenSavedDraftUnreadable(t *testing.T) {
	h := newHarness(t)
	err := h.send(idUnreadble, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsent draft")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
}

func TestRefusesWhenComposerHasText(t *testing.T) {
	h := newHarness(t)
	h.app.composers[nameTeam] = "the user's half-written reply"
	err := h.send(idTeam, "x")
	require.ErrorIs(t, err, ErrChatHasText)
	assert.Contains(t, err.Error(), "has text")
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, "the user's half-written reply", h.app.composers[nameTeam])
}

func TestRefusesDuplicateNames(t *testing.T) {
	h := newHarness(t)
	err := h.send(idTwinA, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "7")
	assert.Contains(t, err.Error(), "8")
	assert.False(t, h.app.called("HasWindow"), "refused before touching WhatsApp")
	assert.False(t, h.navigated())
}

func TestTitleTimeoutLeavesComposerAlone(t *testing.T) {
	h := newHarness(t)
	h.app.linkTitle["447700900001"] = nameElse // the link opens the wrong chat
	err := h.send(idAlice, "x")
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
	err := h.send(idMarked, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))

	// Exact otherwise: a different character is a different chat.
	h = newHarness(t)
	h.app.rowTitle[lrm+name+lrm] = "Zoe 🎉 \"Q\""
	err = h.send(idMarked, "x")
	require.Error(t, err)
	assert.False(t, h.app.called(opSet))
}

// idOwn is the user's chat with themselves, which addOwnChat adds.
const idOwn int64 = 10

// The user's own number, and the title WhatsApp gives their chat with
// themselves.
const (
	ownPhone = "447700900010"
	ownTitle = "My notes (You)"
)

// addOwnChat gives the fake WhatsApp the user's chat with themselves, titled
// title.
func (h *harness) addOwnChat(title string) {
	h.chats.chats[idOwn] = store.Chat{ID: idOwn, Name: lrm + "You", Type: store.TypeDirect}
	h.chats.phones[idOwn] = ownPhone
	h.app.linkTitle[ownPhone] = title
	h.app.mainRows = append(h.app.mainRows, title)
}

func TestOwnChatIsSentToUnderItsTitle(t *testing.T) {
	cases := []struct {
		name, title string
		open        bool // the chat is already the open one
	}{
		{"opened by link", ownTitle, false},
		{"already open", ownTitle, true},
		{"direction mark in the title", lrm + ownTitle, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.addOwnChat(c.title)
			if c.open {
				h.app.title = c.title
			}
			require.NoError(t, h.send(idOwn, "x"))
			assert.Equal(t, 1, h.recorded)
			assert.True(t, h.app.called(opSend))
			assert.Equal(t, c.title, h.app.title)
		})
	}
}

// With WhatsApp in front, the user's own chat is opened by its row, and the
// chat they were reading is opened again.
func TestOwnChatInFrontIsOpenedByItsRow(t *testing.T) {
	h := newFrontHarness(t, nameSomebody)
	h.addOwnChat(ownTitle)
	require.NoError(t, h.send(idOwn, "x"))
	assert.True(t, h.app.called(opSend))
	assert.False(t, h.app.called("OpenLink"))
	assert.Equal(t, nameSomebody, h.app.title)
}

// A title that only looks like the user's own chat is another chat: nothing is
// set in it.
func TestOwnChatTitleIsMatchedExactly(t *testing.T) {
	for _, title := range []string{"Bob (You)", "My notes", "My notes (you)", ownTitle + " 2", "Not " + ownTitle, "You", "(You)"} {
		t.Run(title, func(t *testing.T) {
			h := newHarness(t)
			h.addOwnChat(title)
			err := h.send(idOwn, "x")
			require.ErrorContains(t, err, "did not open")
			assert.False(t, h.app.called(opSet))
		})
	}
}

// Only the user's own chat is given that title. These chats are refused when
// the window shows their name with "(You)" added, or the user's own chat.
func TestOtherChatsTitledYouAreRefused(t *testing.T) {
	const phone = "447700900011"
	cases := []struct {
		name string
		chat store.Chat
	}{
		{"another person", store.Chat{Name: "Bob", Type: store.TypeDirect}},
		{"a contact saved as You", store.Chat{Name: "You", Type: store.TypeDirect}},
		{"a group with the own chat's name", store.Chat{Name: lrm + "You", Type: store.TypeGroup}},
	}
	for _, c := range cases {
		for _, title := range []string{normalize(c.chat.Name) + " (You)", ownTitle} {
			t.Run(c.name+" shown as "+title, func(t *testing.T) {
				h := newHarness(t)
				c.chat.ID = idOwn
				h.chats.chats[idOwn] = c.chat
				h.chats.phones[idOwn] = phone
				h.app.linkTitle[phone] = title
				err := h.send(idOwn, "x")
				require.ErrorContains(t, err, "did not open")
				assert.False(t, h.app.called(opSet))
			})
		}
	}
}

func TestOwnChatSharingItsTitleIsRefused(t *testing.T) {
	h := newHarness(t)
	h.addOwnChat(ownTitle)
	h.chats.chats[11] = store.Chat{ID: 11, Name: ownTitle, Type: store.TypeGroup}
	err := h.send(idOwn, "x")
	require.ErrorIs(t, err, ErrCannotSend)
	require.ErrorContains(t, err, "are all named")
	assert.Empty(t, h.app.ops(), "WhatsApp is not touched")
}

func TestArchivedGroupPressesArchivedThenRow(t *testing.T) {
	h := newHarness(t)
	err := h.send(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
	ops := h.app.ops()
	ia, ir := indexOf(ops, "PressArchived"), indexOf(ops, opPress)
	require.GreaterOrEqual(t, ia, 0)
	require.Greater(t, ir, ia, "Archived is pressed before the row: %v", ops)
	assert.False(t, h.app.called("OpenLink"))
}

func TestNotVisibleGroupError(t *testing.T) {
	h := newHarness(t)
	err := h.send(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list, even after scrolling it; ask the user to open or pin it")
	assert.False(t, h.app.called(opSet))
}

func TestAmbiguousRowRefuses(t *testing.T) {
	h := newHarness(t)
	h.app.errs[opPress] = ax.ErrAmbiguous
	err := h.send(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "more than one")
	assert.False(t, h.app.called(opSet))
}

func TestReadBackMismatchIsError(t *testing.T) {
	h := newHarness(t)
	h.app.setFilter = func(s string) string { return s[:len(s)-1] }
	err := h.send(idTeam, "hello")
	require.ErrorIs(t, err, ErrTextLeft, "a box that is not exactly our text is never emptied")
	assert.Contains(t, err.Error(), "did not read back exactly")
	assert.False(t, h.app.called(opSend))
	assert.Equal(t, "hell", h.app.composers[nameTeam])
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
	err := h.send(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WhatsApp's window changed while sending (could not")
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
		}, idAlice, "WhatsApp is not running"},
		{"not trusted", func(h *harness) {
			h.env.OpenUI = func() (UI, error) { return nil, ax.ErrNotTrusted }
		}, idAlice, "grant Accessibility to the app that runs it"},
		{"no window", func(h *harness) { h.app.window = false }, idAlice, "open a WhatsApp window"},
		{"active", func(h *harness) { h.front, h.idle = ax.BundleID, 1 }, idAlice, "WhatsApp is the frontmost app"},
		{"saved draft", func(*harness) {}, idDave, "sends or clears it"},
		{"composer", func(h *harness) { h.app.composers[nameTeam] = usersWords }, idTeam, "sends or clears it"},
		{"duplicate", func(*harness) {}, idTwinA, "rename one"},
		{"unknown chat", func(*harness) {}, 999, "list_chats"},
		{"not visible", func(*harness) {}, idHidden, "open or pin it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			c.set(h)
			err := h.send(c.id, "x")
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

// TestNotTrustedNamesThePermissionHint: the server that runs the queue knows who holds the permission
// and what macOS calls it, so its hint replaces the default advice, whichever call failed. The message
// still waits, and nothing in WhatsApp is touched.
func TestNotTrustedNamesThePermissionHint(t *testing.T) {
	const hint = "grant the permission to the test launcher"
	for name, set := range map[string]func(h *harness){
		"open":       func(h *harness) { h.env.OpenUI = func() (UI, error) { return nil, ax.ErrNotTrusted } },
		"later call": func(h *harness) { h.app.errs = map[string]error{"ChatTitle": ax.ErrNotTrusted} },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			set(h)
			h.env.PermissionHint = hint
			err := h.send(idAlice, "x")
			require.Error(t, err)
			require.ErrorIs(t, err, ErrUnavailable)
			assert.Contains(t, err.Error(), hint)
			assert.NotContains(t, err.Error(), "the app that runs it")
			assert.False(t, h.app.called(opSet))
			assert.False(t, h.app.called(opSend))
		})
	}
}

func TestRefusesEmptyText(t *testing.T) {
	h := newHarness(t)
	err := h.send(idTeam, "")
	require.Error(t, err)
	assert.False(t, h.app.called("HasWindow"))
}

func TestLockSerialises(t *testing.T) {
	h := newHarness(t)
	h.app.readDelay = 2 * time.Millisecond
	h.app.lag = 2
	h.env.Timeout = 5 * time.Second
	h.d.env = *h.env
	ids := []int64{idAlice, idTeam, idMarked}
	var wg sync.WaitGroup
	errs := make([]error, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = h.d.Send(context.Background(), id, fmt.Sprintf("message %d", id),
				PressRecord{Record: func() error { return nil }, Undo: func() error { return nil }})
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
		require.NoError(t, err, "message %d", ids[i])
		assert.Equal(t, []string{fmt.Sprintf("message %d", ids[i])}, h.sentTexts(ids[i]))
	}
}

func TestLockReleasedAfterRefusal(t *testing.T) {
	h := newHarness(t)
	h.app.composers[nameTeam] = "busy"
	err := h.send(idTeam, "x")
	require.ErrorIs(t, err, ErrChatHasText)
	h.app.composers[nameTeam] = "" // the user sends or clears it
	err = h.send(idMarked, "y")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
	err := h.send(idTeam, "x")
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
	err := h.send(idTeam, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "switched")
	assert.True(t, h.app.called(opSet), "the switch must come after the set to test the post-set check")
}

func TestRefusesWhenChatListMissing(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam, idOldGroup} {
		h := newHarness(t)
		h.app.errs["VisibleChatRows"] = fmt.Errorf("%w: ChatListView_TableView", ax.ErrNotFound)
		err := h.send(id, "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(),
			"WhatsApp isn't showing its chat list (it may be locked or on another screen); the message waits until it is")
		assert.False(t, h.navigated(), "chat %d: navigated while the chat list was missing", id)
		assert.False(t, h.app.called("ChatTitle"))
		assert.False(t, h.app.called(opSet))
	}
}

func TestRefusesWhenChatListEmpty(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = nil
	err := h.send(idAlice, "x")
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
	err := h.send(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "WhatsApp's window changed while sending")
	assert.NotContains(t, err.Error(), "not running")
	assert.False(t, h.app.called(opSet))
}

func TestRowPathRefusesWhenSavedDraftExists(t *testing.T) {
	for _, id := range []int64{idTeam, idOldGroup} {
		h := newHarness(t)
		h.chats.drafts[id] = "the user's group draft"
		err := h.send(id, "x")
		require.Error(t, err, "chat %d", id)
		assert.Contains(t, err.Error(), "unsent draft")
		assert.Contains(t, err.Error(), "sends or clears it")
		assert.False(t, h.navigated(), "chat %d: navigated despite a saved draft", id)
		assert.False(t, h.app.called(opSet))
	}
}

func TestRowPathRefusesWhenSavedDraftUnreadable(t *testing.T) {
	h := newHarness(t)
	h.chats.dErrs[idTeam] = store.ErrUnreadableDraft
	err := h.send(idTeam, "x")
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
			err := h.send(idTeam, "x")
			require.Error(t, err)
			assert.False(t, h.app.called(opSend))
			assert.Contains(t, err.Error(), "has text")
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
		err := h.send(id, "x")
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
	err := h.send(idAlice, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has text")
	assert.Contains(t, err.Error(), "sends or clears it")
	assert.False(t, h.app.called("OpenLink"))
	assert.False(t, h.app.called(opSet))
	assert.Equal(t, "the user half-way through a reply", h.app.composers["Alice (work)"])
}

func TestLinkPathProceedsWhenNoChatIsOpen(t *testing.T) {
	h := newHarness(t)
	h.app.title = ""
	h.app.lag = 2
	err := h.send(idAlice, "hello")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
		err := h.send(idAlice, "x")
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
		err := h.send(idTeam, "x")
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
	err := h.send(idHidden, "hello group")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
	assert.Equal(t, []string{"hello group"}, h.sentTexts(idHidden))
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
	err := h.send(idHidden, "hello group")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
	err := h.send(idHidden, "x")
	require.NoError(t, err)
	assert.Equal(t, 5, h.app.mainOff)
}

// TestScrollToMissingChatStopsAtTheEnd: a chat that is not in the list at all is looked for
// down to the end of the list, then refused as not visible, with the list scrolled back.
func TestScrollToMissingChatStopsAtTheEnd(t *testing.T) {
	h := newHarness(t)
	h.app.mainRows = longList(30)
	h.app.shown = 8
	err := h.send(idHidden, "x")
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
	err := h.send(idHidden, "x")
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
	err := h.send(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not visible in WhatsApp's chat list")
	assert.Equal(t, maxScrollSteps, h.app.maxOff, "scrolled down exactly the step limit")
	assert.Equal(t, 0, h.app.mainOff, "the chat list is scrolled back")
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
	err := h.send(idHidden, "x")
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
	err := h.send(idHidden, "x")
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
	err := h.send(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
	err := h.send(idHidden, "x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scroll the chat list")
	assert.Empty(t, h.app.pressed())
	assert.False(t, h.app.called(opSet))
}

// TestVisibleRowIsNotScrolledTo: a row already on screen is pressed without any scrolling.
func TestVisibleRowIsNotScrolledTo(t *testing.T) {
	h := newHarness(t)
	h.app.shown = 4
	err := h.send(idTeam, "x")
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
	err := h.send(idHidden, "x")
	require.ErrorIs(t, err, ErrInUse, "nothing is sent once the user is in WhatsApp")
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
	err := h.send(idHidden, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
	err := h.send(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
	err := h.send(idOldGroup, "x")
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
	err := h.send(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
	assert.True(t, h.app.archived)
	assert.False(t, h.app.called("PressArchived"))
	assert.False(t, h.app.called("PressArchivedBack"))
}

// TestNoBackForChatsNotReachedThroughArchived: chats opened by link or from the main list never
// press Back.
func TestNoBackForChatsNotReachedThroughArchived(t *testing.T) {
	for _, id := range []int64{idAlice, idTeam} {
		h := newHarness(t)
		err := h.send(id, "x")
		require.NoError(t, err)
		assert.False(t, h.app.called("PressArchivedBack"), "chat %d", id)
	}
}

// TestBackFailureDoesNotStopTheDraft: going back is best effort; if Back cannot be pressed the
// draft is still placed and verified, with the Archived list left showing.
func TestBackFailureDoesNotStopTheDraft(t *testing.T) {
	h := newHarness(t)
	h.app.errs["PressArchivedBack"] = fmt.Errorf("%w: archived back button", ax.ErrNotFound)
	err := h.send(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
}

// TestBackThatSwitchesChatsIsCaught: if going back also switched the open chat, the title check
// that follows refuses, and the message box is never touched.
func TestBackThatSwitchesChatsIsCaught(t *testing.T) {
	h := newHarness(t)
	h.app.backTitle = nameSomebody
	err := h.send(idOldGroup, "x")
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
	err := h.send(idOldGroup, "x")
	require.NoError(t, err)
	assert.True(t, h.app.called(opSend))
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
	_ = h.send(idOldGroup, "x")
	assert.True(t, h.app.called("PressArchived"), "the chat was reached through Archived")
	assert.Equal(t, []string{nameOldGroup}, h.app.pressed())
	assert.False(t, h.app.called("PressArchivedBack"), "Back is not pressed while the user is in WhatsApp")
	assert.True(t, h.app.archived, "the Archived list is left showing")
}
