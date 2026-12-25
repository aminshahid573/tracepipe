.DEFAULT_GOAL := help

BIN     ?= tracepipe
VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: help build fmt vet test race check release clean

help: ## Show available targets
	@printf "Usage: make <target>\n\nTargets:\n"
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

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

clean: ## Remove built binaries
	rm -f $(BIN)
