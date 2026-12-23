# Makefile for go-mcp-template.
#
# Works on Linux, macOS, and Windows (Git Bash / WSL / MSYS2). On plain
# PowerShell, run the underlying `go` commands directly — see the README.

PKG     := .
BINARY  := $(shell go list -m | sed -E 's#(/v[0-9]+)?$$##; s#.*/##')
BIN_DIR := bin

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

ifeq ($(OS),Windows_NT)
	EXT := .exe
else
	EXT :=
endif

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-12s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build the binary into bin/
	@mkdir -p $(BIN_DIR)
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/$(BINARY)$(EXT) $(PKG)

.PHONY: run
run: ## Run the MCP server (pass ARGS="..." for flags)
	go run $(PKG) $(ARGS)

.PHONY: install
install: ## Install the binary into $GOPATH/bin
	go install -trimpath -ldflags '$(LDFLAGS)' $(PKG)

.PHONY: test
test: ## Run tests with race detector
	go test -race -count=1 ./...

.PHONY: cover
cover: ## Run tests and generate an HTML coverage report
	go test -race -coverprofile=coverage.txt -covermode=atomic ./...
	go tool cover -html=coverage.txt -o coverage.html
	@echo "wrote coverage.html"

.PHONY: lint
lint: ## Run golangci-lint (install: https://golangci-lint.run/welcome/install/)
	golangci-lint run ./...

.PHONY: fmt
fmt: ## Format the code
	go fmt ./...

.PHONY: vet
vet: ## Run go vet
	go vet ./...

.PHONY: tidy
tidy: ## Tidy and verify go.mod / go.sum
	go mod tidy
	go mod verify

.PHONY: check
check: fmt vet test ## Format, vet, and test — run this before pushing

.PHONY: docker
docker: ## Build the container image locally
	docker build --build-arg VERSION=$(VERSION) -t $(BINARY):$(VERSION) .

.PHONY: clean
clean: ## Remove build and coverage artifacts
	rm -rf $(BIN_DIR) dist coverage.txt coverage.html
