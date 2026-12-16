# Lullabyte

A self-hosted baby monitor made from two Raspberry Pi 3 Model B boards: a camera unit in the nursery and a bedside monitor with the 7" touch display. No cloud, no accounts, LAN only. If video, sound or the connection stops, the monitor turns red and sounds an alarm.

> **Status:** the software is written and unit-tested, but hasn't run on the Pis yet. Steps marked *(verify)* still need checking on real hardware (see `tasks.md`).

## What it looks like

The bedside monitor's 800x480 touch screen (shown with a test pattern instead of a camera):

| | |
|---|---|
| <img src="docs/screenshots/playing.png" width="400" alt="Live picture with the sound meter on the right and volume buttons"> | <img src="docs/screenshots/stale.png" width="400" alt="Frozen picture greyed out with a 'No new picture for 2 s' badge"> |
| **Watching:** live picture, sound meter (the white line is the wake-on-sound level), connection dot and volume. | **Stale:** 2 s without a new frame, the picture is greyed out and labelled, so a frozen image is never mistaken for a quiet nursery. |
| <img src="docs/screenshots/alarm.png" width="400" alt="Red NO SIGNAL screen with a Silence button"> | <img src="docs/screenshots/silenced.png" width="400" alt="Dark red NO SIGNAL screen, silenced"> |
| **Alarm:** after 30 s without picture or sound, the screen turns red and a tone plays. | **Silenced:** the tone stops and a red banner replaces the full red screen until the signal returns; then the alarm re-arms. |

`make e2e` regenerates these screenshots.

## What you need

| Unit | Parts |
|---|---|
| Camera | Raspberry Pi 3B, official 2.5 A supply, a USB camera, a USB microphone (or a webcam with a mic) |
| Monitor | Raspberry Pi 3B, official 2.5 A supply, Raspberry Pi 7" Touch Display, powered speaker on the 3.5 mm jack |

A dev machine (Linux or macOS) with `make`, `ssh`, `curl` and [Go](https://go.dev/dl/) 1.24 or newer.

## 1. Flash both Pis

With [Raspberry Pi Imager](https://www.raspberrypi.com/software/), flash **Raspberry Pi OS Lite (64-bit)** to each card. In Imager's settings, set:

- hostname: `lullabyte-camera` for the camera, `lullabyte-monitor` for the monitor
- a username, your Wi-Fi, and SSH with your public key

Boot both and check that `ssh lullabyte-camera.local` and `ssh lullabyte-monitor.local` work. Give both Pis a DHCP reservation on your router if you can.

## 2. Deploy the camera

Plug in the camera and the mic, then from this repo:

```
make deploy ROLE=camera HOST=lullabyte-camera.local
```

This builds the program, copies it to the Pi with a pinned MediaMTX release, installs packages and starts the services. The first run takes several minutes (apt).

**Choosing the camera and mic.** If only one camera and one mic are plugged in, they're picked automatically. If there are several, deploy stops and lists them:

```
Several video devices found. Rerun with VIDEO=<one of these>:
  /dev/v4l/by-id/usb-ELP_USB_Camera-video-index0   ELP USB Camera   MJPG,YUYV
  /dev/v4l/by-id/usb-046d_Logitech_Webcam_C925e_AB12-video-index0   Logitech Webcam C925e   MJPG,YUYV,H264
```

Rerun with your choice:

```
make deploy ROLE=camera HOST=lullabyte-camera.local \
  VIDEO=/dev/v4l/by-id/usb-ELP_USB_Camera-video-index0 AUDIO=C925e
```

The choice is saved on the Pi, and later deploys keep it unless you pass `VIDEO=` or `AUDIO=` again. `AUDIO=none` runs video only. Some USB mics come up with their capture volume at 0%, which streams silence: pass `MIC_VOLUME=75` (0 to 100) and the camera sets it every time it starts, so it survives read-only mode. To see what's plugged in, run `lullabyte devices` on the camera Pi.

**Check it:** open `http://lullabyte-camera.local:8889/nursery` on a laptop or phone. You should see and hear the nursery.

## 3. Deploy the monitor

```
make deploy ROLE=monitor HOST=lullabyte-monitor.local
```

Options: `CAMERA_HOST=192.168.1.50` if `.local` names are unreliable on your network, `EXPECT_AUDIO=no` if the camera runs with `AUDIO=none`, `ROTATE=180` if the display is upside down, and `MIXER_CARD=<card>` if the speaker is a USB one (see `aplay -l` on the Pi). That sets the output card for both the alarm and the volume buttons.

**Board LEDs (either Pi):** deploy with `LEDS=off` to turn the red power and green activity LEDs off for good, or `LEDS=on` to restore them. It edits `/boot/firmware/config.txt`, so it survives read-only mode, and takes effect after a reboot (`make redeploy-ro` already reboots). Turning them off through `/sys/class/leds` doesn't last: read-only mode forgets it at every boot.

The touch screen should show the camera within a minute. Then test the alarm: unplug the camera's USB cable. After about 10 seconds the status turns to **No signal** with a red banner, and after about 30 seconds the monitor turns red and beeps. Tap **Silence**, plug the camera back in, and check that it recovers by itself.

## Using it

- **Layout:** the picture sits in the middle with nothing on top of it. Left: clock, connection status, **Screen off**. Right: sound meter and volume.
- **Status** comes from the last new frame: **Live**, **Reconnecting** (no new frame for 3 s, picture greyed out), **No signal** (10 s, with a red banner over the picture).
- **Screen** sleeps after 60 s, or right away with **Screen off** (a short notice first). Sound, video and the alarm keep running. Touch to wake it: that touch, and any within half a second, doesn't press anything. It also wakes on loud sounds (ignored for 60 s after **Screen off**), on No signal and on an alarm.
- **Volume:** the + and − buttons. During an alarm, the volume is raised to at least 70% so the tone can't be lowered by accident. **At 0 (mute icon) the alarm is visual only:** no tone and no raise.
- **Sound meter** on the right shows the nursery level even with the volume down. The tick marks the wake-on-sound level (`LULLABYTE_WAKE_DBFS`).
- **Alarm:** a red NO SIGNAL screen plus a tone when the picture, the sound, or the monitor's own browser stops for 30 s. **Silence** stops the tone and shrinks the alarm to a red banner until the signal comes back, and the screen can sleep again; the next failure alarms again. If you switch the camera off during the day, tap Silence once.
- **Night brightness:** all interface colours are in the `:root` block at the top of `web/style.css`.
- **No alarm for the first 90 s after boot**, or until the stream first comes up, whichever is sooner.

## 4. Read-only mode

Once both units work, protect the SD cards from power cuts. On each Pi:

```
sudo raspi-config
```

Choose **Performance Options → Overlay File System**, enable it, and say yes to making the boot partition read-only. Reboot. *(verify: exact menu names on current Pi OS)*

From now on, changes don't survive a reboot.

**To update or change settings:** run `sudo raspi-config`, disable the overlay (and boot partition protection), reboot, then `sudo apt full-upgrade` and/or redeploy from the dev machine, re-enable the overlay, and reboot. `make deploy` refuses to run while read-only mode is on.

To redeploy in one step, use `make redeploy-ro` with the same options as `make deploy`:

```
make redeploy-ro ROLE=monitor HOST=lullabyte@lullabyte-monitor.local
```

It turns read-only mode off, reboots, deploys, turns read-only mode back on, and reboots again. Give `HOST` as `user@host` unless your SSH config sets the user. sudo on the Pi may ask for your password twice. If the deploy fails, the Pi stays writable, so you can fix the problem and run it again.

## Android app

<img src="docs/screenshots/android-icon.png" width="96" alt="App icon: a sleeping moon in a nightcap"> <img src="docs/screenshots/android.png" width="480" alt="The app in landscape: picture, status, sound meter and volume">

`android/` is a companion app that turns any phone or tablet with Android 8 or newer into an extra monitor, on the same network as the camera. **It has no alarm:** it only shows and plays the stream. Keep the bedside monitor as the one that wakes you.

Connect the device over adb (USB or wireless), then:

```
make android-install                  # DEVICE=<serial from `adb devices`> if several are connected
```

This needs JDK 17 and the Android SDK (`ANDROID_HOME`, default `~/Android/Sdk`). `make android` runs the unit tests and lint and leaves the APK in `android/app/build/outputs/apk/debug/`.

- **Camera:** it connects to `lullabyte-camera.local`. To use another name or IP address, tap the sliders button.
- **Leaving the app** shrinks it to picture-in-picture. Closing that window, or turning the screen off, leaves the sound playing.
- **To stop it,** press **Stop** in its notification. That notification also shows the connection state. It never makes a sound.
- **Status** works as on the monitor: **Live**, **Reconnecting** (picture dimmed after 3 s without a new frame), **No signal** (10 s). "No sound from camera" appears if only the sound stops.
- **Volume** is the device's media volume. The meter shows the nursery level even when that's at zero.

## Settings

Settings live in `/etc/lullabyte/lullabyte.env` on each Pi. The file lists every option with its default. Most people never need to change them. After editing (read-only mode off), restart with `sudo systemctl restart lullabyte-camera` or `sudo systemctl restart lullabyte-monitor`.

## Troubleshooting

| Symptom | Look at |
|---|---|
| Monitor red, "no video" | Camera Pi: `journalctl -u lullabyte-camera -u mediamtx -n 50`. Does `http://lullabyte-camera.local:8889/nursery` play on a laptop? |
| "Camera not found" in the camera log | The pinned camera is unplugged or changed. `lullabyte devices`, then redeploy with `VIDEO=`. |
| Picture but "no sound" alarm | Mic unplugged (the camera keeps sending video and the monitor alarms on sound), or the camera runs `AUDIO=none` but the monitor still expects audio: redeploy the monitor with `EXPECT_AUDIO=no`. |
| Stream drops on Wi-Fi | Signal strength (`iw dev wlan0 link`); 2.4 GHz only on the Pi 3B. |
| Camera log shows "under-voltage" | Use the official 2.5 A supply; shorter USB cables. |
| Black monitor screen | `journalctl -u lullabyte-kiosk -n 50` and `journalctl -u lullabyte-monitor -n 50`. |
| Volume buttons do nothing | `amixer -c Headphones scontrols`; set `LULLABYTE_MIXER_CARD` / `LULLABYTE_MIXER_CONTROL`. |

Logs live in RAM only and are lost on reboot.

## Development

```
make test          # Go vet + unit tests, web UI smoke test (node), install.sh tests
make e2e           # the UI in headless Chromium against the real monitor, MediaMTX and a test camera
make build         # build/lullabyte for this machine
```

Run both roles on a laptop with a test pattern instead of a camera (needs `ffmpeg` with libx264 and libopus):

```
make dev-camera    # terminal 1: MediaMTX + test-pattern camera
make dev-monitor   # terminal 2: then open http://127.0.0.1:18080 in Chrome
```

The dev monitor's alarm is silent unless you run `ALARM_DEVICE=default make dev-monitor`. Normal Chrome blocks sound until you click the page.

See `plan.md` for the design and `tasks.md` for progress.
