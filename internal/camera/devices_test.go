package camera

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fixture builds a fake /dev/v4l/by-id, /sys/class/video4linux and
// /proc/asound matching the ELP + C925e setup.
func fixture(t *testing.T) Lister {
	t.Helper()
	root := t.TempDir()
	byID := filepath.Join(root, "dev/v4l/by-id")
	sys := filepath.Join(root, "sys/class/video4linux")
	asound := filepath.Join(root, "proc/asound")
	mk := func(p, content string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, name string) {
		if err := os.MkdirAll(byID, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(byID, name)); err != nil {
			t.Fatal(err)
		}
	}
	link("../../video0", "usb-ELP_USB_Camera_2020-video-index0")
	link("../../video1", "usb-ELP_USB_Camera_2020-video-index1") // metadata node
	link("../../video2", "usb-046d_Logitech_Webcam_C925e_AB12-video-index0")
	link("../../video3", "usb-046d_Logitech_Webcam_C925e_AB12-video-index1")
	mk(filepath.Join(sys, "video0/name"), "ELP USB Camera\n")
	mk(filepath.Join(sys, "video2/name"), "Logitech Webcam C925e\n")

	mk(filepath.Join(asound, "cards"), ` 0 [Headphones     ]: bcm2835_headpho - bcm2835 Headphones
                      bcm2835 Headphones
 1 [C925e          ]: USB-Audio - Logitech Webcam C925e
                      Logitech Webcam C925e at usb-3f980000.usb-1.3, high speed
`)
	mk(filepath.Join(asound, "card0/pcm0p/info"), "")
	mk(filepath.Join(asound, "card1/pcm0c/info"), "")
	if err := os.Symlink("card1", filepath.Join(asound, "C925e")); err != nil {
		t.Fatal(err)
	}
	return Lister{ByIDDir: byID, SysV4L: sys, ProcAsound: asound,
		Formats: func(string) []string { return []string{"MJPG", "YUYV"} }}
}

func TestVideo(t *testing.T) {
	l := fixture(t)
	v, err := l.Video()
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 {
		t.Fatalf("got %d cameras: %+v", len(v), v)
	}
	if v[0].Name != "Logitech Webcam C925e" || v[1].Name != "ELP USB Camera" {
		t.Errorf("names: %q, %q", v[0].Name, v[1].Name)
	}
	if !strings.HasSuffix(v[1].Node, "/dev/video0") {
		t.Errorf("node = %q", v[1].Node)
	}
	if _, err := PickVideo(v); err == nil {
		t.Error("PickVideo with two cameras should fail")
	} else {
		var pe *PickError
		if !errors.As(err, &pe) || len(pe.Candidates) != 2 || !strings.Contains(err.Error(), "VIDEO=") {
			t.Errorf("unexpected error: %v", err)
		}
	}
	p, err := PickVideo(v[1:])
	if err != nil || !strings.HasSuffix(p, "usb-ELP_USB_Camera_2020-video-index0") {
		t.Errorf("PickVideo single = %q, %v", p, err)
	}
}

func TestAudio(t *testing.T) {
	l := fixture(t)
	a, err := l.Audio()
	if err != nil {
		t.Fatal(err)
	}
	want := []AudioDevice{{ID: "C925e", Name: "Logitech Webcam C925e"}}
	if !reflect.DeepEqual(a, want) {
		t.Fatalf("got %+v", a)
	}
	id, err := PickAudio(a)
	if err != nil || id != "C925e" {
		t.Errorf("PickAudio = %q, %v", id, err)
	}
	if !l.AudioPresent("C925e") || l.AudioPresent("Nope") {
		t.Error("AudioPresent wrong")
	}
}

func TestPickNone(t *testing.T) {
	_, err := PickAudio(nil)
	if err == nil || !strings.Contains(err.Error(), "AUDIO=none") {
		t.Errorf("err = %v", err)
	}
	_, err = PickVideo(nil)
	if err == nil || !strings.Contains(err.Error(), "No cameras") {
		t.Errorf("err = %v", err)
	}
}

func TestMissingDirs(t *testing.T) {
	l := Lister{ByIDDir: "/nonexistent", SysV4L: "/nonexistent", ProcAsound: "/nonexistent"}
	v, err := l.Video()
	if err != nil || len(v) != 0 {
		t.Errorf("Video: %v %v", v, err)
	}
	a, err := l.Audio()
	if err != nil || len(a) != 0 {
		t.Errorf("Audio: %v %v", a, err)
	}
}

func TestParseFormats(t *testing.T) {
	out := `ioctl: VIDIOC_ENUM_FMT
	Type: Video Capture

	[0]: 'MJPG' (Motion-JPEG, compressed)
	[1]: 'YUYV' (YUYV 4:2:2)
`
	if got := parseFormats(out); !reflect.DeepEqual(got, []string{"MJPG", "YUYV"}) {
		t.Errorf("got %v", got)
	}
}

func TestFormatList(t *testing.T) {
	l := fixture(t)
	v, _ := l.Video()
	a, _ := l.Audio()
	s := FormatList(v, a)
	for _, want := range []string{"ELP USB Camera", "MJPG,YUYV", "C925e"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
}
