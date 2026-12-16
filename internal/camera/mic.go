package camera

import (
	"fmt"
	"os/exec"
	"strings"
)

// SetMicVolume sets the capture volume (0 to 100) of an ALSA card's mic
// control and switches capture on. Some USB mics come up at 0%, and the Pi's
// read-only mode forgets any change made by hand on the next boot.
func SetMicVolume(run func(args ...string) ([]byte, error), card, control string, pct int) error {
	pct = max(0, min(100, pct))
	level := fmt.Sprintf("%d%%", pct)
	out, err := run("-q", "-c", card, "sset", control, level, "cap")
	if err != nil {
		// Some controls have no capture switch; retry without "cap".
		out, err = run("-q", "-c", card, "sset", control, level)
	}
	if err != nil {
		return fmt.Errorf("amixer: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func amixer(args ...string) ([]byte, error) {
	return exec.Command("amixer", args...).CombinedOutput()
}
