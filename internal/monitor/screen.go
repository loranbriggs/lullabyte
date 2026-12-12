package monitor

import "time"

// Screen decides whether the backlight should be on. The screen stays on for
// Sleep after the last touch, for Hold after the last loud sound, and the
// whole time an alarm is sounding.
type Screen struct {
	Sleep    time.Duration
	Hold     time.Duration
	WakeDBFS float64

	lastActivity time.Time
	lastLoud     time.Time
}

// NewScreen starts with the screen on.
func NewScreen(now time.Time, sleep, hold time.Duration, wakeDBFS float64) *Screen {
	return &Screen{Sleep: sleep, Hold: hold, WakeDBFS: wakeDBFS, lastActivity: now}
}

// Activity records a touch (or another event worth showing, such as the
// alarm clearing).
func (s *Screen) Activity(now time.Time) { s.lastActivity = now }

// Level records the peak audio level from the nursery.
func (s *Screen) Level(now time.Time, dbfs float64) {
	if dbfs >= s.WakeDBFS {
		s.lastLoud = now
	}
}

// On reports whether the backlight should be on.
func (s *Screen) On(now time.Time, alarmSounding bool) bool {
	return alarmSounding ||
		now.Sub(s.lastActivity) < s.Sleep ||
		(!s.lastLoud.IsZero() && now.Sub(s.lastLoud) < s.Hold)
}
