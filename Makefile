.PHONY: default build unit race integration-compile integration consul-integration-compile consul-integration metrics-smoke-compile metrics-smoke fmt-check tidy-check check test-makefile cli up down validate ui

CLI_BIN := bin/helios/helios

# Default target: build and run unit tests.
default: build unit

# Verify-only targets never rewrite source or module files.
fmt-check:
	@files=$$(gofmt -l .); \
	if [ -n "$$files" ]; then \
		echo "gofmt required:"; \
		echo "$$files"; \
		exit 1; \
	fi

tidy-check:
	go mod tidy -diff

check: fmt-check tidy-check

build: check
	go build ./...

unit: build
	go test ./pkg/... ./cmd/...

race: build
	go test -race ./pkg/... ./cmd/...

integration-compile: build
	go test -run '^$$' ./test/integration/...

integration: build integration-compile
	go test -v ./test/integration/... -timeout 600s

consul-integration-compile: build
	go test -run '^$$' ./test/integration/...

consul-integration: build consul-integration-compile
	HELIOS_CONSUL_FAULT_TESTS=1 go test -v -count=1 -timeout 900s ./test/integration/... -run '^(TestBootstrapConsul|TestConsulTestHelper|TestHelper)'

metrics-smoke-compile: build
	go test -run '^$$' ./test/integration/...

metrics-smoke: build metrics-smoke-compile
	go test -v -count=1 -timeout 300s ./test/integration/... -run '^TestContainerizedLeaderServesMetricsWithProductionDefaults$$'

test-makefile:
	./scripts/test-makefile.sh

gen-proto:
	protoc --go_out=. --go_opt=paths=source_relative \
    --go-grpc_out=. --go-grpc_opt=paths=source_relative \
    pkg/api/proto/*.proto

$(CLI_BIN): build
	go build -o $@ ./cmd/cli/

cli: $(CLI_BIN)

up: build
	go run ./cmd/cli/ up bin/helios/local-dev.cluster.hcl

down: build
	go run ./cmd/cli/ down bin/helios/local-dev.cluster.hcl

validate: build
	go run ./cmd/cli/ validate bin/helios/local-dev.cluster.hcl

ui: export HELIOS_CONFIG_FILE = ./bin/helios/local.cluster.hcl
ui: unit
	go run ./cmd/ui/