

default: 
	go mod tidy
	go build -v ./...
	go test -v -cover ./pkg/...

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
ui: default
	go run ./cmd/ui/

