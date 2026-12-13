// Package monitor implements the bedside monitor: it watches what the browser
// actually plays, sounds the alarm, and drives the screen and volume.
package monitor

import "time"

// Stats is what the kiosk browser POSTs every second, read from
// RTCPeerConnection.getStats() and a WebAudio analyser.
type Stats struct {
	FramesDecoded uint64   `json:"frames_decoded"`
	VideoPackets  uint64   `json:"video_packets"`
	AudioPackets  uint64   `json:"audio_packets"`
	ICEState      string   `json:"ice_state"`
	LevelDBFS     *float64 `json:"level_dbfs"` // peak since the last post; nil if unknown
}

// State is the alarm state.
type State string

const (
	StateOK       State = "ok"
	StateAlarm    State = "alarm"
	StateSilenced State = "alarm-silenced"
)

// Reasons the alarm can fire.
const (
	ReasonNoVideo   = "no video"
	ReasonNoAudio   = "no sound"
	ReasonNoBrowser = "display not responding"
)

// Status is the result of evaluating the watchdog.
type Status struct {
	State    State    `json:"state"`
	Reasons  []string `json:"reasons"`
	Starting bool     `json:"starting"` // inside the startup grace period
}

// Watchdog decides whether to alarm, using only counters reported by the
// browser. A counter advances only when it goes up. A reconnect resets the
// counters to zero, which is not progress; counting up again from there is.
//
// It's not safe for concurrent use; Monitor holds a lock around it.
type Watchdog struct {
	stall       time.Duration
	grace       time.Duration
	expectAudio bool

	start     time.Time
	armed     bool // grace is over: elapsed, or the stream came up once
	lastPost  time.Time
	lastVideo time.Time
	lastAudio time.Time
	frames    uint64
	audioPkts uint64
	silenced  bool
}

// NewWatchdog starts the grace period at now.
func NewWatchdog(now time.Time, stall, grace time.Duration, expectAudio bool) *Watchdog {
	return &Watchdog{
		stall: stall, grace: grace, expectAudio: expectAudio,
		start: now, lastPost: now, lastVideo: now, lastAudio: now,
	}
}

// Observe records a stats post from the browser.
func (w *Watchdog) Observe(now time.Time, s Stats) {
	w.lastPost = now
	if s.FramesDecoded > w.frames {
		w.lastVideo = now
		w.armed = true // the stream works; any later loss is real
	}
	if s.AudioPackets > w.audioPkts {
		w.lastAudio = now
	}
	w.frames, w.audioPkts = s.FramesDecoded, s.AudioPackets
}

// SinceVideo is how long ago the browser last decoded a new frame.
func (w *Watchdog) SinceVideo(now time.Time) time.Duration { return now.Sub(w.lastVideo) }

// Silence mutes the tone until the stream recovers. It returns false if
// there's no alarm to silence.
func (w *Watchdog) Silence(now time.Time) bool {
	if st := w.Evaluate(now); st.State != StateAlarm {
		return false
	}
	w.silenced = true
	return true
}

// Evaluate returns the current status. Recovery clears the silence, so the
// next failure alarms again.
func (w *Watchdog) Evaluate(now time.Time) Status {
	if !w.armed && now.Sub(w.start) >= w.grace {
		w.armed = true
	}
	var reasons []string
	if now.Sub(w.lastPost) > w.stall {
		reasons = append(reasons, ReasonNoBrowser)
	} else {
		if now.Sub(w.lastVideo) > w.stall {
			reasons = append(reasons, ReasonNoVideo)
		}
		if w.expectAudio && now.Sub(w.lastAudio) > w.stall {
			reasons = append(reasons, ReasonNoAudio)
		}
	}
	switch {
	case len(reasons) == 0:
		w.silenced = false
		return Status{State: StateOK, Reasons: []string{}}
	case !w.armed:
		return Status{State: StateOK, Reasons: reasons, Starting: true}
	case w.silenced:
		return Status{State: StateSilenced, Reasons: reasons}
	default:
		return Status{State: StateAlarm, Reasons: reasons}
	}
}
