#!/bin/sh
set -e

if [ "${HELIOS_BOOTSTRAP}" = "true" ]; then
  exec ./leader "$@"
fi

CONSUL_NODE_NAME="${CONSUL_NODE_NAME:-$(hostname)}"
CONSUL_RETRY_JOIN="${CONSUL_RETRY_JOIN:-}"
: "${CONSUL_HTTP_TOKEN:?CONSUL_HTTP_TOKEN must be set}"
if [ -z "$(printf '%s' "$CONSUL_HTTP_TOKEN" | tr -d '[:space:]')" ]; then
  echo "CONSUL_HTTP_TOKEN must not be empty or whitespace-only" >&2
  exit 1
fi
CONSUL_MGMT_TOKEN="$CONSUL_HTTP_TOKEN"

if [ -n "$CONSUL_RETRY_JOIN" ]; then
  JOIN_ARGS=""
  for peer in $(echo "$CONSUL_RETRY_JOIN" | tr ',' ' '); do
    JOIN_ARGS="$JOIN_ARGS -retry-join=$peer"
  done

  cat > /consul/data/acl.json <<ACLJSON
{
  "acl": {
    "enabled": true,
    "tokens": {
      "agent": "${CONSUL_MGMT_TOKEN}"
    }
  }
}
ACLJSON

  consul agent \
    -node="$CONSUL_NODE_NAME" \
    -bind=0.0.0.0 \
    -client=0.0.0.0 \
    -data-dir=/consul/data \
    -grpc-port=8502 \
    -config-file=/consul/data/acl.json \
    $JOIN_ARGS &

  until consul members -token="$CONSUL_MGMT_TOKEN" >/dev/null 2>&1; do
    sleep 1
  done
fi

export CONSUL_HTTP_ADDR=127.0.0.1:8500

if [ -n "$VAULT_ADDR" ]; then
  until curl -sf "${VAULT_ADDR}/v1/sys/health" >/dev/null 2>&1; do
    sleep 1
  done

  curl -sf -X POST \
    -H "X-Vault-Token: ${VAULT_TOKEN}" \
    "${VAULT_ADDR}/v1/secret/data/helios/consul" \
    -d "{\"data\":{\"management_token\":\"${CONSUL_MGMT_TOKEN}\"}}" >/dev/null 2>&1 || true
fi

exec ./leader "$@"
