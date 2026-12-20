package draft

import (
	"sync"
	"time"
)

// activity tracks how long WhatsApp has been continuously in use, from
// samples taken every queueTick and whenever a draft is submitted.
type activity struct {
	mu    sync.Mutex
	since time.Time // when the current stretch of use was first seen; zero when not in use
}

// observe records one sample.
func (a *activity) observe(inUse bool, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case !inUse:
		a.since = time.Time{}
	case a.since.IsZero():
		a.since = now
	}
}

// activeFor is how long the current stretch of use has lasted, zero when
// WhatsApp is not in use.
func (a *activity) activeFor(now time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.since.IsZero() {
		return 0
	}
	return now.Sub(a.since)
}
