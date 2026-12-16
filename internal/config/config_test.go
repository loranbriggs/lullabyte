package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	in := `
# comment
; also a comment
LULLABYTE_VIDEO_DEVICE=/dev/v4l/by-id/usb-ELP-video-index0
  LULLABYTE_AUDIO_DEVICE = "C925e"
LULLABYTE_CAMERA_HOST='cam.local'
LULLABYTE_EMPTY=
`
	m, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"LULLABYTE_VIDEO_DEVICE": "/dev/v4l/by-id/usb-ELP-video-index0",
		"LULLABYTE_AUDIO_DEVICE": "C925e",
		"LULLABYTE_CAMERA_HOST":  "cam.local",
		"LULLABYTE_EMPTY":        "",
	}
	if len(m) != len(want) {
		t.Fatalf("got %v", m)
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %q, want %q", k, m[k], v)
		}
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, in := range []string{"NOEQUALS", "=value", "BAD KEY=x"} {
		if _, err := Parse(strings.NewReader(in)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", in)
		}
	}
}

func TestDefaults(t *testing.T) {
	c, err := FromMap(nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.VideoWidth != 640 || c.VideoHeight != 480 || c.VideoFPS != 15 {
		t.Errorf("video defaults: %dx%d@%d", c.VideoWidth, c.VideoHeight, c.VideoFPS)
	}
	if c.WHEPURL != "http://lullabyte-camera.local:8889/nursery/whep" {
		t.Errorf("WHEPURL = %q", c.WHEPURL)
	}
	if !c.ExpectAudio || !c.AudioEnabled() {
		t.Error("audio should be expected and enabled by default")
	}
	if c.MicVolume != -1 || c.MicControl != "Mic" {
		t.Errorf("mic defaults: %d %q", c.MicVolume, c.MicControl)
	}
}

func TestMicVolume(t *testing.T) {
	c, err := FromMap(map[string]string{"LULLABYTE_MIC_VOLUME": "75", "LULLABYTE_MIC_CONTROL": "Capture"})
	if err != nil || c.MicVolume != 75 || c.MicControl != "Capture" {
		t.Fatalf("got %d %q, err %v", c.MicVolume, c.MicControl, err)
	}
	if c, err = FromMap(map[string]string{"LULLABYTE_MIC_VOLUME": "0"}); err != nil || c.MicVolume != 0 {
		t.Errorf("0 should be a real setting: %d, err %v", c.MicVolume, err)
	}
	for _, bad := range []string{"101", "-1", "loud"} {
		if _, err := FromMap(map[string]string{"LULLABYTE_MIC_VOLUME": bad}); err == nil {
			t.Errorf("MIC_VOLUME=%q accepted", bad)
		}
	}
}

func TestFromMap(t *testing.T) {
	c, err := FromMap(map[string]string{
		"LULLABYTE_VIDEO_SIZE":          "1280x720",
		"LULLABYTE_VIDEO_FORMAT":        "yuyv",
		"LULLABYTE_AUDIO_DEVICE":        "none",
		"LULLABYTE_CAMERA_HOST":         "192.168.1.50",
		"LULLABYTE_ALARM_STALL_SECONDS": "2.5",
		"LULLABYTE_EXPECT_AUDIO":        "no",
		"LULLABYTE_WAKE_DBFS":           "-40",
		"LULLABYTE_VIDEO_FPS":           "", // empty means default
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.VideoWidth != 1280 || c.VideoHeight != 720 || c.VideoFormat != "yuyv" || c.VideoFPS != 15 {
		t.Errorf("video: %+v", c)
	}
	if c.AudioEnabled() || c.ExpectAudio {
		t.Error("audio should be off")
	}
	if c.AlarmStall != 2500*time.Millisecond {
		t.Errorf("AlarmStall = %v", c.AlarmStall)
	}
	if c.WHEPURL != "http://192.168.1.50:8889/nursery/whep" {
		t.Errorf("WHEPURL = %q", c.WHEPURL)
	}
	if c.WakeDBFS != -40 {
		t.Errorf("WakeDBFS = %v", c.WakeDBFS)
	}
}

func TestFromMapValidation(t *testing.T) {
	bad := map[string]string{
		"LULLABYTE_VIDEO_SIZE":          "640by480",
		"LULLABYTE_VIDEO_FORMAT":        "h264",
		"LULLABYTE_VIDEO_FPS":           "0",
		"LULLABYTE_BRIGHTNESS":          "150",
		"LULLABYTE_ALARM_STALL_SECONDS": "-1",
		"LULLABYTE_EXPECT_AUDIO":        "maybe",
		"LULLABYTE_WAKE_DBFS":           "10",
	}
	_, err := FromMap(bad)
	if err == nil {
		t.Fatal("want error")
	}
	for k := range bad {
		if !strings.Contains(err.Error(), k) {
			t.Errorf("error does not mention %s: %v", k, err)
		}
	}
}

func TestLoadMissingFileAndEnvOverride(t *testing.T) {
	t.Setenv("LULLABYTE_CAMERA_HOST", "envhost")
	c, err := Load(filepath.Join(t.TempDir(), "missing.env"))
	if err != nil {
		t.Fatal(err)
	}
	if c.CameraHost != "envhost" {
		t.Errorf("CameraHost = %q", c.CameraHost)
	}
}

func TestLoadFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l.env")
	if err := os.WriteFile(p, []byte("LULLABYTE_BRIGHTNESS=30\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Brightness != 30 {
		t.Errorf("Brightness = %d", c.Brightness)
	}
}

func TestScreenRotate(t *testing.T) {
	c, err := FromMap(map[string]string{"LULLABYTE_SCREEN_ROTATE": "180"})
	if err != nil || c.ScreenRotate != 180 {
		t.Errorf("ScreenRotate = %d, err = %v", c.ScreenRotate, err)
	}
	if _, err := FromMap(map[string]string{"LULLABYTE_SCREEN_ROTATE": "90"}); err == nil {
		t.Error("90 should be rejected")
	}
}
