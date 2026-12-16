#!/usr/bin/env bash
# Lullabyte installer. `make deploy` copies this folder to the Pi and runs it.
# Safe to rerun.
#
#   sudo [VIDEO=<by-id path>] [AUDIO=<ALSA card>|none] [MIC_VOLUME=<0-100>] [LEDS=off|on] ./install.sh camera
#   sudo [CAMERA_HOST=<host>] [EXPECT_AUDIO=yes|no] [ROTATE=0|180] [MIXER_CARD=<ALSA card>] [LEDS=off|on] ./install.sh monitor
set -euo pipefail

ROLE=${1:-}
DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# Overridable only so install_test.sh can run the helpers.
ENV_FILE=${ENV_FILE:-/etc/lullabyte/lullabyte.env}
BIN=${BIN:-/usr/local/bin}
ASOUND=${ASOUND:-/proc/asound}
VIDEO=${VIDEO:-}
AUDIO=${AUDIO:-}
CAMERA_HOST=${CAMERA_HOST:-}
EXPECT_AUDIO=${EXPECT_AUDIO:-}
ROTATE=${ROTATE:-}
MIC_VOLUME=${MIC_VOLUME:-}
LEDS=${LEDS:-}
CONFIG_TXT=${CONFIG_TXT:-/boot/firmware/config.txt}
MIXER_CARD=${MIXER_CARD:-}

say() { printf '\n==> %s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*" >&2; }
die() { printf '\nERROR: %s\n' "$*" >&2; exit 1; }

# blank_cursor_theme <dir>: an XCursor theme named "default" in <dir> whose only
# cursor is one transparent pixel. lullabyte-kiosk.service points XCURSOR_PATH
# at <dir>, so cage (wlroots loads "default" and falls back to its 'default'
# cursor for every other name) never draws a pointer. Touch doesn't move cage's
# pointer, so Chromium's cursor:none never takes over from it.
blank_cursor_theme() {
  local cursors=$1/default/cursors
  mkdir -p "$cursors"
  # XCursor file, little-endian: header (magic, 16, version 1.0, 1 TOC entry),
  # TOC (image type, nominal size 24, offset 28), image chunk (36, type, 24,
  # version 1, 1x1, hotspot 0,0, delay 0), one ARGB pixel 0.
  printf 'Xcur\x10\0\0\0\0\0\x01\0\x01\0\0\0''\x02\0\xfd\xff\x18\0\0\0\x1c\0\0\0''\x24\0\0\0\x02\0\xfd\xff\x18\0\0\0\x01\0\0\0''\x01\0\0\0\x01\0\0\0\0\0\0\0\0\0\0\0\0\0\0\0''\0\0\0\0' >"$cursors/default"
  ln -sf default "$cursors/left_ptr"
}

# ---- env file helpers ----
get_env() {
  [[ -f $ENV_FILE ]] || return 0
  sed -n "s/^$1=//p" "$ENV_FILE" | tail -n1 | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"
}

set_env() {
  local key=$1 val=$2 esc
  if grep -q "^$key=" "$ENV_FILE"; then
    esc=$(printf '%s' "$val" | sed 's/[|&\\]/\\&/g')
    sed -i "s|^$key=.*|$key=$esc|" "$ENV_FILE"
  else
    printf '%s=%s\n' "$key" "$val" >>"$ENV_FILE"
  fi
}

# install_unit <file> <name>: copy a unit, filling in the kiosk user.
install_unit() {
  sed "s/@USER@/${KIOSK_USER:-root}/g" "$DIR/systemd/$1" >"/etc/systemd/system/$1"
  chmod 0644 "/etc/systemd/system/$1"
}

# set_leds <off|on>: turn the Pi board's power and activity LEDs off for good,
# or back to the defaults. dtparam lines in config.txt apply from every boot
# (a write to /sys/class/leds is lost at reboot). The lines sit in a marked
# block under [all], so a rerun replaces them and `on` removes them.
LED_BEGIN='# >>> lullabyte leds >>>'
LED_END='# <<< lullabyte leds <<<'
set_leds() {
  [[ $1 == off || $1 == on ]] || { printf '\nLEDS=%s: want off or on.\n' "$1" >&2; return 1; }
  [[ -f $CONFIG_TXT ]] || { printf '\nNo %s on this Pi.\n' "$CONFIG_TXT" >&2; return 1; }
  local tmp
  tmp=$(mktemp)
  sed "/^$LED_BEGIN\$/,/^$LED_END\$/d" "$CONFIG_TXT" >"$tmp"
  if [[ $1 == off ]]; then
    printf '%s\n[all]\ndtparam=act_led_trigger=none\ndtparam=act_led_activelow=off\ndtparam=pwr_led_trigger=none\ndtparam=pwr_led_activelow=off\n%s\n' \
      "$LED_BEGIN" "$LED_END" >>"$tmp"
  fi
  # Rewrite in place: keeps the owner and mode, and works on a FAT boot partition.
  cat "$tmp" >"$CONFIG_TXT"
  rm -f "$tmp"
}

# with_boot_writable <command...>: run a command with the boot partition
# mounted read-write, and put it back read-only if that's how it was.
with_boot_writable() {
  local dir ro=0 rc=0
  dir=$(dirname "$CONFIG_TXT")
  if findmnt -n -o OPTIONS "$dir" 2>/dev/null | grep -qw ro; then
    ro=1
    mount -o remount,rw "$dir" || return 1
  fi
  "$@" || rc=$?
  ((ro)) && mount -o remount,ro "$dir"
  return "$rc"
}

# asound_template <card>: which asound.conf template fits an output card. A
# card with several playback subdevices (the Pi's headphone jack) mixes
# Chromium and the alarm tone in hardware, and dmix stalled on it. A card with
# one subdevice (most USB speakers) needs dmix, or the tone can't open it.
asound_template() {
  local n
  n=$(sed -n 's/^subdevices_count *: *//p' "$ASOUND/$1/pcm0p/info" 2>/dev/null | head -n1)
  if [[ $n == 1 ]]; then echo asound-dmix.conf; else echo asound.conf; fi
}

# set_mic_volume <percent>: save the camera mic's capture volume (0-100).
set_mic_volume() {
  if [[ ! $1 =~ ^[0-9]+$ ]] || (($1 > 100)); then
    printf '\nMIC_VOLUME=%s: want a whole number from 0 to 100.\n' "$1" >&2
    return 1
  fi
  set_env LULLABYTE_MIC_VOLUME "$1"
  echo "Mic volume: $1%"
}

# set_mixer_card <card>: save the monitor's output card, if it's plugged in.
set_mixer_card() {
  if [[ ! -e $ASOUND/$1 ]]; then
    printf '\nMIXER_CARD=%s is not on this Pi. Sound cards:\n' "$1" >&2
    cat "$ASOUND/cards" >&2
    return 1
  fi
  set_env LULLABYTE_MIXER_CARD "$1"
  echo "Output card: $1"
}

# pin <video|audio> <passed value> <env key>: see Deploy in plan.md.
pin() {
  local kind=$1 passed=$2 key=$3 upper current picked
  upper=${kind^^}
  current=$(get_env "$key")
  if [[ -n $passed ]]; then
    if [[ $kind == video && ! -e $passed ]] ||
      [[ $kind == audio && $passed != none && ! -e $ASOUND/$passed ]]; then
      printf '\n%s=%s is not on this Pi. Plugged in now:\n\n' "$upper" "$passed" >&2
      "$BIN/lullabyte" devices >&2
      return 1
    fi
    set_env "$key" "$passed"
    echo "Pinned $kind: $passed"
  elif [[ -n $current ]]; then
    echo "Keeping $kind: $current (pass $upper= to change)"
    if [[ $kind == video && ! -e $current ]] ||
      [[ $kind == audio && $current != none && ! -e $ASOUND/$current ]]; then
      warn "$current is not plugged in right now"
    fi
  elif picked=$("$BIN/lullabyte" devices --pick "$kind"); then
    set_env "$key" "$picked"
    echo "Only one $kind device found; pinned $picked"
  else
    echo >&2
    return 1
  fi
}

main() {
  # ---- checks ----
  [[ $ROLE == camera || $ROLE == monitor ]] || die "usage: install.sh camera|monitor"
  [[ $EUID -eq 0 ]] || die "run as root (sudo)"
  if [[ $(findmnt -n -o FSTYPE /) == overlay ]]; then
    die "Read-only mode (overlay filesystem) is on, so nothing would stick.
  Turn it off first (sudo raspi-config > Performance Options > Overlay File System), reboot, and redeploy."
  fi
  [[ $(uname -m) == aarch64 ]] || die "expected 64-bit Raspberry Pi OS (aarch64), got $(uname -m)"

  say "Installing lullabyte ($ROLE)"
  install -m 0755 "$DIR/lullabyte" "$BIN/lullabyte"
  install -d -m 0755 /etc/lullabyte
  if [[ ! -f $ENV_FILE ]]; then
    install -m 0644 "$DIR/lullabyte.env" "$ENV_FILE"
    echo "Created $ENV_FILE"
  fi

  # ---- packages ----
  say "Installing packages (this takes a while the first time)"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q
  if [[ $ROLE == camera ]]; then
    apt-get install -y -q --no-install-recommends ffmpeg v4l-utils alsa-utils
  else
    CHROMIUM=chromium
    apt-cache show chromium >/dev/null 2>&1 || CHROMIUM=chromium-browser
    apt-get install -y -q "$CHROMIUM" cage alsa-utils
  fi

  # ---- system settings (both roles) ----
  say "System settings"
  install -D -m 0644 "$DIR/system/journald.conf" /etc/systemd/journald.conf.d/lullabyte.conf
  install -D -m 0644 "$DIR/system/watchdog.conf" /etc/systemd/system.conf.d/lullabyte-watchdog.conf
  echo "journald: RAM only, 32M max. Hardware watchdog: 15 s."
  if [[ -d /etc/NetworkManager/conf.d ]]; then
    install -m 0644 "$DIR/system/wifi-powersave.conf" /etc/NetworkManager/conf.d/lullabyte-wifi-powersave.conf
    echo "Wi-Fi power saving: off (applies from next reconnect/reboot)"
  else
    warn "NetworkManager not found; Wi-Fi power saving left as is"
  fi
  command -v iw >/dev/null && iw dev wlan0 set power_save off 2>/dev/null || true
  systemctl daemon-reexec
  systemctl restart systemd-journald

  if [[ -n $LEDS ]]; then
    with_boot_writable set_leds "$LEDS" || die "Couldn't change the LED setting in $CONFIG_TXT. Rerun make deploy with LEDS=off or LEDS=on."
    echo "Board LEDs: $LEDS (takes effect at the next reboot)"
  fi

  # ---- camera ----
  if [[ $ROLE == camera ]]; then
    say "Camera devices"
    failed=0
    pin video "$VIDEO" LULLABYTE_VIDEO_DEVICE || failed=1
    pin audio "$AUDIO" LULLABYTE_AUDIO_DEVICE || failed=1
    if ((failed)); then
      die "Couldn't pin the devices above. Rerun make deploy with VIDEO=... and/or AUDIO=...
  Example: make deploy ROLE=camera HOST=$(hostname).local VIDEO=/dev/v4l/by-id/<name>-video-index0 AUDIO=<card>"
    fi

    if [[ -n $MIC_VOLUME ]]; then
      set_mic_volume "$MIC_VOLUME" || die "Rerun make deploy with MIC_VOLUME=<0-100>"
    fi

    say "MediaMTX"
    install -m 0755 "$DIR/mediamtx" "$BIN/mediamtx"
    install -m 0644 "$DIR/mediamtx.yml" /etc/lullabyte/mediamtx.yml
    "$BIN/mediamtx" --version 2>/dev/null || true

    id lullabyte >/dev/null 2>&1 ||
      useradd --system --no-create-home --shell /usr/sbin/nologin --groups video,audio lullabyte

    install_unit mediamtx.service
    install_unit lullabyte-camera.service
    UNITS=(mediamtx.service lullabyte-camera.service)
  fi

  # ---- monitor ----
  if [[ $ROLE == monitor ]]; then
    KIOSK_USER=${SUDO_USER:-}
    [[ -n $KIOSK_USER && $KIOSK_USER != root ]] || KIOSK_USER=$(id -nu 1000 2>/dev/null) ||
      die "can't find the Pi's login user; run with sudo from that user"
    say "Monitor (kiosk user: $KIOSK_USER)"
    [[ -n $CAMERA_HOST ]] && set_env LULLABYTE_CAMERA_HOST "$CAMERA_HOST" && echo "Camera host: $CAMERA_HOST"
    [[ -n $EXPECT_AUDIO ]] && set_env LULLABYTE_EXPECT_AUDIO "$EXPECT_AUDIO" && echo "Expect audio: $EXPECT_AUDIO"
    [[ -n $ROTATE ]] && set_env LULLABYTE_SCREEN_ROTATE "$ROTATE" && echo "Screen rotation: $ROTATE"
    if [[ -n $MIXER_CARD ]]; then
      set_mixer_card "$MIXER_CARD" || die "Rerun make deploy with MIXER_CARD=<one of these>"
    fi

    for g in video audio render input; do
      getent group "$g" >/dev/null && usermod -aG "$g" "$KIOSK_USER"
    done
    install -D -m 0755 "$DIR/kiosk.sh" /usr/local/lib/lullabyte/kiosk.sh
    blank_cursor_theme /usr/local/share/lullabyte/cursors

    CARD=$(get_env LULLABYTE_MIXER_CARD)
    CARD=${CARD:-Headphones}
    if [[ -f /etc/asound.conf ]] && ! grep -q Lullabyte /etc/asound.conf; then
      cp /etc/asound.conf /etc/asound.conf.before-lullabyte
      echo "Saved the old /etc/asound.conf as /etc/asound.conf.before-lullabyte"
    fi
    TEMPLATE=$(asound_template "$CARD")
    sed "s/@CARD@/$CARD/g" "$DIR/system/$TEMPLATE" >/etc/asound.conf
    echo "Audio output: card $CARD ($TEMPLATE)"
    [[ -e /proc/asound/$CARD ]] || warn "ALSA card '$CARD' not found. Cards: $(tr '\n' ' ' </proc/asound/cards)"

    install -m 0644 "$DIR/system/90-lullabyte-backlight.rules" /etc/udev/rules.d/
    udevadm control --reload
    udevadm trigger --subsystem-match=backlight --action=add
    if ! ls /sys/class/backlight/* >/dev/null 2>&1; then
      warn "no backlight found: is the 7\" display connected? Screen sleep won't work without it."
    fi

    # The kiosk takes over tty1.
    systemctl disable getty@tty1.service 2>/dev/null || true
    install_unit lullabyte-monitor.service
    install_unit lullabyte-kiosk.service
    UNITS=(lullabyte-monitor.service lullabyte-kiosk.service)
  fi

  # ---- start ----
  say "Starting services"
  systemctl daemon-reload
  systemctl enable "${UNITS[@]}"
  systemctl restart "${UNITS[@]}"
  sleep 3
  systemctl --no-pager --lines=0 status "${UNITS[@]}" || true

  say "Done"
  if [[ $ROLE == camera ]]; then
    echo "Check the stream from a laptop: http://$(hostname).local:8889/nursery"
    echo "Logs: journalctl -u lullabyte-camera -u mediamtx -f"
  else
    echo "The kiosk should be showing the camera now."
    echo "Logs: journalctl -u lullabyte-monitor -u lullabyte-kiosk -f"
  fi
  echo "When everything works, turn on read-only mode (see README)."
}

# Run unless sourced by install_test.sh.
if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  main "$@"
fi
