# GoBitMule · P0 build entrypoints (docs/13-构建发布与运维.md §3)
# All transport builds MUST keep CGO_ENABLED=0 (ADR-0001 / NFR-PORT-01).
SHELL := /bin/bash
GO ?= go
PYTHON ?= python3
NPM ?= npm
NPM_REGISTRY ?= https://registry.npmjs.org
GOPROXY ?= https://proxy.golang.org,direct
export CGO_ENABLED := 0
export GOPROXY
# go.mod pins Go 1.27.4: language floor is 1.27 (composite literals set promoted
# fields of embedded structs, which 1.26 rejects), patch floor is 1.27.4
# (security fixes GO-2026-6809, GO-2026-6859). GOTOOLCHAIN=auto must be
# able to verify/download the toolchain module; a global `GOSUMDB=off` breaks
# that with "checksum database disabled". CI uses the same default sumdb.
export GOSUMDB ?= sum.golang.org

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo v0.1.0)
BUILD_ID ?= $(shell date -u +%Y%m%dT%H%M%SZ)
LDFLAGS := -s -w -X github.com/asdfgh129/gobitmule/internal/version.Version=$(VERSION) \
           -X github.com/asdfgh129/gobitmule/internal/version.BuildID=$(BUILD_ID)
DIST := dist

PLATFORMS := \
	darwin/amd64 darwin/arm64 \
	linux/amd64 linux/arm64 \
	windows/amd64 windows/arm64

.PHONY: all gen lint lint-arch test build docs web web-check sbom licenses cover vuln bench perf perf-lab bench-perf bench-ffmpeg peer-matrix rollback-drill gates interop interop-external interop-gate l4-preflight l4-preflight-check l4-run l4-audit sign package release check clean fmt vet

all: lint test build docs

gen:
	$(GO) generate ./...

fmt:
	@test -z "$$(gofmt -l ./cmd ./internal)" || { echo "gofmt needed on:"; gofmt -l ./cmd ./internal; exit 1; }

vet:
	$(GO) vet ./...

# Static architecture guards required by docs/15 §2 and docs/13 §4.
lint-arch:
	$(PYTHON) tools/check_arch.py

lint: fmt vet lint-arch
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else \
	  echo "  [skip] golangci-lint not installed; gofmt/go vet/arch checks passed"; fi

test:
	$(GO) test ./... -count=1

# Six-platform CGO_ENABLED=0 matrix (NFR-PORT-01 / P0 acceptance).
build:
	@mkdir -p $(DIST)
	@set -e; for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; ext=""; if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
	  echo "  build $$os/$$arch"; \
	  GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" \
	    -o $(DIST)/udd-$$os-$$arch$$ext ./cmd/udd; \
	  GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" \
	    -o $(DIST)/udctl-$$os-$$arch$$ext ./cmd/udctl; \
	done
	@echo "  CGO_ENABLED=0 six-platform build OK"

docs:
	$(PYTHON) tools/build_docs.py

# Web console: Vue 3 + TS sources in web/, single-file bundle embedded by the
# Go daemon at internal/api/ui/index.html. Build before `make build` so the
# six-platform binaries embed the current UI.
web:
	$(NPM) ci --prefix web --registry $(NPM_REGISTRY) --no-audit --no-fund
	$(NPM) run build --prefix web

# CI guard: the committed bundle must equal a fresh build (same policy as
# `build_docs.py --check` for the documentation portal).
web-check:
	@git diff --exit-code -- internal/api/ui/index.html || { \
	  echo "embedded UI is stale: run 'make web' and commit the bundle"; exit 1; }

# P0 milestone review gates (docs/12 §8, docs/14 §8). All evidence lands in
# dist/ and is gitignored; results are summarised in dist/GATES.md.
cover:
	$(PYTHON) tools/gates.py cover

sbom:
	$(PYTHON) tools/gates.py sbom

licenses:
	$(PYTHON) tools/gates.py licenses

vuln:
	$(PYTHON) tools/gates.py vuln

bench:
	$(PYTHON) tools/gates.py bench

# 1 GiB loopback reference measurement over the real HTTP Range Transport.
# This is NOT NFR-PERF-01; dist/perf.json always records nfr_perf_01.met=false.
# CI does not run this target.
perf:
	$(GO) run ./cmd/udperf --out $(DIST)/perf.json

# Two-host NFR-PERF-01 lab run (docs/12 §5, ADR-0022). Start the peer first:
#   udperf --serve --listen <peer-ip>:18080
# then point PERF_LAB_URL at http://<peer-ip>:18080/perf.bin. Only this mode
# can set nfr_perf_01.met=true; CI never runs it.
PERF_LAB_URL ?=
PERF_LAB_MIN_MB_S ?= 10

perf-lab:
	@test -n "$(PERF_LAB_URL)" || { echo "perf-lab: set PERF_LAB_URL=http://<peer-ip>:18080/perf.bin"; exit 2; }
	$(GO) run ./cmd/udperf --url $(PERF_LAB_URL) --bytes 1073741824 --connections 4 --min-mb-s $(PERF_LAB_MIN_MB_S) --require-met --out $(DIST)/perf_lab.json

rollback-drill:
	$(PYTHON) tools/gates.py rollback

# docs/12 §5 single-host benchmarks: 1000-task resident memory, startup with
# restore, and create->first-byte P99. Drives the REAL daemon binary over the
# REAL REST API; CI never runs it (a full run soaks for BENCH_SOAK).
#   go build -o udd ./cmd/udd && make bench-perf
BENCH_UDD ?= ./udd
BENCH_TASKS ?= 1000
BENCH_SOAK ?= 2h

bench-perf:
	$(GO) run ./cmd/udbench --udd $(BENCH_UDD) --tasks $(BENCH_TASKS) --soak $(BENCH_SOAK) --out $(DIST)/bench.json

# P2 ffmpeg exec + hash/transcode coexistence benchmark (docs/12 §5). Needs a
# real local ffmpeg binary; NOT wired into CI and never substitutes L4/NFR-PERF-01.
FFMPEG_BIN ?= ffmpeg
FFMPEG_SAMPLES ?= 20
FFMPEG_HASH_MB ?= 128

bench-ffmpeg:
	$(GO) run ./cmd/udffmpegbench --ffmpeg $(FFMPEG_BIN) --samples $(FFMPEG_SAMPLES) --hash-mb $(FFMPEG_HASH_MB) --out $(DIST)/ffmpeg_bench.json

# Supplementary third-client bidirectional matrix (BT-03 supplementary
# evidence, NOT the L4 release gate). Needs the isolated lab: host A plus the
# peer host running transmission-daemon 3.00. CI never runs it.
PEER_MATRIX_CLIENT ?= transmission

peer-matrix:
	$(GO) run ./cmd/udinteropx --peer-matrix $(PEER_MATRIX_CLIENT) --peer-matrix-out $(DIST)/peer_matrix.json

gates:
	$(PYTHON) tools/gates.py all
	@echo "  see dist/GATES.md and dist/gates.json"

# CI gate: any WARN (coverage below threshold, missing vuln scanner) is a failure.
gates-strict:
	$(PYTHON) tools/gates.py all --strict
	@echo "  see dist/GATES.md and dist/gates.json"

# WBS 11 interoperability suite v1. `make interop` runs the automatable
# loopback cases and writes dist/interop.json + dist/INTEROP.md. It does NOT
# claim the L4 release gate is met: SKIPPED external cases are reported as such.
interop:
	$(GO) run ./cmd/udinterop --out $(DIST)

# Optional real third-party client harness (BX-01..BX-06). Requires locally
# installed aria2-next and/or the python-libtorrent binding; set
# UD_ARIA2_NEXT, UD_LIBTORRENT_PYTHONPATH, UD_LIBTORRENT_SEEDER /
# UD_LIBTORRENT_LEECHER as needed. BX-01..BX-04 cover "third-party seeds ->
# ud downloads"; BX-05 / BX-06 cover the ADR-0021 path A direction "ud seeds
# -> third-party downloads". All six are one-way loopback SUPPLEMENTARY
# evidence, never L4 PASS results. Missing engines emit explicit SKIPPED /
# UNSUPPORTED records. CI never runs this target; run `make interop`
# afterwards to merge dist/interop_external.json.
interop-external:
	$(GO) run ./cmd/udinteropx

# Release gate: exits non-zero unless BT-01..BT-14 are all PASS. Never wire
# this into CI until a lab with real clients / packet capture / gigabit LAN
# exists; running it here must fail loudly rather than pretend to pass.
interop-gate:
	$(GO) run ./cmd/udinterop --out $(DIST) --release-gate-only

# WBS 11 L4 lab preparation (docs/12 §3.1.3). These targets are inventory /
# wiring only: they NEVER execute the L4 matrix and never flip the release
# gate. The shipped example config is a STUB whose verdict can only be
# SKIPPED, so `make l4-preflight-check` and `make l4-run` must fail on a stock
# checkout. CI runs neither target.
L4_CONFIG ?= tools/l4_external_config.example.json
L4_OUT ?= $(DIST)/l4_lab

l4-preflight:
	$(GO) run ./cmd/udl4preflight --out $(DIST)/l4_preflight.json --md $(DIST)/L4_PREFLIGHT.md --config $(L4_CONFIG)

l4-preflight-check:
	$(GO) run ./cmd/udl4preflight --out $(DIST)/l4_preflight.json --md $(DIST)/L4_PREFLIGHT.md --config $(L4_CONFIG) --require-ready

# Only run this inside an isolated lab with real harness commands. With the
# stub config it MUST exit non-zero (0/14 PASS). Real DHT/magnet and tracker
# failover cases can exceed the 90s loopback default, so the lab timeout is
# explicit and overridable.
L4_CASE_TIMEOUT ?= 480s

l4-run:
	$(GO) run ./cmd/udinterop --out $(L4_OUT) --require-external --external-config $(L4_CONFIG) --release-gate-only --case-timeout $(L4_CASE_TIMEOUT)

# Independent integrity audit of an ALREADY-PRODUCED evidence bundle. This is
# NOT an L4 run, NOT a release gate and NOT wired into CI. A zero exit status
# means only "internally consistent"; a consistent bundle can still report
# release_gate_met=false. Use --require-gate-met via L4_AUDIT_FLAGS for an
# additional gate check, but make interop-gate remains the authoritative gate.
L4_EVIDENCE ?= $(L4_OUT)/interop.json
L4_AUDIT_FLAGS ?=

l4-audit:
	$(GO) run ./cmd/udl4audit --in $(L4_EVIDENCE) --out $(DIST)/l4_audit.json --md $(DIST)/L4_AUDIT.md $(L4_AUDIT_FLAGS)

sign package release:
	@echo "  [P0] '$@' is a release-stage target (docs/13 §3)"; exit 0

check: lint test docs

clean:
	rm -rf $(DIST)
