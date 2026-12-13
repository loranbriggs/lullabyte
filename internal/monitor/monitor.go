package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"lullabyte/internal/config"
)

// ToneControl starts and stops the alarm sound.
type ToneControl interface {
	Start()
	Stop()
}

// VolumeControl reads and sets the output volume in percent.
type VolumeControl interface {
	Get() (int, error)
	Set(pct int) error
}

// BacklightControl switches the display backlight.
type BacklightControl interface {
	Set(on bool, pct int) error
}

// View is the state the UI renders. It's returned from every API call.
type View struct {
	Status
	ScreenOn bool `json:"screen_on"`
	Volume   int  `json:"volume"` // -1 if unknown
}

// Monitor ties the watchdog, alarm tone, screen and volume together.
type Monitor struct {
	cfg       config.Config
	log       *slog.Logger
	web       fs.FS
	tone      ToneControl
	volume    VolumeControl
	backlight BacklightControl // nil when there is no backlight (laptop dev)
	now       func() time.Time

	mu        sync.Mutex
	wd        *Watchdog
	screen    *Screen
	view      View
	ice       string
	blApplied *bool
	noSignal  bool // no new frame for NoSignalAfter

	screenLogged bool
}

// NoSignalAfter is how long without a new frame before the screen wakes by
// itself. The UI shows "No signal" after the same time.
const NoSignalAfter = 10 * time.Second

// Options are the dependencies of a Monitor.
type Options struct {
	Config    config.Config
	Log       *slog.Logger
	Web       fs.FS
	Tone      ToneControl
	Volume    VolumeControl
	Backlight BacklightControl
	Now       func() time.Time
}

// New builds a Monitor; the grace period starts now.
func New(o Options) *Monitor {
	if o.Now == nil {
		o.Now = time.Now
	}
	now := o.Now()
	m := &Monitor{
		cfg: o.Config, log: o.Log, web: o.Web, tone: o.Tone, volume: o.Volume,
		backlight: o.Backlight, now: o.Now,
		wd:     NewWatchdog(now, o.Config.AlarmStall, o.Config.AlarmGrace, o.Config.ExpectAudio),
		screen: NewScreen(now, o.Config.ScreenSleep, o.Config.WakeHold, o.Config.WakeDBFS),
	}
	m.view.Volume = -1
	if v, err := m.volume.Get(); err == nil {
		m.view.Volume = v
	} else {
		m.log.Warn("can't read volume", "err", err)
	}
	m.updateLocked()
	return m
}

// Run evaluates the watchdog periodically until ctx is cancelled, so the
// alarm fires even when the browser has stopped posting.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.tone.Stop()
			return
		case <-t.C:
			m.mu.Lock()
			m.updateLocked()
			m.mu.Unlock()
		}
	}
}

// updateLocked re-evaluates everything and applies side effects. m.mu must be
// held.
func (m *Monitor) updateLocked() View {
	now := m.now()
	prev := m.view.Status
	st := m.wd.Evaluate(now)

	if st.State != prev.State {
		switch st.State {
		case StateAlarm:
			m.log.Error("ALARM", "reasons", strings.Join(st.Reasons, ", "))
			m.screen.Wake(now, ScreenSignalLoss)
			m.raiseVolumeLocked()
		case StateSilenced:
			m.log.Warn("alarm silenced", "reasons", strings.Join(st.Reasons, ", "))
		case StateOK:
			if prev.State != "" {
				m.log.Info("alarm cleared; stream recovered")
				m.screen.Wake(now, ScreenSignalRestored) // show the picture that came back
			}
		}
	} else if st.State == StateAlarm && strings.Join(st.Reasons, ",") != strings.Join(prev.Reasons, ",") {
		m.log.Error("ALARM", "reasons", strings.Join(st.Reasons, ", "))
	}
	if st.Starting != prev.Starting && !st.Starting && prev.State != "" {
		m.log.Info("startup grace over")
	}

	// Volume 0 means the parent chose silence: the alarm is visual only.
	if st.State == StateAlarm && m.view.Volume != 0 {
		m.tone.Start()
	} else {
		m.tone.Stop()
	}

	// A lost or frozen stream wakes the screen once, before the alarm does.
	stalled := m.wd.SinceVideo(now) > NoSignalAfter
	if stalled && !m.noSignal {
		m.log.Warn("no new frame from the camera", "for", m.wd.SinceVideo(now).Round(time.Second).String())
		m.screen.Wake(now, ScreenSignalLoss)
	}
	m.noSignal = stalled

	alarm := st.State == StateAlarm
	on := m.screen.On(now, alarm)
	if !m.screenLogged || on != m.view.ScreenOn {
		state := "off"
		if on {
			state = "on"
		}
		m.log.Info("screen "+state, "reason", m.screen.Reason(now, alarm, on))
		m.screenLogged = true
	}
	if m.backlight != nil && (m.blApplied == nil || *m.blApplied != on) {
		if err := m.backlight.Set(on, m.cfg.Brightness); err != nil {
			m.log.Error("backlight", "err", err)
		} else {
			m.blApplied = &on
		}
	}

	m.view.Status = st
	m.view.ScreenOn = on
	return m.view
}

func (m *Monitor) raiseVolumeLocked() {
	if m.view.Volume == 0 {
		m.log.Warn("volume is muted: alarm is visual only, no tone")
		return
	}
	if m.view.Volume >= 0 && m.view.Volume >= m.cfg.AlarmMinVolume {
		return
	}
	if err := m.volume.Set(m.cfg.AlarmMinVolume); err != nil {
		m.log.Error("can't raise volume for alarm", "err", err)
		return
	}
	m.log.Info("volume raised for alarm", "from", m.view.Volume, "to", m.cfg.AlarmMinVolume)
	m.view.Volume = m.cfg.AlarmMinVolume
}

// Handler serves the UI and the JSON API.
func (m *Monitor) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", noCache(http.FileServerFS(m.web)))
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"whep_url":      m.cfg.WHEPURL,
			"stall_seconds": m.cfg.AlarmStall.Seconds(),
			"expect_audio":  m.cfg.ExpectAudio,
			"screen_rotate": m.cfg.ScreenRotate,
			"wake_dbfs":     m.cfg.WakeDBFS,
		})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		v := m.updateLocked()
		m.mu.Unlock()
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /api/stats", func(w http.ResponseWriter, r *http.Request) {
		var s Stats
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		now := m.now()
		m.wd.Observe(now, s)
		if s.LevelDBFS != nil {
			m.screen.Level(now, *s.LevelDBFS)
		}
		if s.ICEState != m.ice {
			m.log.Info("browser connection", "ice", s.ICEState)
			m.ice = s.ICEState
		}
		v := m.updateLocked()
		m.mu.Unlock()
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /api/wake", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.screen.Wake(m.now(), ScreenTouch)
		v := m.updateLocked()
		m.mu.Unlock()
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /api/screen-off", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.screen.Off(m.now())
		v := m.updateLocked()
		m.mu.Unlock()
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /api/silence", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		now := m.now()
		m.screen.Wake(now, ScreenTouch)
		m.wd.Silence(now)
		v := m.updateLocked()
		m.mu.Unlock()
		writeJSON(w, v)
	})
	mux.HandleFunc("POST /api/volume", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Volume *int `json:"volume"`
		}
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req)
		if err == nil && req.Volume == nil {
			err = errors.New("missing volume")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		pct := max(0, min(100, *req.Volume))
		m.mu.Lock()
		defer m.mu.Unlock()
		m.screen.Wake(m.now(), ScreenTouch)
		if err := m.volume.Set(pct); err != nil {
			m.log.Error("set volume", "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		m.view.Volume = pct
		writeJSON(w, m.updateLocked())
	})
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// noCache keeps Chromium from serving a stale UI after a redeploy.
func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}
