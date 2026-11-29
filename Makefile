BIN := bin/nanogate

.PHONY: build run test lint fmt tidy clean
build: ; go build -o $(BIN) ./cmd/nanogate
run: ; go run ./cmd/nanogate -config configs/gateway-config.example.yaml
test: ; go test -race ./...
lint: ; go vet ./...
fmt: ; gofmt -w .
tidy: ; go mod tidy
clean: ; rm -rf bin
