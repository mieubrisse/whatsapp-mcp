package draft

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// saveSettle is how long WhatsApp must have been out of the foreground before
// drafting opens another chat. WhatsApp may write a chat's saved draft
// (ZSAVEDINPUT) some time after the user leaves that chat, and opening a chat
// by link erases its saved draft, so a saved draft read too soon may be stale
// and the user's latest text lost. Unmeasured: 10 s is a margin, not a
// measured save latency.
const saveSettle = 10 * time.Second

// savedDraftRecheck is the gap between the two reads of a chat's saved draft
// before drafting opens the chat. A saved draft still being written reads
// differently the second time.
const savedDraftRecheck = 2 * time.Second

// errNavigationWaits marks an ErrInUse refusal made only because drafting
// would have to open another chat while WhatsApp is, or just was, in front.
// A draft for the chat already open can still be placed meanwhile.
var errNavigationWaits = errors.New("opening another chat must wait")

// foreground records when WhatsApp was last seen, or possibly seen, as the
// frontmost app. Every copy of an Env shares one, so the worker's samples and
// each call's checks all count.
type foreground struct {
	mu   sync.Mutex
	now  func() time.Time
	last time.Time // zero: never seen in front
}

// newForeground returns a record that counts WhatsApp as seen in front now:
// a process that has just started does not know where the user was.
func newForeground(now func() time.Time) *foreground {
	return &foreground{now: now, last: now()}
}

// seen records WhatsApp in front now.
func (f *foreground) seen() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last = f.now()
}

// awayFor is how long ago WhatsApp was last seen in front; ok is false if it
// never was.
func (f *foreground) awayFor() (time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.last.IsZero() {
		return 0, false
	}
	return f.now().Sub(f.last), true
}

// inFront asks which app is frontmost. If that is, or may be, WhatsApp (an
// app that cannot be determined may be), it records WhatsApp as seen in front
// and returns the wording that says so; otherwise it returns "".
func (e *Env) inFront() string {
	front := e.Frontmost()
	if front != ax.BundleID && front != "" {
		return ""
	}
	if e.front != nil {
		e.front.seen()
	}
	if front == "" {
		return "the frontmost app cannot be determined (it may be WhatsApp)"
	}
	return "WhatsApp is the frontmost app"
}

func (e *Env) saveSettle() time.Duration {
	if e.SaveSettle > 0 {
		return e.SaveSettle
	}
	return saveSettle
}

func (e *Env) savedRecheck() time.Duration {
	if e.SavedRecheck > 0 {
		return e.SavedRecheck
	}
	return savedDraftRecheck
}

// mayNavigate is the one check drafting makes before anything that can change
// what WhatsApp shows: opening a chat by link, pressing a chat's row, the
// Archived entry or its Back button, and scrolling the chat list (and back).
//
// It refuses while WhatsApp is, or may be, the frontmost app, however long the
// Mac has been idle: the user may be reading a chat or watching a video in
// it, and switching chats under them would send their next typing to the
// wrong chat. It also refuses until WhatsApp has been out of the foreground
// for saveSettle, so a saved draft the user just left behind has time to be
// written before it is read. The draft waits (ErrInUse) rather than failing.
// A draft for the chat already open needs none of this, and is placed once
// the idle window has passed.
func (e *Env) mayNavigate() error {
	if which := e.inFront(); which != "" {
		return navigationWaits(fmt.Errorf("%s, and placing the draft would open another chat under the user; "+
			"it waits until WhatsApp is in the background", which))
	}
	if e.front == nil {
		return navigationWaits(errors.New("when WhatsApp was last the frontmost app is not known, so another chat is not opened"))
	}
	if away, ok := e.front.awayFor(); ok && away < e.saveSettle() {
		return navigationWaits(fmt.Errorf("WhatsApp was the frontmost app %.0f s ago, and it may still be saving what the user "+
			"wrote there, so no other chat is opened until it has been in the background for %s", away.Seconds(), e.saveSettle()))
	}
	return nil
}

// navigationWaits marks err as a wait for WhatsApp to leave the foreground.
func navigationWaits(err error) error { return mark(ErrInUse, mark(errNavigationWaits, err)) }

// mayChangeView runs both checks that guard changing what WhatsApp shows: the
// user is not using WhatsApp, and mayNavigate.
func (d *Drafter) mayChangeView() error {
	if err := d.notInUse(); err != nil {
		return err
	}
	return d.env.mayNavigate()
}
