package monitor

import (
	"testing"
	"time"
)

func TestScreen(t *testing.T) {
	s := NewScreen(t0, 60*time.Second, 30*time.Second, -35)
	check := func(sec float64, alarm, want bool) {
		t.Helper()
		if got := s.On(at(sec), alarm); got != want {
			t.Errorf("t=%gs alarm=%v: on=%v, want %v", sec, alarm, got, want)
		}
	}
	check(59, false, true) // on at boot
	check(61, false, false)

	s.Wake(at(100), ScreenTouch)
	check(159, false, true)
	check(161, false, false)

	s.Level(at(200), -50) // quiet: no wake
	check(200, false, false)
	s.Level(at(200), -20) // loud
	check(229, false, true)
	check(231, false, false)

	check(300, true, true) // alarm keeps it on
}

func TestScreenOffAndReasons(t *testing.T) {
	s := NewScreen(t0, 60*time.Second, 30*time.Second, -35)
	reason := func(sec float64, alarm bool) string {
		return s.Reason(at(sec), alarm, s.On(at(sec), alarm))
	}
	if got := reason(1, false); got != ScreenBoot {
		t.Errorf("boot: %s", got)
	}
	s.Level(at(5), -10)
	s.Off(at(10)) // the button also cancels the loud-sound hold
	if s.On(at(10), false) || reason(10, false) != ScreenButton {
		t.Errorf("button: on=%v %s", s.On(at(10), false), reason(10, false))
	}
	if !s.On(at(11), true) || reason(11, true) != ScreenSignalLoss {
		t.Error("alarm overrides the button")
	}
	s.Level(at(20), -10)
	if !s.On(at(20), false) || reason(20, false) != ScreenSound {
		t.Errorf("sound: %s", reason(20, false))
	}
	if s.On(at(51), false) || reason(51, false) != ScreenTimer {
		t.Errorf("after the hold: %s", reason(51, false))
	}
	s.Wake(at(60), ScreenTouch)
	if !s.On(at(119), false) || reason(119, false) != ScreenTouch {
		t.Error("touch restarts the 60 s timer")
	}
	if s.On(at(121), false) || reason(121, false) != ScreenTimer {
		t.Error("timer turns it off")
	}
}
