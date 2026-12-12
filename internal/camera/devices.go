package camera

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// VideoDevice is a V4L2 capture node with a stable by-id path.
type VideoDevice struct {
	Path    string   // /dev/v4l/by-id/...-video-index0
	Node    string   // /dev/videoN it points to
	Name    string   // from sysfs, e.g. "ELP USB Camera"
	Formats []string // e.g. MJPG, YUYV (empty if v4l2-ctl is unavailable)
}

// AudioDevice is an ALSA card with at least one capture PCM.
type AudioDevice struct {
	ID   string // card id, e.g. C925e; usable as plughw:CARD=<ID>
	Name string // long name from /proc/asound/cards
}

// Lister finds devices. The paths are fields so tests can point at fixtures.
type Lister struct {
	ByIDDir    string                     // /dev/v4l/by-id
	SysV4L     string                     // /sys/class/video4linux
	ProcAsound string                     // /proc/asound
	Formats    func(path string) []string // nil = don't query formats
}

// SystemLister returns a Lister for the real system.
func SystemLister() Lister {
	return Lister{
		ByIDDir:    "/dev/v4l/by-id",
		SysV4L:     "/sys/class/video4linux",
		ProcAsound: "/proc/asound",
		Formats:    v4l2Formats,
	}
}

// Video lists capture cameras. Only "-video-index0" links are considered:
// higher indexes are metadata nodes on UVC cameras.
func (l Lister) Video() ([]VideoDevice, error) {
	links, err := filepath.Glob(filepath.Join(l.ByIDDir, "*-video-index0"))
	if err != nil {
		return nil, err
	}
	sort.Strings(links)
	var out []VideoDevice
	for _, link := range links {
		target, err := os.Readlink(link)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(link), target)
		}
		node := filepath.Clean(target)
		d := VideoDevice{Path: link, Node: node}
		if b, err := os.ReadFile(filepath.Join(l.SysV4L, filepath.Base(node), "name")); err == nil {
			d.Name = strings.TrimSpace(string(b))
		}
		if l.Formats != nil {
			d.Formats = l.Formats(link)
		}
		out = append(out, d)
	}
	return out, nil
}

var cardLine = regexp.MustCompile(`^\s*(\d+)\s+\[(\S+)\s*\]:\s*(.*)$`)

// Audio lists ALSA cards that have a capture PCM.
func (l Lister) Audio() ([]AudioDevice, error) {
	b, err := os.ReadFile(filepath.Join(l.ProcAsound, "cards"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []AudioDevice
	for _, line := range strings.Split(string(b), "\n") {
		m := cardLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		caps, _ := filepath.Glob(filepath.Join(l.ProcAsound, "card"+m[1], "pcm*c"))
		if len(caps) == 0 {
			continue
		}
		name := m[3]
		if _, after, ok := strings.Cut(name, " - "); ok {
			name = after
		}
		out = append(out, AudioDevice{ID: m[2], Name: strings.TrimSpace(name)})
	}
	return out, nil
}

// VideoPresent reports whether a pinned video path exists.
func VideoPresent(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// AudioPresent reports whether a pinned ALSA card id exists.
func (l Lister) AudioPresent(id string) bool {
	_, err := os.Stat(filepath.Join(l.ProcAsound, id))
	return err == nil
}

// PickError is returned when there isn't exactly one candidate.
type PickError struct {
	Kind       string // "video" or "audio"
	Candidates []string
}

func (e *PickError) Error() string {
	var b strings.Builder
	switch {
	case len(e.Candidates) == 0 && e.Kind == "audio":
		b.WriteString("No microphones (ALSA capture devices) found. Plug one in, or rerun with AUDIO=none for video only.")
	case len(e.Candidates) == 0:
		b.WriteString("No cameras found under /dev/v4l/by-id. Plug one in and rerun.")
	default:
		key := strings.ToUpper(e.Kind)
		fmt.Fprintf(&b, "Several %s devices found. Rerun with %s=<one of these>:\n", e.Kind, key)
		for _, c := range e.Candidates {
			b.WriteString("  " + c + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// PickVideo returns the only camera's path, or a PickError.
func PickVideo(devs []VideoDevice) (string, error) {
	if len(devs) == 1 {
		return devs[0].Path, nil
	}
	var c []string
	for _, d := range devs {
		c = append(c, d.describe())
	}
	return "", &PickError{Kind: "video", Candidates: c}
}

// PickAudio returns the only capture card's id, or a PickError.
func PickAudio(devs []AudioDevice) (string, error) {
	if len(devs) == 1 {
		return devs[0].ID, nil
	}
	var c []string
	for _, d := range devs {
		c = append(c, d.describe())
	}
	return "", &PickError{Kind: "audio", Candidates: c}
}

func (d VideoDevice) describe() string {
	s := d.Path
	if d.Name != "" {
		s += "   " + d.Name
	}
	if len(d.Formats) > 0 {
		s += "   " + strings.Join(d.Formats, ",")
	}
	return s
}

func (d AudioDevice) describe() string {
	return fmt.Sprintf("%-16s %s", d.ID, d.Name)
}

// FormatList renders a human-readable list for `lullabyte devices`.
func FormatList(v []VideoDevice, a []AudioDevice) string {
	var b strings.Builder
	b.WriteString("Cameras (LULLABYTE_VIDEO_DEVICE / VIDEO=):\n")
	if len(v) == 0 {
		b.WriteString("  none found\n")
	}
	for _, d := range v {
		b.WriteString("  " + d.describe() + "\n")
	}
	b.WriteString("\nMicrophones (LULLABYTE_AUDIO_DEVICE / AUDIO=, or none):\n")
	if len(a) == 0 {
		b.WriteString("  none found\n")
	}
	for _, d := range a {
		b.WriteString("  " + d.describe() + "\n")
	}
	return b.String()
}

var fourcc = regexp.MustCompile(`\[\d+\]:\s*'(\w+)'`)

// v4l2Formats asks v4l2-ctl for the pixel formats a device supports.
func v4l2Formats(path string) []string {
	out, err := exec.Command("v4l2-ctl", "-d", path, "--list-formats").Output()
	if err != nil {
		return nil
	}
	return parseFormats(string(out))
}

func parseFormats(out string) []string {
	var f []string
	for _, m := range fourcc.FindAllStringSubmatch(out, -1) {
		f = append(f, m[1])
	}
	return f
}
