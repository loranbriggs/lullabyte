# Lullabyte: Plan

A self-hosted baby monitor built from two Raspberry Pi 3 Model B boards. One Pi is the camera unit in the nursery. The other is a bedside monitor with the original 7" touch display. No cloud, no accounts, LAN only.

## Goals

1. **Never fail silently.** If video, audio or the connection stops, the monitor makes it obvious (red screen, alarm tone). A frozen last frame with no warning is the worst possible failure.
2. **Plug and play.** Flash stock Raspberry Pi OS Lite (64-bit) with Raspberry Pi Imager, run one deploy command from the dev machine, done.
3. **Survive power pulls.** After setup, both Pis run with a read-only root filesystem so SD cards don't get corrupted.
4. **Minimal stack to maintain.** Go for our code (standard library only), a small amount of vanilla JS/HTML/CSS for the UI, one bash install script. OS packages come from apt.

## Non-goals (v1)

- Recording, playback, remote access, two-way talk, sensors, multiple cameras, authentication
- Alarms on phones (the Android app in `android/` only plays the stream; without it, MediaMTX's built-in WebRTC page at `http://<camera>:8889/nursery` works for a quick look from a laptop or phone)
- Public repo / curl install
- Runtime settings UI beyond volume (everything else is config set at install time)

## Hardware

| Unit | Board | Peripherals |
|---|---|---|
| Camera | Raspberry Pi 3 Model B | Any UVC USB camera, plus any ALSA capture device (USB mic or a webcam's mic). Current build: ELP 1MP day/night IR camera for video, Logitech C925e used only as the mic. |
| Monitor | Raspberry Pi 3 Model B | Original Raspberry Pi 7" Touch Display (800x480, DSI). Powered speaker on the 3.5 mm jack (verify with wired headphones until it's bought). |

Notes:
- Pi 3B: 1 GB RAM, 2.4 GHz 802.11n Wi-Fi only, USB 2.0, hardware H.264 encode (bcm2835-codec via V4L2 M2M).
- Use the official 2.5 A supply on both. The camera Pi powers IR LEDs plus USB devices. Undervoltage is a common cause of flaky USB cameras, so the camera logs `vcgencmd get_throttled` changes.
- Mount the mic within about 1 m of the crib.

## Architecture

```
 Nursery                                        Bedroom
┌─────────────────────────────┐   Wi-Fi LAN   ┌────────────────────────────────┐
│ Camera Pi                   │               │ Monitor Pi                     │
│                             │               │                                │
│ camera ─V4L2─┐              │               │  cage + Chromium (kiosk)       │
│              ├─ ffmpeg ─RTSP─► MediaMTX ─WebRTC (WHEP)──► web UI            │
│ mic ───ALSA──┘ (h264 hw     │   (local)     │        │ POST stats 1 Hz       │
│                 + opus)     │               │        ▼                       │
│ lullabyte camera (Go)       │               │  lullabyte monitor (Go)        │
│   supervises ffmpeg         │               │   watchdog, alarm tone (ALSA), │
│                             │               │   backlight, volume, UI server │
└─────────────────────────────┘               └────────────────────────────────┘
```

One Go binary, two roles: `lullabyte camera` and `lullabyte monitor`. MediaMTX runs as its own systemd service with a static config. All services use `Restart=always`.

### Detection is end to end

The monitor decides whether things are working **only from what the browser actually plays**. The browser POSTs WebRTC stats every second, and Go alarms if they stop advancing. This one check covers every upstream failure: camera unplugged, mic unplugged, ffmpeg or MediaMTX dead, camera Pi off, Wi-Fi down, and Chromium hung. So the monitor never talks to the camera's Go process, and the camera has no health API or SSE in v1.

### Camera role (`lullabyte camera`)

- **Devices are generic, not tied to specific models, and are pinned at deploy time** (see Deploy).
  - Video: `LULLABYTE_VIDEO_DEVICE`, a `/dev/v4l/by-id/...` path, which stays stable across reboots and re-plugs.
  - Audio: `LULLABYTE_AUDIO_DEVICE`, an ALSA card name (used as `plughw:CARD=<name>`), or `none` for video only. The mic can be the same webcam that provides video.
  - At runtime the camera role only uses the pinned values. It never auto-detects. A missing pinned device is an error: ffmpeg keeps retrying, and the monitor alarms. Re-detecting could otherwise silently switch to the wrong camera.
  - `lullabyte devices` lists cameras (by-id path, name, formats) and ALSA capture cards. `lullabyte devices --pick video|audio` prints the single candidate, or exits 2 with the list if there are none or several. `install.sh` uses it.
  - For laptop testing, `LULLABYTE_VIDEO_DEVICE=testsrc` and `LULLABYTE_AUDIO_DEVICE=sine` use ffmpeg test sources, and `LULLABYTE_VIDEO_ENCODER=libx264` replaces the Pi's hardware encoder (`make dev-camera`).
- **Supervise ffmpeg** to capture, encode and publish to `rtsp://127.0.0.1:8554/nursery`:
  - Video: capture at a mode the camera supports natively (default 640x480, 15 fps, format `yuyv` by default, or `mjpeg`; the ELP's MJPEG frames arrived damaged on the Pi). Don't scale in software, because the browser letterboxes. Encode H.264 with `h264_v4l2m2m` at about 1 Mbps, a keyframe every second, and no B-frames. Use `-ts mono2abs` on the V4L2 input so its timestamps match ALSA's wall clock, and 1200-byte RTP packets so MediaMTX doesn't re-packetise.
  - Before starting ffmpeg, disable low-light frame-rate drops (`v4l2-ctl -c exposure_auto_priority=0` or the camera's equivalent). Otherwise UVC cameras slow to a few fps in the dark, which looks like a stall.
  - Audio: mono, 48 kHz, Opus at about 32 kbps.
  - Parse `-progress` and restart ffmpeg if the frame counter stalls for 5 s (10 s for the first frame) or the process exits. Backoff runs from 1 s to 10 s and resets after 10 s of streaming. Check the pinned devices before each start. If the mic is missing, run video-only (so the picture stays up while the monitor alarms on audio), and restart with audio as soon as the mic is back.
- Log throttling/undervoltage changes to the journal.

### Monitor role (`lullabyte monitor`)

- **UI server** on `127.0.0.1:8080`: the embedded web UI plus a small JSON API:
  - `POST /api/stats` from the browser every second: video `framesDecoded` and `packetsReceived`, audio `packetsReceived`, ICE state, and the peak audio level. Every response carries the state the UI renders (alarm state and reasons, starting, screen on, volume).
  - `POST /api/wake` (any touch), `POST /api/silence`, `POST /api/volume`, `GET /api/config`, `GET /api/state`.
- **Watchdog and alarm (owned by Go):**
  - Alarm if, for 30 s (configurable): no stats POST arrives, `framesDecoded` doesn't advance, or audio `packetsReceived` doesn't advance (when audio is enabled). Use packet counts for audio, not `totalSamplesReceived`, because Chrome keeps counting concealment samples after packets stop.
  - The alarm doesn't fire during a startup grace period (default 90 s), so boots don't alarm. The grace period ends early once the first frames arrive, so a failure soon after boot still alarms after 30 s.
  - Audio checks only apply when `LULLABYTE_EXPECT_AUDIO=yes` (the default). Set it to `no` on the monitor if the camera runs `AUDIO=none`.
  - Alarm output: a full-screen red "NO SIGNAL" in the UI, plus a looping tone played by Go **directly through ALSA** (`aplay` fed a WAV generated in code), so it still sounds if Chromium is dead. If the Go server itself stops answering, the page shows the red screen and beeps through WebAudio as a backup.
  - The alarm forces volume up to at least `LULLABYTE_ALARM_MIN_VOLUME`, so a volume turned down at bedtime can't mute it.
  - **Silence** mutes the tone until the stream recovers. Recovery re-arms automatically. This replaces a separate armed/paused mode. Turning the camera off during the day costs one tap, and there's no "paused" state to forget at night. The red screen stays until recovery.
  - The states are just `ok`, `alarm` and `alarm-silenced`. Unit-test them with a fake clock.
- **Screen:** backlight via `/sys/class/backlight/*/brightness` at a fixed brightness from config.
  - Sleep after 60 s of no touch. Audio keeps playing.
  - Wake on touch, on alarm, or on audio level above `LULLABYTE_WAKE_DBFS` (default -35). Stay on 30 s after the last loud sound. After the Screen off button, sound is ignored for 60 s.
  - The touch that wakes the screen must be swallowed by the UI, so it doesn't press a button.
- **Volume** via `amixer`, exposed in the UI.
- **Kiosk:** systemd starts `cage` with Chromium in kiosk mode on tty1, pointed at the local server. Flags: `--kiosk --ozone-platform=wayland --autoplay-policy=no-user-gesture-required --noerrdialogs --disable-infobars --incognito`, a profile on tmpfs, a small disk cache, and `--disable-features=WebRtcHideLocalIpsWithMdns` (so ICE uses plain IPs, not mDNS names). `kiosk.sh` waits for the local server before starting Chromium. Run the kiosk and `lullabyte monitor` as the same user. A udev rule lets that user write the backlight.

### Web UI (embedded with `go:embed`)

Plain HTML/CSS/JS, no framework, no build step, 800x480 landscape with big touch targets.
- Full-screen letterboxed video over WHEP from the camera's MediaMTX. Reconnect with backoff forever.
- Show a stale indicator whenever frames stop, even before the 30 s alarm.
- Audio level meter computed locally with a WebAudio `AnalyserNode` on the received track. The same peak value goes in the stats POST for wake-on-sound.
- Overlay: level meter, connection dot, volume, and a Silence button during an alarm.

## Configuration

`/etc/lullabyte/lullabyte.env`, plain `KEY=value` (systemd syntax: `#` comments only at line start), read by Go. `LULLABYTE_*` environment variables override it, which is how the dev targets work. `deploy/lullabyte.env` is the template and lists every key. The main ones:

```
LULLABYTE_CAMERA_HOST=lullabyte-camera.local
LULLABYTE_VIDEO_DEVICE=/dev/v4l/by-id/usb-ELP_...-video-index0
LULLABYTE_AUDIO_DEVICE=C925e
LULLABYTE_EXPECT_AUDIO=yes
LULLABYTE_VIDEO_FORMAT=yuyv
LULLABYTE_VIDEO_SIZE=640x480
LULLABYTE_VIDEO_FPS=15
LULLABYTE_ALARM_STALL_SECONDS=30
LULLABYTE_ALARM_MIN_VOLUME=70
LULLABYTE_SCREEN_SLEEP_SECONDS=60
LULLABYTE_BRIGHTNESS=60
LULLABYTE_WAKE_DBFS=-35
```

## System setup (install.sh)

Idempotent, and refuses to run while the overlay filesystem is active.
- apt: the camera gets `ffmpeg`, `v4l-utils` and `alsa-utils`. The monitor gets `chromium` (or `chromium-browser`), `cage` and `alsa-utils`.
- Installs the binary to `/usr/local/bin`, plus MediaMTX and its static `mediamtx.yml` on the camera. MediaMTX listens for RTSP on 127.0.0.1:8554 (only this Pi may publish) and WebRTC on 8889/tcp and 8189/udp; HLS, RTMP, SRT, MoQ and the API are disabled. The camera service runs as a `lullabyte` system user. Writes the env file if it's missing, and installs and enables the units.
- Camera: pins the devices (see Deploy) before enabling the service.
- **Turns off Wi-Fi power saving.** It's on by default on the Pi and causes latency spikes and dropouts.
- **Enables the hardware watchdog** (`RuntimeWatchdogSec=15` in systemd). A hung kernel then reboots instead of leaving a silent monitor.
- journald `Storage=volatile`, `RuntimeMaxUse=32M`.
- Monitor: ALSA default pointed at the output card. The headphone jack mixes Chromium and the alarm tone in hardware (no dmix: it stalled on the Pi). A USB speaker with one playback subdevice gets dmix, or the tone can't open it. Plus the backlight udev rule.

## Read-only mode

After setup, enable Raspberry Pi OS's overlay filesystem and read-only boot partition with `raspi-config` (Performance Options). The README documents the exact commands. The update flow: disable the overlay, reboot, update and/or redeploy, re-enable it, reboot. Because the overlay lives in RAM, the system keeps journald volatile and Chromium incognito with a small cache, and has no other writers. Don't run unattended upgrades.

## Deploy (from the dev machine)

Prerequisite per Pi: flash Raspberry Pi OS Lite (64-bit) with Imager, setting Wi-Fi, SSH key, user and hostname (`lullabyte-camera` / `lullabyte-monitor`).

```
make deploy ROLE=camera  HOST=lullabyte-camera.local
make deploy ROLE=monitor HOST=lullabyte-monitor.local
```

`deploy` checks the Pi is aarch64 and cross-compiles for arm64. For the camera, it also fetches the pinned MediaMTX release (`deploy/MEDIAMTX_VERSION`, checksum-verified) into `.cache/`. It copies everything with `scp` and runs `sudo install.sh <role>` over SSH, passing `VIDEO`, `AUDIO`, `CAMERA_HOST` and `EXPECT_AUDIO` through.

**Device pinning** (camera only). For each of video and audio, `install.sh` uses the first of these that applies:
1. A value passed on the command line (`VIDEO=...`, `AUDIO=...`) is written into the env file, replacing any previous value.
2. A value already in the env file is kept, so redeploys don't re-pin.
3. If exactly one candidate is present, it's pinned automatically.
4. Otherwise deploy stops with an error, lists the candidates, and shows the command to rerun:

```
$ make deploy ROLE=camera HOST=lullabyte-camera.local
Several cameras found. Rerun with VIDEO=<path>:
  /dev/v4l/by-id/usb-ELP_USB_Camera-video-index0     ELP USB Camera   MJPG,YUYV
  /dev/v4l/by-id/usb-046d_C925e_1234-video-index0    Logitech C925e   MJPG,YUYV,H264

$ make deploy ROLE=camera HOST=lullabyte-camera.local \
    VIDEO=/dev/v4l/by-id/usb-ELP_USB_Camera-video-index0
```

Before writing it, `install.sh` checks that a passed value exists on the Pi, so a typo fails at deploy instead of at night. To swap a camera later, disable read-only mode and redeploy with the new `VIDEO=`. There's no picker on the monitor and no hand-editing of the env file.

## Repo layout

```
cmd/lullabyte/main.go     # role dispatch, `devices [--pick video|audio]`
internal/config/          # env-file config
internal/camera/          # device listing, ffmpeg args and supervisor, throttle logging
internal/monitor/         # watchdog, screen, alarm tone, mixer/backlight, HTTP API
web/                      # index.html, app.js, style.css (embedded); app_test.mjs
android/                  # companion viewer app (Kotlin, libwebrtc), no alarm
deploy/
  install.sh, install_test.sh, kiosk.sh, lullabyte.env, mediamtx.yml, MEDIAMTX_VERSION
  system/                 # asound.conf, backlight udev rule, journald, watchdog, Wi-Fi
  systemd/                # mediamtx, lullabyte-camera, lullabyte-monitor, lullabyte-kiosk
docs/spike.md             # M0 hardware runbook and results
Makefile                  # build, test, deploy, dev-camera, dev-monitor
```

## Known limitations

- If the monitor Pi loses power, or the speaker is off or unplugged, nothing can alert. The hardware watchdog only covers hangs. Keep the speaker on the same power strip and check the tone during setup.
- A camera that delivers frames of a frozen scene can't be told apart from a still nursery.
- `.local` names depend on avahi. If resolution is flaky, set `LULLABYTE_CAMERA_HOST` to an IP address (and give the camera a DHCP reservation).

## Risks to check in the spike (Milestone 0)

| Risk | Check | Fallback |
|---|---|---|
| Chromium WebRTC decode too heavy on a Pi 3B | Play the stream for 30 min: CPU, temp, RAM free, dropped frames, latency | 10 fps or lower resolution; then a native player (mpv) launched by Go |
| Capture format CPU cost | Measure ffmpeg CPU for MJPEG vs YUYV at 640x480@15 into `h264_v4l2m2m` | Lower resolution |
| Reconnect shows video fast | Reload the page mid-stream; video should appear within ~2 s (SPS/PPS sent at keyframes) | `-bsf:v dump_extra` |
| Two USB devices on a Pi 3B (bandwidth, power) | Stream video and capture the mic together for 30 min; check `get_throttled` | Powered hub, or a camera with its own mic |
| Audio output shared by Chromium and `aplay` | Play the stream and the tone at the same time | Hardware subdevices on the headphone jack (dmix stalled there); dmix for one-subdevice USB speakers |
| cage as a systemd service | Kiosk starts on boot with no login, restarts after `kill` | seatd, or autologin on tty1 |
| 7" display under KMS | Auto-detect, touch, backlight sysfs path | `dtoverlay=vc4-kms-dsi-7inch` |
| Low-light frame rate | Cover the lens / dark room; fps stays at target | Lower target fps |
| A/V sync between V4L2 and ALSA | Clap on camera; sound matches picture | Drop or change `-ts mono2abs` |
| Pi OS names (mixer card/control, backlight, Chromium package, raspi-config menus) | Record them in `docs/spike.md` | Change defaults in `internal/config` |

Targets: CPU average under 70%, no thermal throttling over 30 minutes, at least 200 MB RAM free, latency under 1 s.

## Milestones

0. **Spike.** Resolve the risks above on real hardware, record the results in `docs/spike.md`, and adjust this plan.
1. **Camera + basic deploy.** Device listing and deploy-time pinning, ffmpeg supervision, MediaMTX unit, `make deploy` and `install.sh` for the camera. Stream viewable in MediaMTX's page from a laptop.
2. **Monitor playback.** Kiosk, UI server, WHEP playback with reconnect, level meter.
3. **Watchdog and alarm.** Stats POST, alarm state machine, ALSA tone, silence, fault tests.
4. **Screen and volume.** Sleep/wake (touch, alarm, sound), volume.
5. **Read-only and README.** Fresh flash → working system following only the README, then read-only mode.
6. **Soak.** 72 h in read-only mode, plus repeated power pulls.

## Post-v1

- iOS viewing (iOS likely stops audio when locked; may need a native app), and auth/HTTPS for viewers.
- Camera health API and monitor warning banners (undervoltage, temperature).
- Remote access via Tailscale, multiple cameras, public repo with curl install.
