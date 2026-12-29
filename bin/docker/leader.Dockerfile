FROM hashicorp/consul:latest AS consul

FROM golang:1.26.0

COPY --from=consul /bin/consul /usr/local/bin/consul

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY pkg/ pkg/
COPY internal/ internal/
COPY cmd/leader/ cmd/leader/
COPY cmd/worker/ cmd/worker/

RUN go mod tidy
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -a -tags netgo -o leader ./cmd/leader/leader.go
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -a -tags netgo -o worker ./cmd/worker/worker.go

RUN mkdir -p /root/.docker && echo '{}' > /root/.docker/config.json
RUN mkdir -p /consul/data

COPY bin/docker/leader-entrypoint.sh /app/entrypoint.sh
COPY bin/docker/worker-entrypoint.sh /app/worker-entrypoint.sh

EXPOSE 6330 6331 8301 8500 2222

ENTRYPOINT [ "./entrypoint.sh" ]
