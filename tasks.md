# Lullabyte: Tasks

See `plan.md` for design and rationale. Work milestones in order. Each task should leave the repo building with tests passing (`make test`). [HW] tasks need a human with the Pis.

## Where we are (2026-12-11)

All software tasks are written and tested on a laptop. Everything left needs the Pis. **Start tomorrow with `docs/spike.md`**: it's a step-by-step runbook for M0 that uses the real deploy, so the M0, M1 and M2 hardware checks largely happen together.

What was verified without hardware:
- Go unit tests (config, device listing, ffmpeg supervisor with a fake ffmpeg, watchdog, screen, tone, mixer, backlight, HTTP API); `make test` runs them with the race detector.
- `web/app_test.mjs`: the UI run in Node against fake WebRTC/DOM/fetch (stats posts, stale badge, reconnect, alarm states, wake shield, volume, backup beep).
- `deploy/install_test.sh`: device pinning and env-file editing.
- Real MediaMTX v1.21.4 with our `mediamtx.yml`, fed by `lullabyte camera` using an ffmpeg test pattern and libx264: stream online with H264 + Opus; ffmpeg restarted after killing MediaMTX and after killing ffmpeg.
- `lullabyte monitor` over HTTP: alarm after the stall time, silence, recovery.
- **The UI in real headless Chromium** (`make e2e`, 20 checks): WHEP playback with sound, level meter, stale badge, reconnect, alarm 10 s after the stream dies, Silence, automatic recovery, and the page's backup beep when the Go service dies. This found and fixed two bugs: the video ended up muted (two tracks aborting each other's `play()`), and the alarm came about 18 s late (a counter reset to zero counted as progress).
- `make arm64` builds; MediaMTX arm64 download and checksum check works; `make -n deploy` output reviewed.

Not verified yet (first things to watch on hardware):
- The UI on the Pi's Chromium and touch screen (it's verified in desktop headless Chromium): performance, touch, the cage kiosk.
- `h264_v4l2m2m`, `-ts mono2abs`, and the exposure controls on the real camera.
- `install.sh` end to end, the cage kiosk unit, `asound.conf`, the backlight udev rule, and the default names `Headphones`/`PCM`.

## M0: Spike

- [x] Scaffold `go.mod`, Makefile (`build`, `test`, arm64 cross-compile)
- [ ] [HW] Camera Pi: record `v4l2-ctl --list-devices`, `--list-formats-ext`, `arecord -l` (spike.md §1)
- [ ] [HW] Measure ffmpeg CPU for MJPEG vs YUYV 640x480@15 into `h264_v4l2m2m` + Opus, with the mic capturing at the same time; pick defaults (§2–3)
- [ ] [HW] Run MediaMTX with that pipeline and view it on a laptop. Reload mid-stream and confirm video within ~2 s; check A/V sync (§4)
- [ ] [HW] Dark room: confirm fps holds with `exposure_auto_priority=0` (or equivalent) (§5)
- [ ] [HW] Monitor Pi: display auto-detect, touch, backlight sysfs path under KMS; ALSA card and mixer control names (§7)
- [ ] [HW] cage + Chromium kiosk as a systemd service, playing the stream for 30 min: CPU, temp, RAM free, dropped frames, latency (§8–9)
- [ ] [HW] Chromium audio and a concurrent `aplay` share the 3.5 mm output (§10)
- [ ] Fill in the results in `docs/spike.md` (runbook written); update `plan.md` and config defaults if any target was missed or names differ

## M1: Camera + basic deploy

- [x] `internal/config`: env-file parser with defaults and validation; tests
- [x] Device listing: `lullabyte devices` (by-id path, name, formats; ALSA capture cards) and `lullabyte devices --pick video|audio` (prints the single candidate, or exits 2 with the list); tests with fixture `/dev/v4l/by-id` and `/proc/asound` data
- [x] ffmpeg supervisor: build the command from the pinned devices in config (no runtime auto-detection), set exposure controls, parse the `-progress` frame counter, restart on a 5 s stall or exit with backoff, video-only fallback if the mic is missing; tests with a fake ffmpeg
- [x] Log `vcgencmd get_throttled` changes
- [x] `deploy/`: static `mediamtx.yml`, `MEDIAMTX_VERSION`, systemd units for `mediamtx` and `lullabyte-camera`
- [x] `make deploy ROLE=camera HOST= [VIDEO=] [AUDIO=]`: arm64 build, fetch MediaMTX into a cache, scp, run `install.sh` passing `VIDEO`/`AUDIO`
- [x] `install.sh` (camera part): apt deps, binaries, env file, units, Wi-Fi power save off, hardware watchdog, volatile journald, refuse when the overlay is active
- [x] `install.sh` device pinning: use the passed value (after checking it exists), else keep the existing env value, else auto-pin a single candidate, else fail listing the candidates and the rerun command; tests in `deploy/install_test.sh`
- [ ] [HW] First real `make deploy ROLE=camera`: `install.sh` runs clean end to end (fix anything Pi OS-specific)
- [ ] [HW] Deploy with both the ELP and the C925e plugged in: first run fails with the list; rerun with `VIDEO=` pins the ELP; a plain redeploy keeps it
- [ ] [HW] Stream viewable from a laptop; unplug/replug the camera and the mic and confirm recovery

## M2: Monitor playback

- [x] UI server on 127.0.0.1:8080 serving embedded `web/`
- [x] UI: full-screen letterboxed WHEP player, reconnect with backoff forever, stale-frame indicator
- [x] UI: WebAudio level meter
- [x] Kiosk systemd unit (cage + Chromium flags from the plan), same user as `lullabyte-monitor`
- [x] `make deploy ROLE=monitor` and the `install.sh` monitor part: apt deps, ALSA default, backlight udev rule, units
- [x] UI verified in desktop headless Chromium against real services (`make e2e`)
- [ ] [HW] Boot the monitor with the camera running: video and audio play with no interaction

## M3: Watchdog and alarm

- [x] `POST /api/stats`; the response carries UI state
- [x] Alarm state machine (`ok` / `alarm` / `alarm-silenced`): stalled `framesDecoded`, stalled audio `packetsReceived`, missing posts, startup grace, silence until recovery; tests with a fake clock
- [x] Looping ALSA tone (WAV generated in code), with the volume floor while alarming
- [x] UI: red NO SIGNAL screen and Silence button; page beeps itself if the Go server dies
- [ ] [HW] Fault tests. Each must alarm within the threshold and clear on recovery: unplug the camera, unplug the mic, power off the camera Pi, kill camera Wi-Fi, kill ffmpeg, kill MediaMTX, kill Chromium

## M4: Screen and volume

- [x] Backlight sleep after inactivity at the configured brightness; audio continues
- [x] Wake on touch (swallow the waking touch), on alarm, and on level above the threshold, holding 30 s after the last loud sound
- [x] Volume via `amixer`, UI control
- [ ] [HW] Screen sleeps and wakes on the real display; the waking touch doesn't press a button
- [ ] [HW] Wake-on-sound with real noise near the crib mic; tune `LULLABYTE_WAKE_DBFS`

## M5: Read-only and README

- [x] `README.md`: flashing with Imager, deploy, pinning and swapping devices with `VIDEO=`/`AUDIO=`, enabling and disabling read-only with `raspi-config`, update flow, troubleshooting
- [ ] [HW] Fix the README's *(verify)* items (raspi-config menu names)
- [ ] [HW] Fresh flash → deploy → working system on both Pis following only the README
- [ ] [HW] Enable read-only on both; confirm everything works after a reboot

## M6: Soak

- [ ] [HW] 72 h in read-only mode; track RAM, overlay usage, temps, and alarm/restart counts from the journal (`journalctl -u lullabyte-monitor | grep ALARM`, `journalctl -u lullabyte-camera | grep restarting`)
- [ ] [HW] Pull power on each unit 10+ times; confirm a clean boot and recovery every time
- [ ] Record the results in `docs/soak.md`; fix anything found

## Android app

- [x] Viewer app with no alarm: WHEP playback, status, sound meter, volume, camera address setting, icon
- [x] Foreground service with notification, and picture-in-picture
- [x] Unit tests; outage, recovery, picture-in-picture and Stop checked on an emulator with the test camera
- [x] Pixel Tablet with the real camera: live picture, picture-in-picture, sound with the screen off and in forced Doze
- [ ] [HW] Overnight run with the screen off, on battery
