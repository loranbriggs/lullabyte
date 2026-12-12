#!/bin/bash
# Started by lullabyte-kiosk.service inside cage. Waits for the local UI server,
# then runs Chromium full screen. systemd restarts it if Chromium exits.
set -u

URL="http://127.0.0.1:8080/?kiosk=1"

# Chromium shows an error page (and never retries) if the server isn't up yet.
for _ in $(seq 1 120); do
  (exec 3<>/dev/tcp/127.0.0.1/8080) 2>/dev/null && break
  sleep 1
done

BROWSER=$(command -v chromium || command -v chromium-browser)
# Profile on tmpfs: nothing is written to the SD card or the RAM overlay.
PROFILE="${XDG_RUNTIME_DIR:-/tmp}/lullabyte-chromium"
rm -rf "$PROFILE"

exec "$BROWSER" \
  --kiosk "$URL" \
  --ozone-platform=wayland \
  --autoplay-policy=no-user-gesture-required \
  --incognito \
  --user-data-dir="$PROFILE" \
  --disk-cache-size=1048576 \
  --noerrdialogs \
  --disable-infobars \
  --no-first-run \
  --password-store=basic \
  --disable-session-crashed-bubble \
  --disable-component-update \
  --check-for-update-interval=31536000 \
  --overscroll-history-navigation=0 \
  --disable-pinch \
  --disable-features=Translate,MediaRouter,WebRtcHideLocalIpsWithMdns
