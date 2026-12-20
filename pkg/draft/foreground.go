package draft

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/swade1987/whatsapp-mcp/pkg/draft/ax"
)

// saveSettle is how long WhatsApp must have been out of the foreground
// before anything is opened or sent. WhatsApp may write a chat's saved draft
// (ZSAVEDINPUT) some time after the user leaves that chat, and opening a chat
// by link erases its saved draft, so a saved draft read too soon may be stale
// and the user's latest text lost. It also keeps a send from landing the
// moment the user turns away from WhatsApp. Unmeasured: 10 s is a margin, not
// a measured save latency.
const saveSettle = 10 * time.Second

// savedDraftRecheck is the gap between the two reads of a chat's saved draft
// before sending. A saved draft still being written reads differently the
// second time.
const savedDraftRecheck = 2 * time.Second

// foreground records when WhatsApp was last seen, or possibly seen, as the
// frontmost app. Every copy of an Env shares one, so the worker's samples and
// each call's checks all count.
type foreground struct {
	mu   sync.Mutex
	now  func() time.Time
	last time.Time // zero: never seen in front
	// requireWatch makes mayNavigate refuse until the frontmost app has been
	// asked at least every maxCheckGap for the last saveSettle: a visit to
	// WhatsApp between two checks would otherwise go unseen. Tests that do not
	// model the watcher leave it off.
	requireWatch bool
	checked      time.Time // when the frontmost app was last asked
	watchedSince time.Time // start of the current run of checks no more than maxCheckGap apart
}

// frontWatchEvery is how often the queue's watcher asks which app is
// frontmost while messages are pending, and maxCheckGap the longest gap
// between two checks that still counts as watching without a break.
const (
	frontWatchEvery = 500 * time.Millisecond
	maxCheckGap     = 2 * time.Second
)

// newForeground returns a record that counts WhatsApp as seen in front now:
// a process that has just started does not know where the user was. It
// requires an unbroken watch before anything is opened or sent.
func newForeground(now func() time.Time) *foreground {
	return &foreground{now: now, last: now(), requireWatch: true}
}

// checkedNow records that the frontmost app was asked now, extending the
// current watch or, after a gap, starting a new one.
func (f *foreground) checkedNow() {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if f.checked.IsZero() || now.Sub(f.checked) > maxCheckGap {
		f.watchedSince = now
	}
	f.checked = now
}

// watchedFor is how long the frontmost app has been asked without a break,
// as of the last check; zero if it is not being watched.
func (f *foreground) watchedFor() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.checked.IsZero() || f.now().Sub(f.checked) > maxCheckGap {
		return 0
	}
	return f.checked.Sub(f.watchedSince)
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
	inFront := front == ax.BundleID || front == ""
	if e.front != nil {
		// A sighting is recorded before the check that counts it, so a
		// concurrent mayNavigate never sees the check without the sighting.
		if inFront {
			e.front.seen()
		}
		e.front.checkedNow()
	}
	if !inFront {
		return ""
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

// mayNavigate is the one check sending makes before anything that can change
// what WhatsApp shows or sends: opening a chat by link, pressing a chat's row,
// the Archived entry or its Back button, scrolling the chat list (and back),
// setting the message box, and pressing the send button.
//
// It refuses while WhatsApp is, or may be, the frontmost app, however long the
// Mac has been idle: the user may be reading a chat or typing in it, and a
// chat switched or a message sent under them would surprise them, or send
// their next typing to the wrong chat. It also refuses until WhatsApp has been
// out of the foreground for saveSettle, so a saved draft the user just left
// behind has time to be written before it is read. The message waits
// (ErrInUse) rather than failing.
func (e *Env) mayNavigate() error {
	if which := e.inFront(); which != "" {
		return mark(ErrInUse, fmt.Errorf("%s; messages are sent only while WhatsApp is in the background", which))
	}
	if e.front == nil {
		return mark(ErrInUse, errors.New("when WhatsApp was last the frontmost app is not known, so nothing is sent"))
	}
	if watched := e.front.watchedFor(); e.front.requireWatch && watched < e.saveSettle() {
		return mark(ErrInUse, fmt.Errorf("which app is frontmost has been watched for only %.0f s, and nothing is sent "+
			"until it has been watched without a break for %s, so a visit to WhatsApp is not missed",
			watched.Seconds(), e.saveSettle()))
	}
	if away, ok := e.front.awayFor(); ok && away < e.saveSettle() {
		return mark(ErrInUse, fmt.Errorf("WhatsApp was the frontmost app %.0f s ago, and nothing is sent until it has been "+
			"in the background for %s", away.Seconds(), e.saveSettle()))
	}
	return nil
}
