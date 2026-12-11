package expiry

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFires(t *testing.T) {
	var ts Timers
	done := make(chan struct{})
	ts.Set("k", time.Millisecond, func() { close(done) })
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timer did not fire")
	}
	assert.False(t, ts.Pending("k"))
}

func TestCancelAndReplace(t *testing.T) {
	var ts Timers
	var fired int32
	ts.Set("cancel", 20*time.Millisecond, func() { atomic.AddInt32(&fired, 100) })
	ts.Cancel("cancel")
	ts.Set("all", 20*time.Millisecond, func() { atomic.AddInt32(&fired, 100) })
	ts.CancelAll()
	ts.Set("replace", 20*time.Millisecond, func() { atomic.AddInt32(&fired, 100) })
	ts.Set("replace", 30*time.Millisecond, func() { atomic.AddInt32(&fired, 1) })
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, int32(1), atomic.LoadInt32(&fired))
}

// TestReplaceRacingFire replaces timers right as they fire: the old timer's
// callback must never remove the new timer (so it can still be cancelled).
func TestReplaceRacingFire(t *testing.T) {
	var ts Timers
	for i := 0; i < 2000; i++ {
		ts.Set("k", 0, func() {})
		ts.Set("k", time.Hour, func() {})
		if !ts.Pending("k") {
			t.Fatalf("iteration %d: a fired timer removed its replacement", i)
		}
	}
	ts.CancelAll()
	assert.False(t, ts.Pending("k"))
}

// TestCancelledNeverFires sets and cancels timers for one key from many
// goroutines: none may survive or fire.
func TestCancelledNeverFires(t *testing.T) {
	var ts Timers
	var ran int32
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ts.Set("k", 200*time.Millisecond, func() { atomic.AddInt32(&ran, 1) })
			ts.Cancel("k")
		}()
	}
	wg.Wait()
	// Every Set is followed by a Cancel, so no timer may be left or fire.
	assert.False(t, ts.Pending("k"))
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, int32(0), atomic.LoadInt32(&ran))
}
