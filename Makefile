# TracePipe build and verification targets.
#
# Release builds disable cgo (CGO_ENABLED=0) with -trimpath and stripped
# symbols (-s -w) across linux, darwin, and windows (amd64 and arm64).
# See docs/release.md for build verification and Windows TTY notes.

.DEFAULT_GOAL := help

BIN     ?= tracepipe
DIST    ?= dist
VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)
TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: help build fmt vet test race check release release-all clean

help: ## Show available targets
	@printf "Usage: make <target>\n\nTargets:\n"
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the tracepipe binary
	go build -o $(BIN) ./cmd/tracepipe

fmt: ## Check gofmt formatting (fails if any file needs formatting)
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		printf "Files not formatted with gofmt:\n%s\n" "$$unformatted"; \
		exit 1; \
	fi

vet: ## Run go vet on all packages
	go vet ./...

test: ## Run unit and model tests
	go test ./...

race: ## Run all tests with the race detector
	go test -race ./...

check: fmt vet race build ## Run all required verification checks

release: ## Build a static release binary (CGO_ENABLED=0)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/tracepipe

release-all: ## Cross-compile all 6 release targets (CGO_ENABLED=0) into dist/
	@mkdir -p $(DIST)
	@set -e; \
	for target in $(TARGETS); do \
		os="$${target%/*}"; \
		arch="$${target#*/}"; \
		ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		out="$(DIST)/$(BIN)-$$os-$$arch$$ext"; \
		printf "building %s\n" "$$out"; \
		CGO_ENABLED=0 GOOS="$$os" GOARCH="$$arch" go build -trimpath -ldflags "$(LDFLAGS)" -o "$$out" ./cmd/tracepipe; \
	done

clean: ## Remove built binary and dist/
	rm -rf $(BIN) $(DIST)
