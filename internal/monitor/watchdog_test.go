package monitor

import (
	"slices"
	"testing"
	"time"
)

const (
	stall = 10 * time.Second
	grace = 90 * time.Second
)

var t0 = time.Date(2026, 12, 11, 22, 0, 0, 0, time.UTC)

func at(s float64) time.Time { return t0.Add(time.Duration(s * float64(time.Second))) }

// feed posts healthy stats once a second from `from` to `to` (inclusive),
// continuing the counters in c.
type counters struct{ frames, audio uint64 }

func (c *counters) feed(w *Watchdog, from, to float64) {
	for s := from; s <= to; s++ {
		c.frames += 15
		c.audio += 50
		w.Observe(at(s), Stats{FramesDecoded: c.frames, AudioPackets: c.audio})
	}
}

func expect(t *testing.T, w *Watchdog, s float64, state State, reasons ...string) Status {
	t.Helper()
	st := w.Evaluate(at(s))
	if st.State != state {
		t.Fatalf("t=%gs: state %q, want %q (reasons %v)", s, st.State, state, st.Reasons)
	}
	if reasons != nil && !slices.Equal(st.Reasons, reasons) {
		t.Fatalf("t=%gs: reasons %v, want %v", s, st.Reasons, reasons)
	}
	return st
}

func TestGraceThenAlarmWhenNothingArrives(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	st := expect(t, w, 30, StateOK)
	if !st.Starting {
		t.Error("should report starting during grace")
	}
	expect(t, w, 89, StateOK)
	expect(t, w, 91, StateAlarm, ReasonNoBrowser)
}

func TestStreamUpEndsGraceEarly(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 5, 20)
	expect(t, w, 20, StateOK)
	// Frames freeze at t=20 but posts continue: alarm at 10 s, well
	// inside the 90 s grace window.
	for s := 21.0; s <= 31; s++ {
		c.audio += 50
		w.Observe(at(s), Stats{FramesDecoded: c.frames, AudioPackets: c.audio})
	}
	expect(t, w, 29, StateOK)
	expect(t, w, 31, StateAlarm, ReasonNoVideo)
}

func TestAudioStall(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 1, 10)
	for s := 11.0; s <= 25; s++ {
		c.frames += 15 // video fine, audio packets stuck
		w.Observe(at(s), Stats{FramesDecoded: c.frames, AudioPackets: c.audio})
	}
	expect(t, w, 25, StateAlarm, ReasonNoAudio)
}

func TestAudioNotExpected(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, false)
	var frames uint64
	for s := 1.0; s <= 30; s++ {
		frames += 15
		w.Observe(at(s), Stats{FramesDecoded: frames})
	}
	expect(t, w, 30, StateOK)
}

func TestBrowserStopsPosting(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 1, 20)
	expect(t, w, 30, StateOK)
	expect(t, w, 30.5, StateAlarm, ReasonNoBrowser)
}

func TestReconnectResetCountsAsAdvance(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 1, 10)
	// Page reload: counters restart from zero and climb again.
	c = counters{}
	c.feed(w, 11, 25)
	expect(t, w, 25, StateOK)
}

func TestResetToZeroIsNotProgress(t *testing.T) {
	// Found in the browser test: the page reconnects 5 s into an outage,
	// the counters drop to zero and stay there. That must not restart the
	// stall timer, or the alarm comes 15 s late.
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 1, 10)
	for s := 11.0; s <= 21; s++ {
		var st Stats
		if s < 15 {
			st = Stats{FramesDecoded: c.frames, AudioPackets: c.audio}
		}
		w.Observe(at(s), st)
	}
	expect(t, w, 20.5, StateAlarm, ReasonNoVideo, ReasonNoAudio)
}

func TestSilenceUntilRecovery(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 1, 10)
	expect(t, w, 25, StateAlarm)

	if !w.Silence(at(25)) {
		t.Fatal("Silence refused during alarm")
	}
	expect(t, w, 40, StateSilenced)
	expect(t, w, 600, StateSilenced) // stays silenced while still broken

	// Recovery re-arms.
	c.feed(w, 601, 605)
	expect(t, w, 605, StateOK)
	// The next failure alarms again, not silenced.
	expect(t, w, 620, StateAlarm)
}

func TestSilenceWithoutAlarm(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	var c counters
	c.feed(w, 1, 10)
	if w.Silence(at(10)) {
		t.Error("Silence accepted with no alarm")
	}
	// And it must not pre-silence a later alarm.
	expect(t, w, 25, StateAlarm)
}

func TestSilenceDuringGraceRefused(t *testing.T) {
	w := NewWatchdog(t0, stall, grace, true)
	if w.Silence(at(30)) {
		t.Error("Silence accepted during grace")
	}
}
