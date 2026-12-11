// Package expiry keeps per-key expiry timers for the cache backends, so a
// timer belongs to a key rather than to whichever doc handle set it.
package expiry

import (
	"sync"
	"time"
)

// Timers is a set of expiry timers keyed by cache key. A timer that has been
// cancelled or replaced never runs its callback, even if it had already
// fired and was waiting for the lock. The zero value is ready to use.
type Timers struct {
	mu sync.Mutex
	m  map[string]*entry
}

type entry struct {
	timer *time.Timer
}

// Set arranges for fn to run once after d, replacing any timer for key.
// fn runs on its own goroutine, after the timer is removed from the set.
func (ts *Timers) Set(key string, d time.Duration, fn func()) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.stopLocked(key)
	if ts.m == nil {
		ts.m = make(map[string]*entry)
	}
	e := &entry{}
	// The callback takes ts.mu, which Set holds until e is registered, so it
	// always sees whether e is still the current timer for key.
	e.timer = time.AfterFunc(d, func() {
		ts.mu.Lock()
		current := ts.m[key] == e
		if current {
			delete(ts.m, key)
		}
		ts.mu.Unlock()
		if current && fn != nil {
			fn()
		}
	})
	ts.m[key] = e
}

// Cancel stops the timer for key, if any.
func (ts *Timers) Cancel(key string) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.stopLocked(key)
}

// CancelAll stops every timer.
func (ts *Timers) CancelAll() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for key := range ts.m {
		ts.stopLocked(key)
	}
}

// Pending reports whether key has a timer that has not fired yet.
func (ts *Timers) Pending(key string) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	_, ok := ts.m[key]
	return ok
}

func (ts *Timers) stopLocked(key string) {
	if e, ok := ts.m[key]; ok {
		e.timer.Stop()
		delete(ts.m, key)
	}
}
