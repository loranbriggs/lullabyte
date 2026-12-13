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
	s.Level(at(69), -10) // ignored for 60 s after the button
	if s.On(at(69), false) || reason(69, false) != ScreenButton {
		t.Errorf("sound just after the button: %s", reason(69, false))
	}
	s.Level(at(70), -10)
	if !s.On(at(70), false) || reason(70, false) != ScreenSound {
		t.Errorf("sound: %s", reason(70, false))
	}
	if s.On(at(101), false) || reason(101, false) != ScreenTimer {
		t.Errorf("after the hold: %s", reason(101, false))
	}
	s.Wake(at(110), ScreenTouch)
	if !s.On(at(169), false) || reason(169, false) != ScreenTouch {
		t.Error("touch restarts the 60 s timer")
	}
	if s.On(at(171), false) || reason(171, false) != ScreenTimer {
		t.Error("timer turns it off")
	}

	s.Off(at(200))
	s.Wake(at(201), ScreenTouch) // a touch ends the quiet period
	s.Level(at(250), -10)
	if !s.On(at(279), false) {
		t.Error("sound should hold the screen on after a touch")
	}
}
