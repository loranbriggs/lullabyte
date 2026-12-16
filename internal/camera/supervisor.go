package camera

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"lullabyte/internal/config"
)

// Supervisor keeps one ffmpeg process running and restarts it when the frame
// counter stalls, the process exits, or the mic comes back after being missing.
type Supervisor struct {
	Cfg config.Config
	Log *slog.Logger

	// Hooks, replaceable in tests.
	FFmpeg       string // binary, default "ffmpeg"
	Command      func(ctx context.Context, name string, args ...string) *exec.Cmd
	VideoPresent func(path string) bool
	AudioPresent func(id string) bool
	SetControls  func(path string)
	SetMic       func(card, control string, pct int) error

	MinBackoff  time.Duration // default 1s
	MaxBackoff  time.Duration // default 10s
	HealthyRun  time.Duration // a run this long resets the backoff, default 10s
	CheckPeriod time.Duration // how often stall/mic checks run, default 500ms
}

// NewSupervisor returns a Supervisor wired to the real system.
func NewSupervisor(cfg config.Config, log *slog.Logger) *Supervisor {
	l := SystemLister()
	return &Supervisor{Cfg: cfg, Log: log, AudioPresent: l.AudioPresent}
}

func (s *Supervisor) defaults() {
	if s.FFmpeg == "" {
		s.FFmpeg = "ffmpeg"
	}
	if s.Command == nil {
		s.Command = exec.CommandContext
	}
	if s.VideoPresent == nil {
		s.VideoPresent = VideoPresent
	}
	if s.AudioPresent == nil {
		s.AudioPresent = SystemLister().AudioPresent
	}
	if s.SetControls == nil {
		s.SetControls = setCameraControls
	}
	if s.SetMic == nil {
		s.SetMic = func(card, control string, pct int) error { return SetMicVolume(amixer, card, control, pct) }
	}
	if s.MinBackoff == 0 {
		s.MinBackoff = time.Second
	}
	if s.MaxBackoff == 0 {
		s.MaxBackoff = 10 * time.Second
	}
	if s.HealthyRun == 0 {
		s.HealthyRun = 10 * time.Second
	}
	if s.CheckPeriod == 0 {
		s.CheckPeriod = 500 * time.Millisecond
	}
}

func (s *Supervisor) videoPresent() bool {
	return s.Cfg.VideoDevice == TestVideoSource || s.VideoPresent(s.Cfg.VideoDevice)
}

func (s *Supervisor) audioPresent() bool {
	return s.Cfg.AudioDevice == TestAudioSource || s.AudioPresent(s.Cfg.AudioDevice)
}

// Run blocks until ctx is cancelled.
func (s *Supervisor) Run(ctx context.Context) {
	s.defaults()
	backoff := s.MinBackoff
	for ctx.Err() == nil {
		if !s.videoPresent() {
			s.Log.Error("camera not found; is it plugged in?", "device", s.Cfg.VideoDevice)
		} else {
			withAudio := s.Cfg.AudioEnabled() && s.audioPresent()
			if s.Cfg.AudioEnabled() && !withAudio {
				s.Log.Error("microphone not found; streaming video only", "device", s.Cfg.AudioDevice)
			}
			if s.Cfg.VideoDevice != TestVideoSource {
				s.SetControls(s.Cfg.VideoDevice)
			}
			if withAudio && s.Cfg.MicVolume >= 0 && s.Cfg.AudioDevice != TestAudioSource {
				if err := s.SetMic(s.Cfg.AudioDevice, s.Cfg.MicControl, s.Cfg.MicVolume); err != nil {
					s.Log.Error("couldn't set the microphone volume; check LULLABYTE_MIC_CONTROL", "card", s.Cfg.AudioDevice, "control", s.Cfg.MicControl, "err", err)
				} else {
					s.Log.Info("microphone volume set", "card", s.Cfg.AudioDevice, "control", s.Cfg.MicControl, "percent", s.Cfg.MicVolume)
				}
			}
			start := time.Now()
			reason := s.runOnce(ctx, withAudio)
			if ctx.Err() != nil {
				return
			}
			s.Log.Warn("ffmpeg stopped; restarting", "reason", reason, "ran", time.Since(start).Round(time.Second), "backoff", backoff)
			if time.Since(start) >= s.HealthyRun {
				backoff = s.MinBackoff
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, s.MaxBackoff)
	}
}

// runOnce starts ffmpeg and returns why it ended.
func (s *Supervisor) runOnce(ctx context.Context, withAudio bool) string {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	args := BuildArgs(s.Cfg, withAudio)
	cmd := s.Command(cctx, s.FFmpeg, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "pipe: " + err.Error()
	}
	cmd.Stderr = &lineLogger{log: s.Log, limit: 20, per: 10 * time.Second}
	if err := cmd.Start(); err != nil {
		return "start: " + err.Error()
	}
	s.Log.Info("ffmpeg started", "pid", cmd.Process.Pid, "audio", withAudio, "device", s.Cfg.VideoDevice)

	var mu sync.Mutex
	lastAdvance := time.Now()
	var lastFrame int64 = -1
	firstFrame := false
	go parseProgress(stdout, func(frame int64, _ string) {
		mu.Lock()
		defer mu.Unlock()
		if frame > lastFrame {
			lastFrame, lastAdvance = frame, time.Now()
			if !firstFrame && frame > 0 {
				firstFrame = true
				s.Log.Info("streaming")
			}
		}
	})

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	tick := time.NewTicker(s.CheckPeriod)
	defer tick.Stop()
	reason := ""
	for {
		select {
		case err := <-exited:
			if reason != "" {
				return reason
			}
			if err != nil {
				return "exited: " + err.Error()
			}
			return "exited"
		case <-tick.C:
			if reason != "" {
				continue // already stopping
			}
			mu.Lock()
			stalled := time.Since(lastAdvance)
			started := firstFrame
			mu.Unlock()
			limit := s.Cfg.StallTimeout
			if !started {
				limit *= 2 // opening the camera and encoder takes a moment
			}
			switch {
			case stalled > limit:
				reason = "no new frames for " + stalled.Round(100*time.Millisecond).String()
				cancel()
			case !withAudio && s.Cfg.AudioEnabled() && s.audioPresent():
				reason = "microphone is back"
				cancel()
			}
		}
	}
}

// parseProgress reads ffmpeg -progress output (key=value lines) and reports
// the frame counter at the end of each block.
func parseProgress(r io.Reader, report func(frame int64, fps string)) {
	sc := bufio.NewScanner(r)
	var frame int64 = -1
	var fps string
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		switch k {
		case "frame":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				frame = n
			}
		case "fps":
			fps = v
		case "progress":
			if frame >= 0 {
				report(frame, fps)
			}
		}
	}
	_, _ = io.Copy(io.Discard, r)
}

// lineLogger forwards ffmpeg stderr to the log, at most limit lines per period
// so a noisy warning can't flood the RAM-backed journal.
type lineLogger struct {
	log     *slog.Logger
	limit   int
	per     time.Duration
	buf     []byte
	window  time.Time
	count   int
	dropped int
}

func (l *lineLogger) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := strings.IndexByte(string(l.buf), '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
		if line == "" {
			continue
		}
		now := time.Now()
		if now.Sub(l.window) > l.per {
			if l.dropped > 0 {
				l.log.Warn("ffmpeg: lines dropped", "count", l.dropped)
			}
			l.window, l.count, l.dropped = now, 0, 0
		}
		if l.count >= l.limit {
			l.dropped++
			continue
		}
		l.count++
		l.log.Warn("ffmpeg: " + line)
	}
	return len(p), nil
}

// setCameraControls stops UVC cameras from lowering the frame rate in the
// dark. Kernels name the control differently, so try both and ignore errors.
func setCameraControls(path string) {
	for _, ctrl := range []string{"exposure_dynamic_framerate=0", "exposure_auto_priority=0"} {
		_ = exec.Command("v4l2-ctl", "-d", path, "-c", ctrl).Run()
	}
}
