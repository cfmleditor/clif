package cfdebug

import (
	"testing"
	"time"

	"github.com/cfmleditor/clif/internal/jdwp"
)

// The timer of a pause that was let go is not the end of the next one's wait.
func TestAnOldPauseTimerLeavesANewerPauseAlone(t *testing.T) {
	conn, _ := resumedThreads(t)
	s := &Session{conn: conn, pausing: map[jdwp.ThreadID]pauseState{42: {gen: 2}}}

	s.pauseTimedOut(42, 1)

	if ps, ok := s.pausing[42]; !ok || ps.gen != 2 || len(s.stopped) != 0 {
		t.Errorf("pausing %v, stopped %d: the first pause's timer ended the second", s.pausing, len(s.stopped))
	}
}

func TestEndingAPauseStopsItsTimer(t *testing.T) {
	fired := make(chan struct{}, 1)
	timer := time.AfterFunc(time.Hour, func() { fired <- struct{}{} })
	s := &Session{pausing: map[jdwp.ThreadID]pauseState{42: {gen: 1, timer: timer}}}

	s.clearPausing(42)

	if timer.Stop() || len(s.pausing) != 0 {
		t.Errorf("the timer still ran, or the pause is still there: %v", s.pausing)
	}
}

// A step out of a watched container's mutation that keeps landing in the runtime
// is given up after a number of steps or a time, and the thread let go each way.
func TestSteppingOutOfAMutationEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		state watchOutState
		again bool
	}{
		"a first step":   {watchOutState{since: time.Now()}, true},
		"too many steps": {watchOutState{since: time.Now(), steps: maxWatchOutSteps}, false},
		"too long":       {watchOutState{since: time.Now().Add(-2 * watchOutTimeout)}, false},
	} {
		conn, resumed := resumedThreads(t)
		s := &Session{
			conn: conn, watchOut: map[jdwp.ThreadID]watchOutState{42: tc.state}, stepReqs: map[jdwp.ThreadID]int32{},
			cfClasses: map[jdwp.ReferenceTypeID]*classInfo{}, classes: map[jdwp.ReferenceTypeID]*classInfo{},
		}

		s.mu.Lock()
		w, _ := s.watchStep(&jdwp.EventSet{SuspendPolicy: jdwp.SuspendEventThread}, &hit{thread: 42})
		_, waiting := s.watchOut[42]
		steps := len(s.stepReqs)
		s.mu.Unlock()

		if w != nil || waiting != tc.again || (steps == 1) != tc.again {
			t.Errorf("%s: watch %v, still stepping %v with %d step requests, want %v", name, w, waiting, steps, tc.again)
		}

		select {
		case <-resumed:
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the thread was not let go", name)
		}
	}
}
