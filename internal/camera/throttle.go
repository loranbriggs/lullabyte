package camera

import (
	"context"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var throttleBits = []struct {
	bit  uint
	text string
}{
	{0, "under-voltage now"},
	{1, "arm frequency capped now"},
	{2, "throttled now"},
	{3, "soft temperature limit now"},
	{16, "under-voltage has occurred"},
	{17, "arm frequency capping has occurred"},
	{18, "throttling has occurred"},
	{19, "soft temperature limit has occurred"},
}

// parseThrottled reads the output of `vcgencmd get_throttled`
// ("throttled=0x50005").
func parseThrottled(out string) (uint64, bool) {
	_, v, ok := strings.Cut(strings.TrimSpace(out), "=")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(v, "0x"), 16, 32)
	return n, err == nil
}

// DescribeThrottled turns the bit field into readable flags.
func DescribeThrottled(v uint64) string {
	if v == 0 {
		return "ok"
	}
	var parts []string
	for _, b := range throttleBits {
		if v&(1<<b.bit) != 0 {
			parts = append(parts, b.text)
		}
	}
	return strings.Join(parts, ", ")
}

// WatchThrottled logs whenever the Pi's throttling flags change. Undervoltage
// is the usual cause of USB cameras dropping out.
func WatchThrottled(ctx context.Context, log *slog.Logger, every time.Duration) {
	var last uint64
	first := true
	for {
		out, err := exec.CommandContext(ctx, "vcgencmd", "get_throttled").Output()
		if err != nil {
			if first {
				log.Info("vcgencmd unavailable; not watching for undervoltage", "err", err)
			}
			return
		}
		if v, ok := parseThrottled(string(out)); ok && (first || v != last) {
			level := slog.LevelInfo
			if v&0xF != 0 {
				level = slog.LevelWarn
			}
			log.Log(ctx, level, "power/thermal status", "throttled", "0x"+strconv.FormatUint(v, 16), "flags", DescribeThrottled(v))
			last, first = v, false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
