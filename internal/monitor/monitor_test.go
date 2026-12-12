package monitor

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"lullabyte/internal/config"
)

type fakeTone struct{ playing bool }

func (f *fakeTone) Start() { f.playing = true }
func (f *fakeTone) Stop()  { f.playing = false }

type fakeVolume struct{ v int }

func (f *fakeVolume) Get() (int, error) { return f.v, nil }
func (f *fakeVolume) Set(p int) error   { f.v = p; return nil }

type fakeBacklight struct {
	on    bool
	pct   int
	calls int
}

func (f *fakeBacklight) Set(on bool, pct int) error { f.on, f.pct = on, pct; f.calls++; return nil }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(s float64)  { c.mu.Lock(); c.t = at(s); c.mu.Unlock() }

type rig struct {
	t    *testing.T
	m    *Monitor
	srv  *httptest.Server
	clk  *clock
	tone *fakeTone
	vol  *fakeVolume
	bl   *fakeBacklight
}

func newRig(t *testing.T) *rig {
	cfg, err := config.FromMap(map[string]string{"LULLABYTE_CAMERA_HOST": "cam"})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, clk: &clock{t: t0}, tone: &fakeTone{}, vol: &fakeVolume{v: 20}, bl: &fakeBacklight{}}
	r.m = New(Options{
		Config: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Web:  fstest.MapFS{"index.html": {Data: []byte("<h1>hi</h1>")}},
		Tone: r.tone, Volume: r.vol, Backlight: r.bl, Now: r.clk.Now,
	})
	r.srv = httptest.NewServer(r.m.Handler())
	t.Cleanup(r.srv.Close)
	return r
}

func (r *rig) post(path, body string) View {
	r.t.Helper()
	resp, err := http.Post(r.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		r.t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
	}
	var v View
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		r.t.Fatal(err)
	}
	return v
}

func (r *rig) tick(s float64) View {
	r.clk.Set(s)
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	return r.m.updateLocked()
}

// stream posts healthy stats each second over [from, to].
func (r *rig) stream(from, to float64, frames *int) View {
	var v View
	for s := from; s <= to; s++ {
		r.clk.Set(s)
		*frames += 15
		v = r.post("/api/stats", `{"frames_decoded":`+itoa(*frames)+`,"audio_packets":`+itoa(*frames*3)+`,"ice_state":"connected","level_dbfs":-60}`)
	}
	return v
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestMonitorAlarmFlow(t *testing.T) {
	r := newRig(t)
	frames := 0
	v := r.stream(1, 10, &frames)
	if v.State != StateOK || r.tone.playing {
		t.Fatalf("healthy: %+v tone=%v", v, r.tone.playing)
	}

	// Camera dies: browser keeps posting but counters freeze.
	for s := 11.0; s <= 22; s++ {
		r.clk.Set(s)
		v = r.post("/api/stats", `{"frames_decoded":`+itoa(frames)+`,"audio_packets":`+itoa(frames*3)+`}`)
	}
	if v.State != StateAlarm || !r.tone.playing {
		t.Fatalf("want alarm with tone: %+v tone=%v", v, r.tone.playing)
	}
	if r.vol.v != 70 || v.Volume != 70 {
		t.Errorf("volume not raised to floor: %d / %d", r.vol.v, v.Volume)
	}
	if !v.ScreenOn || !r.bl.on {
		t.Error("screen should be on during alarm")
	}

	v = r.post("/api/silence", `{}`)
	if v.State != StateSilenced || r.tone.playing {
		t.Fatalf("after silence: %+v tone=%v", v, r.tone.playing)
	}

	v = r.stream(23, 25, &frames)
	if v.State != StateOK || r.tone.playing {
		t.Fatalf("after recovery: %+v", v)
	}
}

func TestMonitorAlarmsWithoutPosts(t *testing.T) {
	r := newRig(t)
	frames := 0
	r.stream(1, 10, &frames)
	// Chromium dies: nothing posts, only the ticker evaluates.
	v := r.tick(21)
	if v.State != StateAlarm || !r.tone.playing || v.Reasons[0] != ReasonNoBrowser {
		t.Fatalf("%+v tone=%v", v, r.tone.playing)
	}
}

func TestMonitorScreenSleepAndWake(t *testing.T) {
	r := newRig(t)
	frames := 0
	v := r.stream(1, 70, &frames)
	if v.ScreenOn || r.bl.on {
		t.Fatal("screen should sleep after 60 s without touch")
	}
	calls := r.bl.calls
	r.stream(71, 75, &frames)
	if r.bl.calls != calls {
		t.Error("backlight rewritten without a change")
	}
	r.clk.Set(76)
	if v := r.post("/api/wake", `{}`); !v.ScreenOn || !r.bl.on || r.bl.pct != 60 {
		t.Errorf("wake: %+v bl=%+v", v, r.bl)
	}

	// Loud sound wakes it too.
	r.stream(77, 200, &frames)
	r.clk.Set(201)
	frames += 15
	v = r.post("/api/stats", `{"frames_decoded":`+itoa(frames)+`,"audio_packets":`+itoa(frames*3)+`,"level_dbfs":-12}`)
	if !v.ScreenOn {
		t.Error("loud sound should wake the screen")
	}
}

func TestMonitorVolumeAndConfig(t *testing.T) {
	r := newRig(t)
	if v := r.post("/api/volume", `{"volume":45}`); v.Volume != 45 || r.vol.v != 45 {
		t.Errorf("volume: %+v", v)
	}
	resp, err := http.Post(r.srv.URL+"/api/volume", "application/json", strings.NewReader(`{}`))
	if err != nil || resp.StatusCode != 400 {
		t.Errorf("missing volume accepted: %v %v", resp.StatusCode, err)
	}

	resp, err = http.Get(r.srv.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	json.NewDecoder(resp.Body).Decode(&c)
	resp.Body.Close()
	if c["whep_url"] != "http://cam:8889/nursery/whep" {
		t.Errorf("config: %v", c)
	}

	resp, err = http.Get(r.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "hi") {
		t.Errorf("index: %s", b)
	}
}

func TestMonitorBadStats(t *testing.T) {
	r := newRig(t)
	resp, err := http.Post(r.srv.URL+"/api/stats", "application/json", strings.NewReader(`not json`))
	if err != nil || resp.StatusCode != 400 {
		t.Errorf("got %v %v", resp.StatusCode, err)
	}
}
