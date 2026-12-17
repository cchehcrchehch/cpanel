GO ?= go
BINARY ?= cpanel-bin
VERSION := $(shell $(GO) run ./cmd/cpanel version 2>/dev/null || echo "cPanel 0.9.3")

.PHONY: all build test vet fmt run clean version

all: vet test build

version:
	@echo "$(VERSION)"

build:
	$(GO) build -trimpath -o $(BINARY) ./cmd/cpanel

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w .

run: build
	./$(BINARY) serve --data ./data --addr 127.0.0.1:9999

clean:
	rm -f $(BINARY)
	rm -rf data .smoke .smoke-cookies .smoke_test.mjs
