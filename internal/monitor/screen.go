package monitor

import "time"

// Why the screen turned on or off, for the log.
const (
	ScreenBoot           = "boot"
	ScreenButton         = "button"
	ScreenTimer          = "timer"
	ScreenTouch          = "touch"
	ScreenSound          = "sound"
	ScreenSignalLoss     = "signal-loss"
	ScreenSignalRestored = "signal-restored"
)

// ButtonQuiet is how long sound can't wake the screen after the Screen off
// button. Steady noise would otherwise turn it straight back on.
const ButtonQuiet = 60 * time.Second

// Screen decides whether the backlight should be on. The screen stays on for
// Sleep after the last wake (a touch, or an event worth showing), for Hold
// after the last loud sound, and the whole time an alarm is sounding.
type Screen struct {
	Sleep    time.Duration
	Hold     time.Duration
	WakeDBFS float64

	lastActivity time.Time
	lastLoud     time.Time
	wakeReason   string
	offByButton  bool
	quietUntil   time.Time // ignore sound until then
}

// NewScreen starts with the screen on.
func NewScreen(now time.Time, sleep, hold time.Duration, wakeDBFS float64) *Screen {
	return &Screen{Sleep: sleep, Hold: hold, WakeDBFS: wakeDBFS, lastActivity: now, wakeReason: ScreenBoot}
}

// Wake turns the screen on and restarts the inactivity timer.
func (s *Screen) Wake(now time.Time, reason string) {
	s.lastActivity = now
	s.wakeReason = reason
	s.offByButton = false
	s.quietUntil = time.Time{}
}

// Off turns the screen off now, the same way the inactivity timer does: it
// marks the timer as expired, so On reports false until the next wake. A
// sound that was holding the screen on no longer does, and no sound wakes it
// for ButtonQuiet. A touch, signal loss or an alarm still does.
func (s *Screen) Off(now time.Time) {
	s.lastActivity = now.Add(-s.Sleep)
	s.lastLoud = time.Time{}
	s.offByButton = true
	s.quietUntil = now.Add(ButtonQuiet)
}

// Level records the peak audio level from the nursery.
func (s *Screen) Level(now time.Time, dbfs float64) {
	if dbfs >= s.WakeDBFS && !now.Before(s.quietUntil) {
		s.lastLoud = now
		s.offByButton = false
	}
}

func (s *Screen) holding(now time.Time) bool {
	return !s.lastLoud.IsZero() && now.Sub(s.lastLoud) < s.Hold
}

// On reports whether the backlight should be on.
func (s *Screen) On(now time.Time, alarmSounding bool) bool {
	return alarmSounding || now.Sub(s.lastActivity) < s.Sleep || s.holding(now)
}

// Reason says why the screen is in the state On reported, for the log.
func (s *Screen) Reason(now time.Time, alarmSounding, on bool) string {
	switch {
	case !on && s.offByButton:
		return ScreenButton
	case !on:
		return ScreenTimer
	case alarmSounding:
		return ScreenSignalLoss
	case s.holding(now) && !s.lastLoud.Before(s.lastActivity):
		return ScreenSound
	default:
		return s.wakeReason
	}
}
