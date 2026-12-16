#!/usr/bin/env bash
# Tests for install.sh's env-file helpers and device pinning. Runs anywhere
# (no Pi, no root): it sources install.sh with temp paths and a fake lullabyte.
set -euo pipefail

T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin" "$T/asound/C925e" "$T/dev"
touch "$T/dev/elp-video-index0" "$T/dev/c925e-video-index0"

# Fake `lullabyte devices [--pick kind]`: FAKE_VIDEO / FAKE_AUDIO hold the
# single candidate, or are empty to simulate "several found".
cat >"$T/bin/lullabyte" <<'EOF'
#!/usr/bin/env bash
if [[ ${2:-} == --pick ]]; then
  v=FAKE_${3^^}
  if [[ -n ${!v:-} ]]; then echo "${!v}"; exit 0; fi
  echo "Several $3 devices found. Rerun with ${3^^}=<one of these>:" >&2; exit 2
fi
echo "Cameras: (fake list)"
EOF
chmod +x "$T/bin/lullabyte"

export ENV_FILE=$T/lullabyte.env BIN=$T/bin ASOUND=$T/asound
# shellcheck source=install.sh
source "$(dirname "$0")/install.sh"
set +e # pin returns 1 on purpose in some cases

fails=0
check() { # check <description> <got> <want>
  if [[ $2 == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); fi
}
quiet() { "$@" >/dev/null 2>&1; }

cp "$(dirname "$0")/lullabyte.env" "$ENV_FILE"

# Fresh install, exactly one candidate each: auto-pinned.
FAKE_VIDEO=$T/dev/elp-video-index0 FAKE_AUDIO=C925e quiet pin video "" LULLABYTE_VIDEO_DEVICE
check "auto-pin single camera" "$(get_env LULLABYTE_VIDEO_DEVICE)" "$T/dev/elp-video-index0"
FAKE_AUDIO=C925e quiet pin audio "" LULLABYTE_AUDIO_DEVICE
check "auto-pin single mic" "$(get_env LULLABYTE_AUDIO_DEVICE)" "C925e"

# Redeploy with nothing passed: kept, even if detection would now differ.
FAKE_VIDEO=$T/dev/c925e-video-index0 quiet pin video "" LULLABYTE_VIDEO_DEVICE
check "redeploy keeps pinned camera" "$(get_env LULLABYTE_VIDEO_DEVICE)" "$T/dev/elp-video-index0"

# Passing VIDEO= replaces it.
quiet pin video "$T/dev/c925e-video-index0" LULLABYTE_VIDEO_DEVICE
check "VIDEO= replaces" "$(get_env LULLABYTE_VIDEO_DEVICE)" "$T/dev/c925e-video-index0"

# A typo fails and leaves the old value.
quiet pin video "$T/dev/typo" LULLABYTE_VIDEO_DEVICE
check "bad VIDEO= fails" "$?" "1"
check "bad VIDEO= keeps old value" "$(get_env LULLABYTE_VIDEO_DEVICE)" "$T/dev/c925e-video-index0"
quiet pin audio "NoSuchCard" LULLABYTE_AUDIO_DEVICE
check "bad AUDIO= fails" "$?" "1"

# AUDIO=none is always accepted.
quiet pin audio none LULLABYTE_AUDIO_DEVICE
check "AUDIO=none" "$(get_env LULLABYTE_AUDIO_DEVICE)" "none"

# Fresh install with several cameras: fails, nothing written.
cp "$(dirname "$0")/lullabyte.env" "$ENV_FILE"
FAKE_VIDEO= quiet pin video "" LULLABYTE_VIDEO_DEVICE
check "several cameras fails" "$?" "1"
check "several cameras writes nothing" "$(get_env LULLABYTE_VIDEO_DEVICE)" ""

# set_env/get_env round-trip awkward characters and only touch one key.
set_env LULLABYTE_CAMERA_HOST 'a|b&c\d'
set_env LULLABYTE_CAMERA_HOST 'x|y&z\w'
check "set_env special chars" "$(get_env LULLABYTE_CAMERA_HOST)" 'x|y&z\w'
check "set_env no duplicates" "$(grep -c '^LULLABYTE_CAMERA_HOST=' "$ENV_FILE")" "1"
check "template comments kept" "$(grep -c '^#LULLABYTE_VIDEO_FPS=' "$ENV_FILE")" "1"

# MIC_VOLUME and MIXER_CARD are validated before they're saved.
quiet set_mic_volume 75
check "MIC_VOLUME saved" "$(get_env LULLABYTE_MIC_VOLUME)" "75"
quiet set_mic_volume 0
check "MIC_VOLUME=0 accepted" "$(get_env LULLABYTE_MIC_VOLUME)" "0"
for bad in 101 -5 loud 7.5 ""; do
  quiet set_mic_volume "$bad"
  check "MIC_VOLUME='$bad' rejected" "$? $(get_env LULLABYTE_MIC_VOLUME)" "1 0"
done
mkdir -p "$T/asound/Device"
printf ' 0 [Device ]: USB-Audio\n' >"$T/asound/cards"
quiet set_mixer_card Device
check "MIXER_CARD saved" "$(get_env LULLABYTE_MIXER_CARD)" "Device"
quiet set_mixer_card NoSuchCard
check "bad MIXER_CARD fails" "$?" "1"
check "bad MIXER_CARD keeps old value" "$(get_env LULLABYTE_MIXER_CARD)" "Device"

# LEDS=off writes a marked dtparam block under [all]; on removes it; reruns don't pile up.
CONFIG_TXT=$T/config.txt
printf 'dtparam=audio=on\n\n[cm5]\ndtoverlay=dwc2,dr_mode=host\n\n[all]\n' >"$CONFIG_TXT"
set_leds off; set_leds off
check "LEDS=off: one block" "$(grep -c '>>> lullabyte leds' "$CONFIG_TXT")" "1"
check "LEDS=off: four dtparams" "$(grep -c '^dtparam=\(act\|pwr\)_led_' "$CONFIG_TXT")" "4"
check "LEDS=off: after an [all] header" "$(awk '/^\[/{s=$0} /^dtparam=act_led_trigger=none/{print s}' "$CONFIG_TXT")" "[all]"
check "LEDS=off: other lines kept" "$(grep -c '^dtparam=audio=on$\|^dtoverlay=dwc2' "$CONFIG_TXT")" "2"
set_leds on
check "LEDS=on removes the block" "$(grep -c 'led' "$CONFIG_TXT")" "0"
check "LEDS=on keeps the rest" "$(grep -c '^dtparam=audio=on$\|^dtoverlay=dwc2' "$CONFIG_TXT")" "2"
set_leds bogus 2>/dev/null; check "LEDS=bogus rejected" "$?" "1"
CONFIG_TXT=$T/missing.txt; set_leds off 2>/dev/null; check "missing config.txt fails" "$?" "1"

# The ALSA template follows the card's playback subdevice count.
mkdir -p "$T/asound/Headphones/pcm0p" "$T/asound/Device/pcm0p" "$T/asound/NoInfo"
printf 'card: 0\nsubdevices_count: 8\n' >"$T/asound/Headphones/pcm0p/info"
printf 'card: 1\nsubdevices_count             : 1\n' >"$T/asound/Device/pcm0p/info"
check "headphone jack: direct" "$(asound_template Headphones)" "asound.conf"
check "single-subdevice USB card: dmix" "$(asound_template Device)" "asound-dmix.conf"
check "unknown card: direct" "$(asound_template NoInfo)" "asound.conf"
check "both templates fill the card" "$(for f in asound asound-dmix; do sed 's/@CARD@/X/g' "$(dirname "$0")/system/$f.conf" | grep -c '@'; done | xargs)" "0 0"

# Blank cursor theme: a valid 1x1 fully transparent XCursor file.
blank_cursor_theme "$T/cursors"
cur=$T/cursors/default/cursors/default
u32s() { od -An -tu4 -v --endian=little "$cur" | xargs; }
check "cursor file size" "$(wc -c <"$cur")" "68"
check "cursor magic" "$(head -c4 "$cur")" "Xcur"
# header 16, version, 1 toc | image type, size 24, offset 28 | chunk 36, type, 24, v1, 1x1, hot 0,0, delay 0 | pixel 0
check "cursor fields" "$(u32s | cut -d' ' -f2-)" "16 65536 1 4294770690 24 28 36 4294770690 24 1 1 1 0 0 0 0"
check "cursor left_ptr link" "$(readlink "$T/cursors/default/cursors/left_ptr")" "default"

if ((fails)); then
  echo "$fails failed"
  exit 1
fi
echo "all install.sh tests passed"
