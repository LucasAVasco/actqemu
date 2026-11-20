.PHONY: all proto build-agent build test test-unit test-coverage test-integration lint clean

BIN_DIR := bin
AGENT_BIN := $(BIN_DIR)/actqemu-guest-agent
HOST_BIN := $(BIN_DIR)/actqemu

all: build

proto:
	protoc \
		--go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		proto/guest/v1/agent.proto

build-agent:
	@mkdir -p $(BIN_DIR)
	cd guest-agent && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o ../$(AGENT_BIN) ./cmd/actqemu-guest-agent

build: build-agent
	@mkdir -p $(BIN_DIR)
	go build -trimpath -o $(HOST_BIN) ./cmd/actqemu

test-unit:
	go test -race ./...
	cd guest-agent && go test -race ./...

test-coverage:
	go test -race -coverprofile=coverage.out -coverpkg=./internal/... ./...
	go tool cover -func=coverage.out | tail -n 1
	cd guest-agent && go test -race -coverprofile=../guest-agent-coverage.out -coverpkg=./internal/... ./...
	cd guest-agent && go tool cover -func=../guest-agent-coverage.out | tail -n 1
	rm -f coverage.out guest-agent-coverage.out

test-integration: build-agent
	go test -tags=integration -v -timeout 15m ./...

test: test-unit

lint:
	@test -z "$$(gofmt -l .)" || (echo "Files need gofmt:"; gofmt -l .; exit 1)
	go vet ./...
	cd guest-agent && go vet ./...

clean:
	rm -rf $(BIN_DIR)
