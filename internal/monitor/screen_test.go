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

	s.Activity(at(100)) // touch
	check(159, false, true)
	check(161, false, false)

	s.Level(at(200), -50) // quiet: no wake
	check(200, false, false)
	s.Level(at(200), -20) // loud
	check(229, false, true)
	check(231, false, false)

	check(300, true, true) // alarm keeps it on
}
