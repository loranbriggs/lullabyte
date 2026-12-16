package monitor

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAlarmWAV(t *testing.T) {
	w := AlarmWAV()
	if string(w[0:4]) != "RIFF" || string(w[8:16]) != "WAVEfmt " || string(w[36:40]) != "data" {
		t.Fatal("bad header")
	}
	dataLen := binary.LittleEndian.Uint32(w[40:44])
	if int(dataLen)+44 != len(w) {
		t.Errorf("data length %d, file %d", dataLen, len(w))
	}
	secs := float64(dataLen) / 2 / toneRate
	if secs < 3 || secs > 4 {
		t.Errorf("tone is %.1fs long", secs)
	}
	pcm := make([]int16, dataLen/2)
	if err := binary.Read(bytes.NewReader(w[44:]), binary.LittleEndian, pcm); err != nil {
		t.Fatal(err)
	}
	peakAt := func(from, to float64) float64 {
		var peak float64
		for _, s := range pcm[int(from*toneRate):int(to*toneRate)] {
			peak = max(peak, math.Abs(float64(s))/math.MaxInt16)
		}
		return peak
	}
	// Soft: well under full scale, so the volume control has headroom, and
	// not silent. It rings out and leaves a gap before the next strike.
	if p := peakAt(0, 0.1); p < 0.2 || p > 0.6 {
		t.Errorf("strike peak %.2f, want 0.2 to 0.6 of full scale", p)
	}
	if p := peakAt(1.0, 1.2); p > 0.25 {
		t.Errorf("still %.2f after 1 s; it should be dying away", p)
	}
	if p := peakAt(secs-0.3, secs-0.01); p > 0.001 {
		t.Errorf("tail is %.4f, want silence before the loop restarts", p)
	}
	if pcm[0] != 0 {
		t.Errorf("starts at %d, want 0 (no click)", pcm[0])
	}
}

func TestToneStartStop(t *testing.T) {
	var started int
	tone := NewTone("default", slog.New(slog.NewTextHandler(io.Discard, nil)))
	tone.Command = func(ctx context.Context, _ string, args ...string) *exec.Cmd {
		started++
		if !slices.Equal(args, []string{"-q", "-D", "default", "-"}) {
			t.Errorf("args %v", args)
		}
		return exec.CommandContext(ctx, "sleep", "10")
	}
	tone.Start()
	tone.Start() // idempotent
	if !tone.Playing() {
		t.Fatal("not playing")
	}
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	tone.Stop()
	if time.Since(start) > 2*time.Second {
		t.Error("Stop took too long")
	}
	if tone.Playing() || started != 1 {
		t.Errorf("playing=%v started=%d", tone.Playing(), started)
	}
	tone.Stop() // no-op
}

func TestMixer(t *testing.T) {
	var calls [][]string
	m := &Mixer{Card: "Headphones", Control: "PCM", Run: func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		if args[len(args)-2] == "sget" || args[len(args)-1] == "PCM" {
			return []byte(`Simple mixer control 'PCM',0
  Capabilities: pvolume pvolume-joined pswitch pswitch-joined
  Playback channels: Mono
  Limits: Playback -10239 - 400
  Mono: Playback -2000 [57%] [-20.00dB] [on]
`), nil
		}
		return nil, nil
	}}
	v, err := m.Get()
	if err != nil || v != 57 {
		t.Fatalf("Get = %d, %v", v, err)
	}
	if err := m.Set(150); err != nil {
		t.Fatal(err)
	}
	last := strings.Join(calls[len(calls)-1], " ")
	if last != "-q -M -c Headphones sset PCM 100% unmute" {
		t.Errorf("set call %q", last)
	}
}

func TestMixerRetryWithoutUnmute(t *testing.T) {
	var calls []string
	m := &Mixer{Card: "c", Control: "x", Run: func(args ...string) ([]byte, error) {
		s := strings.Join(args, " ")
		calls = append(calls, s)
		if strings.HasSuffix(s, "unmute") {
			return []byte("Invalid command!"), errors.New("exit 1")
		}
		return nil, nil
	}}
	if err := m.Set(40); err != nil || len(calls) != 2 {
		t.Errorf("err=%v calls=%v", err, calls)
	}
}

func TestBacklight(t *testing.T) {
	class := t.TempDir()
	dir := filepath.Join(class, "10-0045")
	os.MkdirAll(dir, 0o755)
	for name, v := range map[string]string{"max_brightness": "255\n", "brightness": "255\n", "bl_power": "0\n"} {
		os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644)
	}
	b, err := findBacklight("", class)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		v, _ := os.ReadFile(filepath.Join(dir, name))
		return string(bytes.TrimSpace(v))
	}
	if err := b.Set(true, 60); err != nil {
		t.Fatal(err)
	}
	if read("brightness") != "153" || read("bl_power") != "0" {
		t.Errorf("on: brightness=%s bl_power=%s", read("brightness"), read("bl_power"))
	}
	if err := b.Set(false, 60); err != nil {
		t.Fatal(err)
	}
	if read("bl_power") != "4" {
		t.Errorf("off: bl_power=%s", read("bl_power"))
	}

	// Without bl_power, off means brightness 0.
	os.Remove(filepath.Join(dir, "bl_power"))
	b.Set(false, 60)
	if read("brightness") != "0" {
		t.Errorf("off without bl_power: brightness=%s", read("brightness"))
	}

	if _, err := findBacklight("", t.TempDir()); err == nil {
		t.Error("want error for empty class dir")
	}
}
