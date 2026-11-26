# manual-manager (module manual-manager, package main) make targets.
# `make help` lists them.
#
# Structure follows the approved reference (makeMKV): the gate targets
# mirror the documented gates (verify, lint, vulncheck, test - in that
# order, the same order scripts/release.sh runs them and the order
# `make help` prints them), the lint/vuln tools are resolved explicitly
# with install hints, and the release/publish scripts are thin
# pass-through wrappers.

# Public GitHub remote for scripts/release.sh and scripts/publish.sh.
# Exported so `make release` / `make publish` need no extra environment.
export GITHUB_URL = https://github.com/Clydesolve-Limited/manual-manager

# Gate-tool resolution. The reference resolves only $(go env GOPATH)/bin;
# on this machine staticcheck and golangci-lint also live (as symlinks)
# in ~/.local/bin while govulncheck lives in the Go bin directory, so
# search, IN ORDER: $(go env GOPATH)/bin -> $(HOME)/.local/bin -> PATH.
# firstword picks the earliest match; empty means "not found" and the
# gate target prints the install hint instead of "command not found".
GOPATH_BIN := $(shell go env GOPATH)/bin
LOCAL_BIN := $(HOME)/.local/bin
STATICCHECK := $(firstword $(wildcard $(GOPATH_BIN)/staticcheck $(LOCAL_BIN)/staticcheck) $(shell command -v staticcheck 2>/dev/null))
GOLANGCI_LINT := $(firstword $(wildcard $(GOPATH_BIN)/golangci-lint $(LOCAL_BIN)/golangci-lint) $(shell command -v golangci-lint 2>/dev/null))
GOVULNCHECK := $(firstword $(wildcard $(GOPATH_BIN)/govulncheck $(LOCAL_BIN)/govulncheck) $(shell command -v govulncheck 2>/dev/null))

# docker image coordinates. VERSION defaults to "dev": an unstamped
# build reports `manual-manager dev` from -version. Override per run
# (`make image VERSION=0.1.0`); scripts/release.sh passes
# --build-arg VERSION itself when it proves a release image.
PROJECT = manual-manager
VERSION ?= dev
APP_IMAGE = $(PROJECT):$(VERSION)
# GHCR is this product's release artifact (there is no dist/ payload).
GHCR_IMAGE = ghcr.io/clydesolve-limited/manual-manager

.PHONY: build image push run stop dev clean clean-volumes backup logs verify lint vulncheck test release publish help

# build: the existing local/compose image build. --no-cache kept
# deliberately - it is the current behaviour of this target.
build:
	docker build --no-cache --tag $(APP_IMAGE) --file ./Dockerfile .

# image: the versioned build (VERSION baked in via ldflags -X
# main.version). Same Dockerfile as `build`, plus the build arg.
image:
	docker build --build-arg VERSION=$(VERSION) --tag $(APP_IMAGE) --file ./Dockerfile .

# push: tag the versioned image and push it to GHCR. Fails loudly with
# login guidance when docker is not logged in to ghcr.io or the token
# lacks write:packages - a silent no-permission push must never look
# like success.
push: image
	docker tag $(APP_IMAGE) $(GHCR_IMAGE):$(VERSION)
	@docker push $(GHCR_IMAGE):$(VERSION) || { \
		echo "error: docker push $(GHCR_IMAGE):$(VERSION) failed." >&2; \
		echo "GHCR push needs an explicit login with write:packages scope:" >&2; \
		echo "  echo <token> | docker login ghcr.io -u <github-user> --password-stdin" >&2; \
		echo "and the token must be allowed to write to $(GHCR_IMAGE)." >&2; \
		exit 1; }

# run builds the image then brings the compose stack up (unchanged).
run: build
	docker compose up -d

stop:
	docker compose down

dev:
	go run .

clean:
	docker compose down
	rm -f $(PROJECT)
	rm -f manuals.db manuals.db-wal manuals.db-shm

clean-volumes:
	@echo "WARNING: deletes ALL manuals and uploads. Ctrl-C within 5s to abort." && sleep 5
	docker compose down -v

backup:
	docker compose stop
	mkdir -p backups
	docker compose cp app:/app/data ./backups/data-$(shell date +%Y%m%d-%H%M%S)
	docker compose cp app:/app/uploads ./backups/uploads-$(shell date +%Y%m%d-%H%M%S)
	docker compose start

logs:
	docker compose logs -f

# verify is the fast static gate: compile (to a throwaway path - never
# overwriting the repo-root `manual-manager` binary), vet, a formatting
# check that must print nothing, and the module-integrity check.
verify:
	go build -o /dev/null ./...
	go vet ./...
	@unformatted="$$(gofmt -l .)"; \
		if [ -n "$$unformatted" ]; then \
			echo "gofmt needed on:" >&2; echo "$$unformatted" >&2; exit 1; \
		fi
	go mod verify

# lint runs the two linters, resolved in the documented order
# (GOPATH/bin -> ~/.local/bin -> PATH) with install hints when a tool
# is missing. Findings are reported, never silenced: see .golangci.yml
# for the one documented exclusion (errcheck in _test.go).
lint:
	@test -n "$(STATICCHECK)" || { \
		echo "staticcheck not found (searched: $(GOPATH_BIN), $(LOCAL_BIN), PATH); install it with:" >&2; \
		echo "  go install honnef.co/go/tools/cmd/staticcheck@latest" >&2; exit 1; }
	@test -n "$(GOLANGCI_LINT)" || { \
		echo "golangci-lint not found (searched: $(GOPATH_BIN), $(LOCAL_BIN), PATH); install it with:" >&2; \
		echo "  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest" >&2; exit 1; }
	@echo "staticcheck   : $(STATICCHECK)"
	@echo "golangci-lint : $(GOLANGCI_LINT)"
	"$(STATICCHECK)" ./...
	"$(GOLANGCI_LINT)" run

# vulncheck runs govulncheck with the same three-way resolution.
vulncheck:
	@test -n "$(GOVULNCHECK)" || { \
		echo "govulncheck not found (searched: $(GOPATH_BIN), $(LOCAL_BIN), PATH); install it with:" >&2; \
		echo "  go install golang.org/x/vuln/cmd/govulncheck@latest" >&2; exit 1; }
	@echo "govulncheck   : $(GOVULNCHECK)"
	"$(GOVULNCHECK)" ./...

# test is the single-tier suite: no build-tag tiers exist in this
# project, so -race is always on and the count is pinned (-count=1)
# so a cached result can never satisfy the gate.
test:
	go test ./... -count=1 -race

# release/publish are pass-through wrappers to the distribution
# scripts. Arguments pass through RELEASE_ARGS / PUBLISH_FLAGS, e.g.
# `make release RELEASE_ARGS="0.1.0 --dry-run"` or
# `make publish PUBLISH_FLAGS="--dry-run"`.
release:
	@test -x ./scripts/release.sh || { echo "scripts/release.sh missing or not executable" >&2; exit 1; }
	./scripts/release.sh $(RELEASE_ARGS)

publish:
	@test -x ./scripts/publish.sh || { echo "scripts/publish.sh missing or not executable" >&2; exit 1; }
	./scripts/publish.sh $(PUBLISH_FLAGS)

# help lists every target; the four gates appear in release.sh's
# GATES order (verify, lint, vulncheck, test) - keep the two in sync.
help:
	@echo "manual-manager make targets:"
	@echo "  verify       go build (-o /dev/null) + go vet + gofmt check + go mod verify"
	@echo "  lint         staticcheck ./... + golangci-lint run (GOPATH/bin -> ~/.local/bin -> PATH)"
	@echo "  vulncheck    govulncheck ./... (same resolution order)"
	@echo "  test         go test ./... -count=1 -race"
	@echo "  build        docker build --no-cache (tags $(APP_IMAGE))"
	@echo "  image        docker build --build-arg VERSION=$(VERSION) (tags $(APP_IMAGE))"
	@echo "  push         docker tag + push to $(GHCR_IMAGE):$(VERSION) (needs docker login ghcr.io)"
	@echo "  run          docker compose up -d (builds first)"
	@echo "  stop         docker compose down"
	@echo "  dev          go run ."
	@echo "  clean        compose down + remove local binary and db files"
	@echo "  clean-volumes  compose down -v (DESTRUCTIVE: deletes manuals and uploads)"
	@echo "  backup       copy app data/uploads to ./backups"
	@echo "  logs         docker compose logs -f"
	@echo "  release      scripts/release.sh (RELEASE_ARGS=\"X.Y.Z [--dry-run]\")"
	@echo "  publish      scripts/publish.sh (PUBLISH_FLAGS=\"--dry-run\")"
	@echo "  help         this list"
