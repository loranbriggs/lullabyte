# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project status

Lullabyte is a self-hosted, LAN-only baby monitor built from two Raspberry Pi 3B boards. `plan.md` holds the design and `tasks.md` the milestone checklist, including a "Where we are" section on what has and hasn't been verified. The software is written and unit-tested on a laptop. The remaining tasks are `[HW]` checks that need a human with the Pis; `docs/spike.md` is the runbook for them. Never mark a `[HW]` task done yourself.

## Commands

Go may not be on PATH. The Makefile falls back to `~/.local/go/bin/go`.

- `make test`: `go vet`, `go test -race ./...`, the web UI smoke test (`node web/app_test.mjs`), and `deploy/install_test.sh`
- `make e2e`: `web/e2e_test.mjs` drives the UI in headless Chromium (`CHROME=` to override) against the real monitor, MediaMTX and a test-pattern camera; checks playback, stale badge, alarm timing, Silence, recovery and the backup beep, and saves screenshots. Run it after any UI or watchdog change.
- Single Go test: `go test ./internal/monitor -run TestSilenceUntilRecovery -v`
- `make build` (host binary to `build/lullabyte`), `make arm64` (Pi binary)
- `make deploy ROLE=camera|monitor HOST=<host>.local [VIDEO=<by-id path>] [AUDIO=<ALSA card>|none] [MIC_VOLUME=0-100] [CAMERA_HOST=] [EXPECT_AUDIO=no] [ROTATE=180] [MIXER_CARD=<ALSA card>] [LEDS=off|on]`
- `make redeploy-ro ROLE=... HOST=user@host [deploy options]`: for a Pi in read-only mode; runs overlay off → reboot → deploy → overlay on → reboot
- Laptop end to end: `make dev-camera` (MediaMTX + ffmpeg test pattern) and `make dev-monitor` (UI on http://127.0.0.1:18080, alarm silent unless `ALARM_DEVICE=default`)
- `make android` (unit tests, lint, debug APK) and `make android-install [DEVICE=<adb serial>]`. Single test: `cd android && ./gradlew testDebugUnitTest --tests '*StreamHealthTest'`. Needs `ANDROID_HOME` (the Makefile defaults it to `~/Android/Sdk`).
- On the Pis: `lullabyte camera|monitor|devices [--pick video|audio]|version`

## Architecture (big picture)

One Go binary with two roles (`cmd/lullabyte`). It uses the standard library only. The web UI (`web/`) is vanilla JS with no build step, embedded via `go:embed`.

- **Camera** (`internal/camera`): `Supervisor` runs ffmpeg (`BuildArgs`) publishing RTSP to a local MediaMTX, which runs as its own systemd unit with the static `deploy/mediamtx.yml`. ffmpeg is restarted on a stalled `-progress` frame counter or on exit, and falls back to video-only while the mic is missing. The camera has no HTTP API.
- **Monitor** (`internal/monitor`): the browser plays WHEP straight from the camera's MediaMTX and POSTs `getStats()` counters every second to `/api/stats`. `Monitor` feeds them to `Watchdog` (the alarm state machine) and `Screen` (backlight logic). A 250 ms ticker re-evaluates so the alarm fires even when posts stop. Every API response is the `View` the UI renders.
- **Detection is end to end.** The alarm depends only on browser stats: missing posts, stalled `framesDecoded`, or stalled audio `packetsReceived`. Never use `totalSamplesReceived`, because it counts concealment samples. Only an *increase* counts as progress: a reconnect resets counters to zero, and treating that as progress delays the alarm (caught by `make e2e`). The tone is `aplay` fed a WAV generated in `tone.go`, so it works even if Chromium is dead.
- **Devices are pinned at deploy time** by `install.sh`, using `VIDEO=`/`AUDIO=` if passed, otherwise keeping the existing value, otherwise auto-picking a single candidate, and otherwise failing with a list. At runtime nothing is auto-detected. Never hard-code camera models.
- **Config** is `/etc/lullabyte/lullabyte.env` (`KEY=value`, `#` comments only at line start), read by Go with `LULLABYTE_*` env overrides. `deploy/lullabyte.env` is the template listing every key. Don't add a TOML/YAML dependency.
- **Android app** (`android/`, Kotlin, platform views, one dependency: prebuilt libwebrtc): a viewer that plays WHEP straight from the camera. It has no alarm, by design. `MonitorService` (a mediaPlayback foreground service) owns `StreamClient`, so sound outlives the activity; `MainActivity` only renders and handles picture-in-picture. `StreamHealth` ports the status timing in `web/app.js`: keep them in step. While the picture is hidden, sound alone counts as live, so a stalled background decoder doesn't interrupt it.
- **Read-only root** via raspi-config's overlay filesystem. `install.sh` refuses to run while it's active. Logs are volatile, and the Chromium profile is on tmpfs.

## Design rules that are easy to violate

- **Never fail silently.** Show a stale indicator as soon as frames stop. Every upstream failure must end in an alarm.
- The alarm enforces a minimum volume, and there's a startup grace period that ends early once frames arrive.
- Run the kiosk and `lullabyte monitor` as the same user. `install.sh` picks the ALSA template per output card: the headphone jack (8 hardware subdevices) is used directly, because dmix stalled on it, and a one-subdevice USB speaker gets dmix, or Chromium would block the alarm tone.
- Keep scope tight. `plan.md` lists the v1 non-goals and Post-v1 items. Don't add them back.
