package monitor

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Mixer reads and sets the output volume with amixer. -M uses the mapped
// (perceptual) scale, so 50% sounds like half volume.
type Mixer struct {
	Card    string
	Control string
	Run     func(args ...string) ([]byte, error)
}

// NewMixer returns a Mixer that runs the real amixer.
func NewMixer(card, control string) *Mixer {
	return &Mixer{Card: card, Control: control, Run: func(args ...string) ([]byte, error) {
		return exec.Command("amixer", args...).CombinedOutput()
	}}
}

var percent = regexp.MustCompile(`\[(\d+)%\]`)

// Get returns the volume in percent.
func (m *Mixer) Get() (int, error) {
	out, err := m.Run("-M", "-c", m.Card, "sget", m.Control)
	if err != nil {
		return 0, fmt.Errorf("amixer: %v: %s", err, strings.TrimSpace(string(out)))
	}
	match := percent.FindSubmatch(out)
	if match == nil {
		return 0, fmt.Errorf("amixer: no volume in output: %s", strings.TrimSpace(string(out)))
	}
	return strconv.Atoi(string(match[1]))
}

// Set changes the volume (0 to 100) and unmutes.
func (m *Mixer) Set(pct int) error {
	pct = max(0, min(100, pct))
	out, err := m.Run("-q", "-M", "-c", m.Card, "sset", m.Control, fmt.Sprintf("%d%%", pct), "unmute")
	if err != nil {
		// Some controls have no mute switch; retry without "unmute".
		out, err = m.Run("-q", "-M", "-c", m.Card, "sset", m.Control, fmt.Sprintf("%d%%", pct))
	}
	if err != nil {
		return fmt.Errorf("amixer: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Backlight controls a /sys/class/backlight device.
type Backlight struct {
	Dir string
	max int
}

// FindBacklight opens dir, or the first device under /sys/class/backlight if
// dir is empty.
func FindBacklight(dir string) (*Backlight, error) {
	return findBacklight(dir, "/sys/class/backlight")
}

func findBacklight(dir, class string) (*Backlight, error) {
	if dir == "" {
		matches, _ := filepath.Glob(filepath.Join(class, "*"))
		if len(matches) == 0 {
			return nil, errors.New("no backlight found under " + class)
		}
		dir = matches[0]
	}
	b, err := os.ReadFile(filepath.Join(dir, "max_brightness"))
	if err != nil {
		return nil, err
	}
	mx, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || mx <= 0 {
		return nil, fmt.Errorf("%s: bad max_brightness %q", dir, b)
	}
	return &Backlight{Dir: dir, max: mx}, nil
}

// Set turns the backlight on at pct percent, or off.
func (b *Backlight) Set(on bool, pct int) error {
	power := filepath.Join(b.Dir, "bl_power")
	_, statErr := os.Stat(power)
	hasPower := statErr == nil
	if !on {
		if hasPower {
			return b.write("bl_power", 4) // FB_BLANK_POWERDOWN
		}
		return b.write("brightness", 0)
	}
	level := max(1, b.max*max(0, min(100, pct))/100)
	if err := b.write("brightness", level); err != nil {
		return err
	}
	if hasPower {
		return b.write("bl_power", 0)
	}
	return nil
}

func (b *Backlight) write(name string, v int) error {
	return os.WriteFile(filepath.Join(b.Dir, name), []byte(strconv.Itoa(v)+"\n"), 0)
}
