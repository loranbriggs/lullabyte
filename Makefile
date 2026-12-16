# Lullabyte build and deploy.
#
#   make test                                    vet + unit tests
#   make e2e                                     UI in headless Chromium against real services
#   make build                                   binary for this machine (build/lullabyte)
#   make deploy ROLE=camera HOST=lullabyte-camera.local [VIDEO=...] [AUDIO=...] [MIC_VOLUME=75] [LEDS=off]
#   make deploy ROLE=monitor HOST=lullabyte-monitor.local [CAMERA_HOST=...] [EXPECT_AUDIO=no] [ROTATE=180] [MIXER_CARD=...]
#   make redeploy-ro ROLE=... HOST=user@host [deploy options]
#                                                read-only mode off, reboot, deploy, read-only on, reboot
#   make dev-camera / make dev-monitor           run both roles on this machine (see README);
#                                                the alarm is silent unless ALARM_DEVICE=default
#   make android                                 Android app: unit tests, lint, debug APK
#   make android-install [DEVICE=<adb serial>]   build and install it on a connected device

GO ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.local/go/bin/go)
VERSION ?= $(shell date +%Y%m%d-%H%M%S)
LDFLAGS := -s -w -X main.version=$(VERSION)
MEDIAMTX_VERSION := $(shell cat deploy/MEDIAMTX_VERSION)
CACHE := .cache
MEDIAMTX_ARM64 := $(CACHE)/mediamtx-$(MEDIAMTX_VERSION)-linux-arm64/mediamtx
MEDIAMTX_HOST := $(CACHE)/mediamtx-$(MEDIAMTX_VERSION)-linux-amd64/mediamtx
STAGE := build/stage-$(ROLE)
REMOTE_DIR := /tmp/lullabyte-deploy
export ANDROID_HOME ?= $(HOME)/Android/Sdk
ADB := $(ANDROID_HOME)/platform-tools/adb
APK := android/app/build/outputs/apk/debug/app-debug.apk

.PHONY: build arm64 test e2e deploy redeploy-ro dev-camera dev-monitor android android-install clean

# $(call wait_root,ext4|overlay): wait until HOST is back up with its root on that filesystem.
define wait_root
	@echo "Waiting for $(HOST) to come back with root on $(1)..."; \
	sleep 20; i=0; \
	until [ "$$(ssh -o BatchMode=yes -o ConnectTimeout=5 $(HOST) findmnt -n -o FSTYPE / 2>/dev/null)" = $(1) ]; do \
	  i=$$((i+1)); [ $$i -lt 60 ] || { echo "$(HOST) did not come back with root on $(1) within 5 minutes"; exit 1; }; \
	  sleep 5; \
	done
endef

build:
	$(GO) build -ldflags '$(LDFLAGS)' -o build/lullabyte ./cmd/lullabyte

arm64:
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -ldflags '$(LDFLAGS)' -o build/lullabyte-linux-arm64 ./cmd/lullabyte

test:
	$(GO) vet ./...
	$(GO) test -race ./...
	@if command -v node >/dev/null; then node web/app_test.mjs; else echo "node not found: skipping web/app_test.mjs"; fi
	bash -n deploy/install.sh deploy/kiosk.sh
	bash deploy/install_test.sh

e2e: build $(MEDIAMTX_HOST)
	node web/e2e_test.mjs

# Download and verify a MediaMTX release (arch in the target name).
$(CACHE)/mediamtx-$(MEDIAMTX_VERSION)-linux-%/mediamtx:
	mkdir -p $(@D)
	cd $(@D) && \
	  curl -fsSLO https://github.com/bluenviron/mediamtx/releases/download/$(MEDIAMTX_VERSION)/mediamtx_$(MEDIAMTX_VERSION)_linux_$*.tar.gz && \
	  curl -fsSLO https://github.com/bluenviron/mediamtx/releases/download/$(MEDIAMTX_VERSION)/checksums.sha256 && \
	  grep "mediamtx_$(MEDIAMTX_VERSION)_linux_$*.tar.gz" checksums.sha256 | sed 's/ \*/  /' | sha256sum -c - && \
	  tar xzf mediamtx_$(MEDIAMTX_VERSION)_linux_$*.tar.gz mediamtx && \
	  rm -f mediamtx_*.tar.gz checksums.sha256

deploy: arm64 $(if $(filter camera,$(ROLE)),$(MEDIAMTX_ARM64))
	@case "$(ROLE)" in camera|monitor) ;; *) echo "usage: make deploy ROLE=camera|monitor HOST=<host> [VIDEO=...] [AUDIO=...]"; exit 2;; esac
	@test -n "$(HOST)" || { echo "HOST is required, e.g. HOST=lullabyte-camera.local"; exit 2; }
	@arch=$$(ssh $(HOST) uname -m) && test "$$arch" = aarch64 || { echo "$(HOST) is '$$arch', expected aarch64 (64-bit Raspberry Pi OS)"; exit 1; }
	rm -rf $(STAGE) && mkdir -p $(STAGE)
	cp -r deploy/install.sh deploy/kiosk.sh deploy/lullabyte.env deploy/mediamtx.yml deploy/system deploy/systemd $(STAGE)/
	cp build/lullabyte-linux-arm64 $(STAGE)/lullabyte
	$(if $(filter camera,$(ROLE)),cp $(MEDIAMTX_ARM64) $(STAGE)/mediamtx)
	ssh $(HOST) 'rm -rf $(REMOTE_DIR) && mkdir -p $(REMOTE_DIR)'
	scp -rq $(STAGE)/. $(HOST):$(REMOTE_DIR)/
	ssh -t $(HOST) "sudo env VIDEO='$(VIDEO)' AUDIO='$(AUDIO)' CAMERA_HOST='$(CAMERA_HOST)' EXPECT_AUDIO='$(EXPECT_AUDIO)' ROTATE='$(ROTATE)' MIC_VOLUME='$(MIC_VOLUME)' MIXER_CARD='$(MIXER_CARD)' LEDS='$(LEDS)' bash $(REMOTE_DIR)/install.sh $(ROLE)"

# Update a Pi that is in read-only mode: turn the overlay off, reboot, deploy,
# turn it back on, reboot. sudo on the Pi may ask for a password (twice).
# If the deploy fails the Pi is left writable, so you can fix and rerun.
redeploy-ro:
	@case "$(ROLE)" in camera|monitor) ;; *) echo "usage: make redeploy-ro ROLE=camera|monitor HOST=<user@host> [deploy options]"; exit 2;; esac
	@test -n "$(HOST)" || { echo "HOST is required, e.g. HOST=lullabyte@lullabyte-monitor.local"; exit 2; }
	@if [ "$$(ssh $(HOST) findmnt -n -o FSTYPE /)" = overlay ]; then \
	  echo "Turning read-only mode off on $(HOST) and rebooting"; \
	  ssh -t $(HOST) 'sudo raspi-config nonint do_overlayfs 1 && ! grep -q overlayroot= /boot/firmware/cmdline.txt && sudo systemctl reboot --no-block' \
	    || { echo "Could not turn read-only mode off"; exit 1; }; \
	else \
	  echo "$(HOST) is already writable"; \
	fi
	$(call wait_root,ext4)
	$(MAKE) --no-print-directory deploy
	@echo "Turning read-only mode on on $(HOST) and rebooting"
	@ssh -t $(HOST) 'sudo raspi-config nonint do_overlayfs 0 && grep -q overlayroot= /boot/firmware/cmdline.txt && sudo systemctl reboot --no-block' \
	  || { echo "Could not turn read-only mode on: $(HOST) is still writable"; exit 1; }
	$(call wait_root,overlay)
	@echo "$(HOST) is updated and back in read-only mode"

# Laptop development: a test-pattern camera publishing to a local MediaMTX,
# and a monitor pointed at it. Open http://127.0.0.1:18080 in Chrome.
dev-camera: build $(MEDIAMTX_HOST)
	@echo "MediaMTX + test-pattern camera. Ctrl-C to stop."
	cd $(CACHE) && ( $(abspath $(MEDIAMTX_HOST)) $(abspath deploy/mediamtx.yml) & \
	  trap 'kill %1' EXIT; sleep 1; \
	  LULLABYTE_CONFIG=/dev/null LULLABYTE_VIDEO_DEVICE=testsrc LULLABYTE_AUDIO_DEVICE=sine \
	  LULLABYTE_VIDEO_ENCODER=libx264 $(abspath build/lullabyte) camera )

dev-monitor: build
	@echo "Open http://127.0.0.1:18080 in Chrome. Ctrl-C to stop."
	LULLABYTE_CONFIG=/dev/null LULLABYTE_LISTEN=127.0.0.1:18080 LULLABYTE_CAMERA_HOST=127.0.0.1 \
	  LULLABYTE_ALARM_DEVICE=$${ALARM_DEVICE:-null} ./build/lullabyte monitor

android:
	cd android && ./gradlew --console=plain testDebugUnitTest lintDebug assembleDebug

android-install:
	cd android && ./gradlew --console=plain assembleDebug
	$(ADB) $(if $(DEVICE),-s $(DEVICE)) install -r $(APK)

clean:
	rm -rf build
