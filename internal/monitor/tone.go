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

// AlarmWAV returns a two-tone alarm (880 Hz / 660 Hz beeps, about 3 s long)
// as a 16-bit mono WAV. It's generated rather than stored so the repo holds no
// binary assets.
func AlarmWAV() []byte {
	var pcm []int16
	seg := func(freq float64, d time.Duration) {
		n := int(d.Seconds() * toneRate)
		fade := toneRate / 200 // 5 ms to avoid clicks
		for i := 0; i < n; i++ {
			if freq == 0 {
				pcm = append(pcm, 0)
				continue
			}
			x := 2 * math.Pi * freq * float64(i) / toneRate
			// A little third harmonic makes it cut through on small speakers.
			v := 0.75*math.Sin(x) + 0.2*math.Sin(3*x)
			env := 1.0
			if i < fade {
				env = float64(i) / float64(fade)
			} else if n-i < fade {
				env = float64(n-i) / float64(fade)
			}
			pcm = append(pcm, int16(v*env*math.MaxInt16*0.9))
		}
	}
	for range 3 {
		seg(880, 200*time.Millisecond)
		seg(0, 80*time.Millisecond)
		seg(660, 200*time.Millisecond)
		seg(0, 520*time.Millisecond)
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
