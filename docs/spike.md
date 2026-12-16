# M0 spike: runbook and results

Runbook for the hardware checks in `tasks.md` M0. Fill in the **Result** lines as you go; anything that misses a target goes back into `plan.md`.

Targets: CPU average under 70%, no thermal throttling over 30 min, at least 200 MB RAM free, latency under 1 s.

The software is already written, so most of the spike can run through the real deploy instead of hand-built commands. Prerequisite: both Pis flashed per `README.md`.

## Camera Pi

### 1. Devices

```
ssh lullabyte-camera.local
sudo apt-get install -y v4l-utils alsa-utils
v4l2-ctl --list-devices
for d in /dev/v4l/by-id/*-video-index0; do echo "== $d"; v4l2-ctl -d "$d" --list-formats-ext; done
arecord -l
ls /proc/asound
```

**Result:** (paste the ELP and C925e formats and sizes; note which sizes come at 15 fps in MJPG and YUYV)

### 2. Mic records while the ELP streams

Deploy (step 3 below), then on the Pi:

```
sudo systemctl stop lullabyte-camera
arecord -D plughw:CARD=C925e -f S16_LE -r 48000 -c 1 -d 10 /tmp/mic.wav &
ffmpeg -f v4l2 -input_format mjpeg -video_size 640x480 -framerate 15 -i /dev/v4l/by-id/<ELP>-video-index0 -t 10 -f null -
```

Copy `/tmp/mic.wav` back (`scp`) and listen.

**Result:**

### 3. Deploy and pick the capture format

```
make deploy ROLE=camera HOST=lullabyte-camera.local VIDEO=/dev/v4l/by-id/<ELP>-video-index0 AUDIO=C925e
```

Watch for 2 minutes with `top` (ffmpeg and mediamtx CPU) and `vcgencmd measure_temp`. Then switch to YUYV and compare:

```
sudo sed -i 's/^#\?LULLABYTE_VIDEO_FORMAT=.*/LULLABYTE_VIDEO_FORMAT=yuyv/' /etc/lullabyte/lullabyte.env
sudo systemctl restart lullabyte-camera
```

| Format | ffmpeg CPU % | mediamtx CPU % | Temp | Notes |
|---|---|---|---|---|
| mjpeg 640x480@15 | | | | |
| yuyv 640x480@15 | | | | |

**Result (2026-12-12):** `yuyv` is the default. With the ELP (USB id 05a3:9310), MJPEG logged 267 truncated-frame warnings in about 8 minutes, with ffmpeg at about 62-70% of one core. YUYV logged 2 corrupted buffers in about 90 s, with ffmpeg at about 34%. The camera delivered 30 fps (15 requested). The C925e wasn't connected.

### 4. View on a laptop; reload test; A/V sync

Open `http://lullabyte-camera.local:8889/nursery`. Reload the page several times: video should appear within about 2 s each time. If it takes until the next keyframe or never shows, add `-bsf:v dump_extra` to the encoder args in `internal/camera/ffmpeg.go`.

Clap in front of the camera and check that sound and picture line up. (`-ts mono2abs` is there for this; if sync is off, try removing it.)

**Result:**

### 5. Low light

Turn the lights off (IR LEDs come on), and check the camera log and fps:

```
journalctl -u lullabyte-camera -f      # should not show "no new frames" restarts
v4l2-ctl -d /dev/v4l/by-id/<ELP>-video-index0 --list-ctrls | grep -i exposure
```

**Result:** (which exposure control exists: `exposure_dynamic_framerate` or `exposure_auto_priority`?)

### 6. Unplug and replug

Unplug the ELP for 10 s, plug it back. Then the C925e. The log should show restarts, video-only mode while the mic is missing, and recovery.

**Result:**

## Monitor Pi

### 7. Display under KMS

```
ssh lullabyte-monitor.local
ls /sys/class/backlight/ && cat /sys/class/backlight/*/max_brightness
ls /sys/class/backlight/*/          # is there bl_power?
cat /proc/asound/cards               # name of the headphone card
amixer -c Headphones scontrols       # name of its volume control
```

**Result:** (backlight dir, max_brightness, card name, control name; if they differ from `Headphones`/`PCM`, change the defaults in `internal/config`)

### 8. Kiosk and playback for 30 minutes

```
make deploy ROLE=monitor HOST=lullabyte-monitor.local
```

Expect video and sound with no interaction after a reboot. Then for 30 min record:

```
top -b -d 60 -n 30 | grep -E 'chromium|cage|lullabyte|^%Cpu|MiB Mem' > /tmp/top.log &
for i in $(seq 30); do vcgencmd measure_temp; vcgencmd get_throttled; free -m | sed -n 2p; sleep 60; done
```

Latency: point the camera at a phone showing a stopwatch, photograph both screens together.

| Metric | Value |
|---|---|
| CPU average | |
| Max temp / throttled | |
| RAM free (min) | |
| Latency | |
| Dropped frames (chrome://webrtc-internals if needed) | |

**Result:** (if over target: try `LULLABYTE_VIDEO_FPS=10`, then lower resolution; last resort is the mpv fallback in `plan.md`)

### 9. Kiosk details

- `sudo systemctl restart lullabyte-kiosk` and `pkill chromium`: does it come back by itself?
- Reboot: does it start with no login? Does a getty or login prompt fight for tty1?
- Any Chromium prompts or permission bars (for example about local network access)?
- Is the mouse cursor hidden?

**Result:**

### 10. Shared audio output

With the stream playing, trigger the tone directly:

```
sudo -u <user> aplay -D default /usr/share/sounds/alsa/Front_Center.wav
```

Both should be audible at once (hardware mixing). Then test the real alarm by unplugging the camera USB.

**Result:**
