package camera

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lullabyte/internal/config"
)

// TestHelperProcess is a fake ffmpeg. FAKE_FFMPEG selects its behaviour:
//
//	run   - print progress forever
//	stall - print a few frames, then hang without progress
//	exit  - print a few frames, then exit 1
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("FAKE_FFMPEG")
	if mode == "" {
		return
	}
	for frame := 1; ; frame++ {
		if mode != "run" && frame > 3 {
			if mode == "exit" {
				fmt.Fprintln(os.Stderr, "fake ffmpeg: device gone")
				os.Exit(1)
			}
			time.Sleep(time.Hour)
		}
		fmt.Printf("frame=%d\nfps=15.0\nprogress=continue\n", frame)
		time.Sleep(20 * time.Millisecond)
	}
}

type fakeRunner struct {
	mu    sync.Mutex
	calls [][]string
	modes []string // mode per call; the last one repeats
}

func (f *fakeRunner) command(ctx context.Context, _ string, args ...string) *exec.Cmd {
	f.mu.Lock()
	n := len(f.calls)
	f.calls = append(f.calls, args)
	mode := f.modes[min(n, len(f.modes)-1)]
	f.mu.Unlock()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), "FAKE_FFMPEG="+mode)
	return cmd
}

func (f *fakeRunner) Calls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func testSupervisor(t *testing.T, f *fakeRunner) *Supervisor {
	cfg, err := config.FromMap(map[string]string{
		"LULLABYTE_VIDEO_DEVICE":         "/dev/v4l/by-id/cam",
		"LULLABYTE_AUDIO_DEVICE":         "Mic",
		"LULLABYTE_FFMPEG_STALL_SECONDS": "0.2",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &Supervisor{
		Cfg:          cfg,
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Command:      f.command,
		VideoPresent: func(string) bool { return true },
		AudioPresent: func(string) bool { return true },
		SetControls:  func(string) {},
		MinBackoff:   10 * time.Millisecond,
		MaxBackoff:   20 * time.Millisecond,
		CheckPeriod:  20 * time.Millisecond,
	}
}

func runFor(s *Supervisor, d time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	s.Run(ctx)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func hasAudio(args []string) bool { return slices.Contains(args, "alsa") }

func TestRestartsOnStall(t *testing.T) {
	f := &fakeRunner{modes: []string{"stall"}}
	s := testSupervisor(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	waitFor(t, "3 starts", func() bool { return len(f.Calls()) >= 3 })
	cancel()
	<-done
}

func TestRestartsOnExit(t *testing.T) {
	f := &fakeRunner{modes: []string{"exit"}}
	s := testSupervisor(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	waitFor(t, "3 starts", func() bool { return len(f.Calls()) >= 3 })
	cancel()
	<-done
}

func TestHealthyRunNotRestarted(t *testing.T) {
	f := &fakeRunner{modes: []string{"run"}}
	s := testSupervisor(t, f)
	runFor(s, 700*time.Millisecond)
	if n := len(f.Calls()); n != 1 {
		t.Errorf("healthy ffmpeg started %d times, want 1", n)
	}
}

func TestMicMissingThenBack(t *testing.T) {
	f := &fakeRunner{modes: []string{"run"}}
	s := testSupervisor(t, f)
	var micBack atomic.Bool
	s.AudioPresent = func(string) bool { return micBack.Load() }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	waitFor(t, "first start", func() bool { return len(f.Calls()) >= 1 })
	if hasAudio(f.Calls()[0]) {
		t.Error("first run should be video-only while the mic is missing")
	}
	micBack.Store(true)
	waitFor(t, "restart with audio", func() bool {
		c := f.Calls()
		return len(c) >= 2 && hasAudio(c[len(c)-1])
	})
	cancel()
	<-done
}

func TestWaitsForCamera(t *testing.T) {
	f := &fakeRunner{modes: []string{"run"}}
	s := testSupervisor(t, f)
	var present atomic.Bool
	s.VideoPresent = func(string) bool { return present.Load() }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if n := len(f.Calls()); n != 0 {
		t.Fatalf("started ffmpeg %d times without a camera", n)
	}
	present.Store(true)
	waitFor(t, "start once camera appears", func() bool { return len(f.Calls()) == 1 })
	cancel()
	<-done
}

func TestAudioDisabled(t *testing.T) {
	f := &fakeRunner{modes: []string{"run"}}
	s := testSupervisor(t, f)
	s.Cfg.AudioDevice = "none"
	runFor(s, 300*time.Millisecond)
	c := f.Calls()
	if len(c) != 1 || hasAudio(c[0]) {
		t.Errorf("calls = %v", c)
	}
}

func TestParseProgress(t *testing.T) {
	in := "frame=1\nfps=0.0\nprogress=continue\nframe=2\nfps=15.0\nbitrate=N/A\nprogress=continue\nframe=2\nprogress=end\n"
	var got []int64
	parseProgress(strings.NewReader(in), func(f int64, _ string) { got = append(got, f) })
	if !slices.Equal(got, []int64{1, 2, 2}) {
		t.Errorf("got %v", got)
	}
}

func TestBuildArgs(t *testing.T) {
	cfg, _ := config.FromMap(map[string]string{
		"LULLABYTE_VIDEO_DEVICE": "/dev/v4l/by-id/cam",
		"LULLABYTE_AUDIO_DEVICE": "C925e",
		"LULLABYTE_VIDEO_FORMAT": "yuyv",
	})
	a := strings.Join(BuildArgs(cfg, true), " ")
	for _, want := range []string{
		"-progress pipe:1",
		"-f v4l2 -input_format yuyv422 -video_size 640x480 -framerate 15 -ts mono2abs",
		"-i /dev/v4l/by-id/cam",
		"-f alsa -channels 1 -sample_rate 48000",
		"-i plughw:CARD=C925e",
		"-map 0:v:0 -map 1:a:0",
		"-c:v h264_v4l2m2m -pix_fmt yuv420p -b:v 1000k -g 15 -bf 0",
		"-c:a libopus -b:a 32k",
		"-f rtsp -rtsp_transport tcp -pkt_size 1200 rtsp://127.0.0.1:8554/nursery",
	} {
		if !strings.Contains(a, want) {
			t.Errorf("args missing %q:\n%s", want, a)
		}
	}

	v := strings.Join(BuildArgs(cfg, false), " ")
	if strings.Contains(v, "alsa") || strings.Contains(v, "1:a") || strings.Contains(v, "libopus") {
		t.Errorf("video-only args contain audio:\n%s", v)
	}

	cfg.VideoDevice, cfg.AudioDevice, cfg.VideoEncoder = TestVideoSource, TestAudioSource, "libx264"
	tsa := strings.Join(BuildArgs(cfg, true), " ")
	for _, want := range []string{"-f lavfi -i testsrc2=size=640x480:rate=15", "sine=", "-tune zerolatency"} {
		if !strings.Contains(tsa, want) {
			t.Errorf("test-source args missing %q:\n%s", want, tsa)
		}
	}
}

func TestSetsMicVolumeBeforeEachStart(t *testing.T) {
	f := &fakeRunner{modes: []string{"exit"}}
	s := testSupervisor(t, f)
	s.Cfg.MicVolume, s.Cfg.MicControl = 75, "Mic"
	var mu sync.Mutex
	var sets []string
	s.SetMic = func(card, control string, pct int) error {
		mu.Lock()
		defer mu.Unlock()
		sets = append(sets, fmt.Sprintf("%s/%s/%d", card, control, pct))
		return nil
	}
	runFor(s, 300*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	// One set before every start; the last may not have reached ffmpeg yet.
	if n := len(sets) - len(f.Calls()); len(sets) < 2 || n < 0 || n > 1 {
		t.Fatalf("%d sets for %d starts", len(sets), len(f.Calls()))
	}
	if sets[0] != "Mic/Mic/75" {
		t.Errorf("set %q", sets[0])
	}
}

func TestMicVolumeSkipped(t *testing.T) {
	cases := map[string]func(*Supervisor){
		"unset":       func(s *Supervisor) { s.Cfg.MicVolume = -1 },
		"audio none":  func(s *Supervisor) { s.Cfg.MicVolume, s.Cfg.AudioDevice = 75, "none" },
		"mic missing": func(s *Supervisor) { s.Cfg.MicVolume = 75; s.AudioPresent = func(string) bool { return false } },
		"test source": func(s *Supervisor) { s.Cfg.MicVolume, s.Cfg.AudioDevice = 75, TestAudioSource },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeRunner{modes: []string{"run"}}
			s := testSupervisor(t, f)
			var n atomic.Int32
			s.SetMic = func(string, string, int) error { n.Add(1); return nil }
			setup(s)
			runFor(s, 150*time.Millisecond)
			if n.Load() != 0 {
				t.Errorf("SetMic called %d times", n.Load())
			}
		})
	}
}

func TestMicVolumeFailureDoesNotStopStreaming(t *testing.T) {
	f := &fakeRunner{modes: []string{"run"}}
	s := testSupervisor(t, f)
	s.Cfg.MicVolume = 75
	s.SetMic = func(string, string, int) error { return errors.New("no such control") }
	runFor(s, 150*time.Millisecond)
	if len(f.Calls()) == 0 {
		t.Error("ffmpeg should still start when the mic volume can't be set")
	}
}
