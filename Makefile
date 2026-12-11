# SPDX-License-Identifier: Apache-2.0
#
# Spoon build automation.
#
# The CLI is a cgo-free static binary per platform (IMPLEMENTATION_PLAN §6 R2),
# so cross-compilation lives here (see docs/RELEASING.md).

MODULE      := github.com/hordruma/spoon
CLI_PKG     := ./cmd/spoon
EVAL_PKG    := ./cmd/spoon-eval
LDFLAG_VAR  := $(MODULE)/internal/ui/cli.version

# VERSION resolves from git tags, overridable: `make build VERSION=v1.2.3`.
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.0.0-dev)
LDFLAGS     := -s -w -X $(LDFLAG_VAR)=$(VERSION)

DIST        ?= dist
GOBIN_DIR   ?= bin

.DEFAULT_GOAL := build

.PHONY: all build build-cli build-eval install run \
        test vet fmt fmt-check tidy-check \
        eval eval-offline license-gate check \
        release clean help

## all: fmt-check, vet, test, and build the local binaries.
all: check build

## build: build the CLI and eval binaries for the host platform into bin/.
build: build-cli build-eval

build-cli:
	@mkdir -p $(GOBIN_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(GOBIN_DIR)/spoon $(CLI_PKG)

build-eval:
	@mkdir -p $(GOBIN_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(GOBIN_DIR)/spoon-eval $(EVAL_PKG)

## install: go install the CLI with the version stamped in.
install:
	CGO_ENABLED=0 go install -trimpath -ldflags "$(LDFLAGS)" $(CLI_PKG)

## run: build and run the CLI (pass args via ARGS="run ...").
run: build-cli
	$(GOBIN_DIR)/spoon $(ARGS)

## test: run the full test suite.
test:
	go test ./...

## vet: run go vet across the module.
vet:
	go vet ./...

## fmt: format all Go files in place.
fmt:
	gofmt -w .

## tidy-check: fail if go.mod/go.sum are not tidy.
tidy-check:
	go mod tidy
	git diff --exit-code go.mod go.sum

## fmt-check: fail if any Go file is not gofmt-clean.
fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "The following files are not gofmt-formatted:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi; \
	echo "gofmt: clean"

## eval: run the offline evaluation harness (deterministic, no network/API key).
eval eval-offline: build-eval
	$(GOBIN_DIR)/spoon-eval

## license-gate: block GPL/copyleft dependency ingress.
license-gate:
	./scripts/license-gate.sh

## check: the CI gate — format, vet, test, license, and offline eval.
check: fmt-check vet test license-gate eval

## release: cross-compile the CGO-free CLI for all platforms into dist/.
release:
	VERSION=$(VERSION) DIST=$(DIST) ./scripts/build-release.sh

## clean: remove build outputs.
clean:
	rm -rf $(GOBIN_DIR) $(DIST)

## help: list documented targets.
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## /  /'
