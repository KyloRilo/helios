

default: build unit

build:
	go build ./...

unit:
	go test ./pkg/... ./cmd/...

race:
	go test -race ./pkg/... ./cmd/...

integration-compile:
	go test -run '^$$' ./test/integration/...

gen-proto:
	protoc --go_out=. --go_opt=paths=source_relative \
    --go-grpc_out=. --go-grpc_opt=paths=source_relative \
    pkg/api/proto/*.proto

integration:
	go test -v ./test/integration/... -timeout 600s

cli:
	go build -o bin/helios/helios ./cmd/cli/

up:
	go run ./cmd/cli/ up bin/helios/local-dev.cluster.hcl

down:
	go run ./cmd/cli/ down bin/helios/local-dev.cluster.hcl

validate:
	go run ./cmd/cli/ validate bin/helios/local-dev.cluster.hcl

ui: export HELIOS_CONFIG_FILE = ./bin/helios/local.cluster.hcl
ui: unit
	go run ./cmd/ui/

