package monitor

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"math"
	"os/exec"
	"sync"
	"time"
)

const toneRate = 48000

// The alarm is a soft bell: a G5 strike with five decaying sine partials,
// repeating every chimePeriod. web/app.js plays the same chime as the page's
// backup, so keep the two in step.
const (
	chimeBase   = 784.0 // G5, Hz
	chimeGain   = 0.5   // overall level; a bell's partials add up to about 1
	chimeAttack = 0.006 // seconds to reach each partial's peak
	chimeFloor  = 0.0001
	chimePeriod = 3600 * time.Millisecond
)

// {frequency ratio, peak gain, decay seconds}
var chimePartials = [][3]float64{{1, 0.55, 2.6}, {2, 0.22, 1.8}, {2.76, 0.16, 1.3}, {5.4, 0.07, 0.7}, {8.93, 0.035, 0.35}}

// chimeSample is the bell at t seconds after the strike. Each partial's gain
// ramps exponentially up to its peak and back down, like WebAudio's
// exponentialRampToValueAtTime.
func chimeSample(t float64) float64 {
	var v float64
	for _, p := range chimePartials {
		ratio, amp, decay := p[0], p[1], p[2]
		var g float64
		switch {
		case t < 0 || t >= decay:
			continue
		case t < chimeAttack:
			g = chimeFloor * math.Pow(amp/chimeFloor, t/chimeAttack)
		default:
			g = amp * math.Pow(chimeFloor/amp, (t-chimeAttack)/(decay-chimeAttack))
		}
		v += g * math.Sin(2*math.Pi*chimeBase*ratio*t)
	}
	return v * chimeGain
}

// AlarmWAV returns one chime followed by silence, chimePeriod long, as a
// 16-bit mono WAV. Tone repeats it. It's generated rather than stored so the
// repo holds no binary assets.
func AlarmWAV() []byte {
	pcm := make([]int16, int(chimePeriod.Seconds()*toneRate))
	for i := range pcm {
		pcm[i] = int16(chimeSample(float64(i)/toneRate) * math.MaxInt16)
	}

	var b bytes.Buffer
	dataLen := uint32(len(pcm) * 2)
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, 36+dataLen)
	b.WriteString("WAVEfmt ")
	for _, v := range []any{
		uint32(16), uint16(1), uint16(1), // fmt chunk size, PCM, mono
		uint32(toneRate), uint32(toneRate * 2), uint16(2), uint16(16),
	} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, dataLen)
	binary.Write(&b, binary.LittleEndian, pcm)
	return b.Bytes()
}

// Tone loops the alarm sound through ALSA with aplay, independent of the
// browser.
type Tone struct {
	Device  string
	Log     *slog.Logger
	Command func(ctx context.Context, name string, args ...string) *exec.Cmd

	wav    []byte
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewTone returns a stopped Tone playing to the given ALSA device.
func NewTone(device string, log *slog.Logger) *Tone {
	return &Tone{Device: device, Log: log, Command: exec.CommandContext, wav: AlarmWAV()}
}

// Playing reports whether the tone loop is running.
func (t *Tone) Playing() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancel != nil
}

// Start begins looping the tone. It's a no-op if already playing.
func (t *Tone) Start() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel, t.done = cancel, make(chan struct{})
	go t.loop(ctx, t.done)
}

// Stop ends the tone and waits for aplay to exit.
func (t *Tone) Stop() {
	t.mu.Lock()
	cancel, done := t.cancel, t.done
	t.cancel, t.done = nil, nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (t *Tone) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	for ctx.Err() == nil {
		start := time.Now()
		cmd := t.Command(ctx, "aplay", "-q", "-D", t.Device, "-")
		cmd.Stdin = bytes.NewReader(t.wav)
		if out, err := cmd.CombinedOutput(); err != nil && ctx.Err() == nil {
			t.Log.Error("alarm tone failed", "err", err, "output", string(bytes.TrimSpace(out)))
		}
		// Don't spin if aplay fails or returns early (e.g. the null device).
		if wait := time.Second - time.Since(start); wait > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
	}
}
