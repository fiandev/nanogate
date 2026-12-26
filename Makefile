VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BIN := bin/nanogate-$(VERSION)
BIN_ANDROID := bin/nanogate-$(VERSION)-android

.PHONY: build build-android run test lint fmt tidy clean
build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BIN) ./cmd/nanogate
	ln -sfn $(notdir $(BIN)) bin/nanogate
# Android/Termux: Android's seccomp filter blocks the faccessat2 syscall
# that Go's os/exec.LookPath uses, so a linux build dies with SIGSYS at
# startup. GOOS=android makes Go skip faccessat2 (Go 1.26+).
build-android: ; CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -ldflags "-X main.version=$(VERSION)" -o $(BIN_ANDROID) ./cmd/nanogate
run: ; go run ./cmd/nanogate -config nanogate.yaml
test: ; go test -race ./...
lint: ; go vet ./...
fmt: ; gofmt -w .
tidy: ; go mod tidy
clean: ; rm -rf bin
