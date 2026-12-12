# Lullabyte build and deploy.
#
#   make test                                    vet + unit tests
#   make e2e                                     UI in headless Chromium against real services
#   make build                                   binary for this machine (build/lullabyte)
#   make deploy ROLE=camera HOST=lullabyte-cam.local [VIDEO=...] [AUDIO=...]
#   make deploy ROLE=monitor HOST=lullabyte-monitor.local [CAMERA_HOST=...] [EXPECT_AUDIO=no] [ROTATE=180]
#   make dev-camera / make dev-monitor           run both roles on this machine (see README);
#                                                the alarm is silent unless ALARM_DEVICE=default

GO ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.local/go/bin/go)
VERSION ?= $(shell date +%Y%m%d-%H%M%S)
LDFLAGS := -s -w -X main.version=$(VERSION)
MEDIAMTX_VERSION := $(shell cat deploy/MEDIAMTX_VERSION)
CACHE := .cache
MEDIAMTX_ARM64 := $(CACHE)/mediamtx-$(MEDIAMTX_VERSION)-linux-arm64/mediamtx
MEDIAMTX_HOST := $(CACHE)/mediamtx-$(MEDIAMTX_VERSION)-linux-amd64/mediamtx
STAGE := build/stage-$(ROLE)
REMOTE_DIR := /tmp/lullabyte-deploy

.PHONY: build arm64 test e2e deploy dev-camera dev-monitor clean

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
	@test -n "$(HOST)" || { echo "HOST is required, e.g. HOST=lullabyte-cam.local"; exit 2; }
	@arch=$$(ssh $(HOST) uname -m) && test "$$arch" = aarch64 || { echo "$(HOST) is '$$arch', expected aarch64 (64-bit Raspberry Pi OS)"; exit 1; }
	rm -rf $(STAGE) && mkdir -p $(STAGE)
	cp -r deploy/install.sh deploy/kiosk.sh deploy/lullabyte.env deploy/mediamtx.yml deploy/system deploy/systemd $(STAGE)/
	cp build/lullabyte-linux-arm64 $(STAGE)/lullabyte
	$(if $(filter camera,$(ROLE)),cp $(MEDIAMTX_ARM64) $(STAGE)/mediamtx)
	ssh $(HOST) 'rm -rf $(REMOTE_DIR) && mkdir -p $(REMOTE_DIR)'
	scp -rq $(STAGE)/. $(HOST):$(REMOTE_DIR)/
	ssh -t $(HOST) "sudo env VIDEO='$(VIDEO)' AUDIO='$(AUDIO)' CAMERA_HOST='$(CAMERA_HOST)' EXPECT_AUDIO='$(EXPECT_AUDIO)' ROTATE='$(ROTATE)' bash $(REMOTE_DIR)/install.sh $(ROLE)"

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

clean:
	rm -rf build
