package camera

import (
	"fmt"
	"strconv"

	"lullabyte/internal/config"
)

// Special device values for testing without hardware.
const (
	TestVideoSource = "testsrc" // ffmpeg lavfi test pattern
	TestAudioSource = "sine"    // ffmpeg lavfi sine tone
)

// BuildArgs returns the ffmpeg arguments that capture, encode and publish the
// stream. withAudio is false when audio is disabled or the mic is missing.
func BuildArgs(c config.Config, withAudio bool) []string {
	size := fmt.Sprintf("%dx%d", c.VideoWidth, c.VideoHeight)
	fps := strconv.Itoa(c.VideoFPS)

	args := []string{
		"-hide_banner", "-nostdin", "-loglevel", "warning", "-nostats",
		"-progress", "pipe:1",
	}

	if c.VideoDevice == TestVideoSource {
		args = append(args, "-re", "-f", "lavfi",
			"-i", fmt.Sprintf("testsrc2=size=%s:rate=%s", size, fps))
	} else {
		args = append(args,
			"-f", "v4l2",
			"-input_format", map[string]string{"mjpeg": "mjpeg", "yuyv": "yuyv422"}[c.VideoFormat],
			"-video_size", size,
			"-framerate", fps,
			// V4L2 stamps frames with the monotonic clock and ALSA with the
			// wall clock; convert so audio and video line up.
			"-ts", "mono2abs",
			"-thread_queue_size", "64",
			"-i", c.VideoDevice)
	}

	if withAudio {
		if c.AudioDevice == TestAudioSource {
			args = append(args, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000")
		} else {
			args = append(args,
				"-f", "alsa", "-channels", "1", "-sample_rate", "48000",
				"-thread_queue_size", "1024",
				"-i", "plughw:CARD="+c.AudioDevice)
		}
	}

	args = append(args, "-map", "0:v:0")
	if withAudio {
		args = append(args, "-map", "1:a:0")
	}

	args = append(args,
		"-c:v", c.VideoEncoder,
		"-pix_fmt", "yuv420p",
		"-b:v", fmt.Sprintf("%dk", c.VideoBitrate),
		"-g", fps, // keyframe every second: fast start after a reconnect
		"-bf", "0",
	)
	if c.VideoEncoder == "libx264" { // laptop testing
		args = append(args, "-preset", "veryfast", "-tune", "zerolatency", "-profile:v", "baseline")
	}
	if withAudio {
		args = append(args, "-c:a", "libopus", "-b:a", fmt.Sprintf("%dk", c.AudioBitrate),
			"-ac", "1", "-ar", "48000", "-application", "lowdelay")
	}
	// 1200-byte RTP packets fit WebRTC's MTU budget, so MediaMTX doesn't
	// have to re-packetise every frame.
	args = append(args, "-f", "rtsp", "-rtsp_transport", "tcp", "-pkt_size", "1200", c.RTSPURL)
	return args
}
