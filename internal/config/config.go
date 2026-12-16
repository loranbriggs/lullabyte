// Package config loads Lullabyte settings from a KEY=value env file.
//
// The same file is used by systemd's EnvironmentFile, so the syntax follows
// systemd rules: one KEY=value per line, '#' comments only at line start,
// optional surrounding single or double quotes. Environment variables with the
// same names override the file, which is handy for development.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultPath is where install.sh writes the config on the Pis.
const DefaultPath = "/etc/lullabyte/lullabyte.env"

// StreamPath is the MediaMTX path the camera publishes to.
const StreamPath = "nursery"

// Config holds every setting for both roles. Each role ignores the rest.
type Config struct {
	// Camera role.
	VideoDevice  string // /dev/v4l/by-id/... path
	AudioDevice  string // ALSA card id, or "none"
	VideoFormat  string // mjpeg | yuyv
	VideoWidth   int
	VideoHeight  int
	VideoFPS     int
	VideoBitrate int    // kbit/s
	VideoEncoder string // ffmpeg encoder; h264_v4l2m2m on the Pi, libx264 for laptop testing
	AudioBitrate int    // kbit/s
	MicVolume    int    // capture volume in percent, -1 = leave the mic as it is
	MicControl   string // ALSA capture control of the mic card
	RTSPURL      string
	StallTimeout time.Duration // restart ffmpeg after this long without a new frame

	// Monitor role.
	CameraHost     string
	WHEPURL        string
	ListenAddr     string
	ExpectAudio    bool
	AlarmStall     time.Duration
	AlarmGrace     time.Duration
	AlarmMinVolume int // percent
	AlarmDevice    string
	MixerCard      string
	MixerControl   string
	Backlight      string // sysfs dir, empty = auto
	Brightness     int    // percent
	ScreenRotate   int    // degrees, 0 or 180
	ScreenSleep    time.Duration
	WakeDBFS       float64
	WakeHold       time.Duration
}

// Defaults returns the configuration used when a key is absent.
func Defaults() Config {
	return Config{
		AudioDevice:    "",
		VideoFormat:    "yuyv",
		VideoWidth:     640,
		VideoHeight:    480,
		VideoFPS:       15,
		VideoBitrate:   1000,
		VideoEncoder:   "h264_v4l2m2m",
		AudioBitrate:   32,
		MicVolume:      -1,
		MicControl:     "Mic",
		RTSPURL:        "rtsp://127.0.0.1:8554/" + StreamPath,
		StallTimeout:   5 * time.Second,
		CameraHost:     "lullabyte-camera.local",
		ListenAddr:     "127.0.0.1:8080",
		ExpectAudio:    true,
		AlarmStall:     30 * time.Second,
		AlarmGrace:     90 * time.Second,
		AlarmMinVolume: 70,
		AlarmDevice:    "default",
		MixerCard:      "Headphones",
		MixerControl:   "PCM",
		Brightness:     60,
		ScreenSleep:    60 * time.Second,
		WakeDBFS:       -35,
		WakeHold:       30 * time.Second,
	}
}

// Load reads the env file at path (a missing file is fine) and applies
// LULLABYTE_* environment variables on top.
func Load(path string) (Config, error) {
	values := map[string]string{}
	f, err := os.Open(path)
	switch {
	case err == nil:
		values, err = Parse(f)
		f.Close()
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return Config{}, err
	}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "LULLABYTE_") {
			values[k] = v
		}
	}
	return FromMap(values)
}

// Parse reads KEY=value lines.
func Parse(r io.Reader) (map[string]string, error) {
	values := map[string]string{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return nil, fmt.Errorf("line %d: expected KEY=value", n)
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		values[k] = v
	}
	return values, sc.Err()
}

// FromMap builds a validated Config from parsed values over the defaults.
func FromMap(m map[string]string) (Config, error) {
	c := Defaults()
	p := parser{m: m}

	p.str("LULLABYTE_VIDEO_DEVICE", &c.VideoDevice)
	p.str("LULLABYTE_AUDIO_DEVICE", &c.AudioDevice)
	p.str("LULLABYTE_VIDEO_FORMAT", &c.VideoFormat)
	if v, ok := m["LULLABYTE_VIDEO_SIZE"]; ok && v != "" {
		w, h, ok := strings.Cut(strings.ToLower(v), "x")
		wi, err1 := strconv.Atoi(w)
		hi, err2 := strconv.Atoi(h)
		if !ok || err1 != nil || err2 != nil || wi <= 0 || hi <= 0 {
			p.fail("LULLABYTE_VIDEO_SIZE", v, "want WIDTHxHEIGHT")
		} else {
			c.VideoWidth, c.VideoHeight = wi, hi
		}
	}
	p.intRange("LULLABYTE_VIDEO_FPS", &c.VideoFPS, 1, 60)
	p.intRange("LULLABYTE_VIDEO_BITRATE_KBPS", &c.VideoBitrate, 100, 10000)
	p.str("LULLABYTE_VIDEO_ENCODER", &c.VideoEncoder)
	p.intRange("LULLABYTE_AUDIO_BITRATE_KBPS", &c.AudioBitrate, 8, 256)
	p.intRange("LULLABYTE_MIC_VOLUME", &c.MicVolume, 0, 100)
	p.str("LULLABYTE_MIC_CONTROL", &c.MicControl)
	p.str("LULLABYTE_RTSP_URL", &c.RTSPURL)
	p.seconds("LULLABYTE_FFMPEG_STALL_SECONDS", &c.StallTimeout)

	p.str("LULLABYTE_CAMERA_HOST", &c.CameraHost)
	p.str("LULLABYTE_WHEP_URL", &c.WHEPURL)
	p.str("LULLABYTE_LISTEN", &c.ListenAddr)
	p.boolean("LULLABYTE_EXPECT_AUDIO", &c.ExpectAudio)
	p.seconds("LULLABYTE_ALARM_STALL_SECONDS", &c.AlarmStall)
	p.seconds("LULLABYTE_ALARM_GRACE_SECONDS", &c.AlarmGrace)
	p.intRange("LULLABYTE_ALARM_MIN_VOLUME", &c.AlarmMinVolume, 0, 100)
	p.str("LULLABYTE_ALARM_DEVICE", &c.AlarmDevice)
	p.str("LULLABYTE_MIXER_CARD", &c.MixerCard)
	p.str("LULLABYTE_MIXER_CONTROL", &c.MixerControl)
	p.str("LULLABYTE_BACKLIGHT", &c.Backlight)
	p.intRange("LULLABYTE_BRIGHTNESS", &c.Brightness, 1, 100)
	p.seconds("LULLABYTE_SCREEN_SLEEP_SECONDS", &c.ScreenSleep)
	p.float("LULLABYTE_WAKE_DBFS", &c.WakeDBFS, -100, 0)
	p.seconds("LULLABYTE_WAKE_HOLD_SECONDS", &c.WakeHold)

	switch v, _ := p.get("LULLABYTE_SCREEN_ROTATE"); v {
	case "", "0":
	case "180":
		c.ScreenRotate = 180
	default:
		p.fail("LULLABYTE_SCREEN_ROTATE", v, "want 0 or 180")
	}

	switch c.VideoFormat {
	case "mjpeg", "yuyv":
	default:
		p.fail("LULLABYTE_VIDEO_FORMAT", c.VideoFormat, "want mjpeg or yuyv")
	}
	if c.WHEPURL == "" {
		c.WHEPURL = fmt.Sprintf("http://%s:8889/%s/whep", c.CameraHost, StreamPath)
	}
	return c, errors.Join(p.errs...)
}

// AudioEnabled reports whether the camera should capture audio.
func (c Config) AudioEnabled() bool { return c.AudioDevice != "none" }

type parser struct {
	m    map[string]string
	errs []error
}

func (p *parser) fail(key, val, why string) {
	p.errs = append(p.errs, fmt.Errorf("%s=%q: %s", key, val, why))
}

func (p *parser) get(key string) (string, bool) {
	v, ok := p.m[key]
	return v, ok && v != ""
}

func (p *parser) str(key string, dst *string) {
	if v, ok := p.get(key); ok {
		*dst = v
	}
}

func (p *parser) intRange(key string, dst *int, lo, hi int) {
	v, ok := p.get(key)
	if !ok {
		return
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		p.fail(key, v, fmt.Sprintf("want an integer from %d to %d", lo, hi))
		return
	}
	*dst = n
}

func (p *parser) float(key string, dst *float64, lo, hi float64) {
	v, ok := p.get(key)
	if !ok {
		return
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < lo || f > hi {
		p.fail(key, v, fmt.Sprintf("want a number from %g to %g", lo, hi))
		return
	}
	*dst = f
}

func (p *parser) seconds(key string, dst *time.Duration) {
	v, ok := p.get(key)
	if !ok {
		return
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 || f > 86400 {
		p.fail(key, v, "want a positive number of seconds")
		return
	}
	*dst = time.Duration(f * float64(time.Second))
}

func (p *parser) boolean(key string, dst *bool) {
	v, ok := p.get(key)
	if !ok {
		return
	}
	switch strings.ToLower(v) {
	case "1", "yes", "true", "on":
		*dst = true
	case "0", "no", "false", "off":
		*dst = false
	default:
		p.fail(key, v, "want yes or no")
	}
}
