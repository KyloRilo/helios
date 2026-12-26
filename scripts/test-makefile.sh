#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

assert_contains() {
	local haystack="$1"
	local needle="$2"
	case "$haystack" in
	*"$needle"*) ;;
	*) fail "expected output to contain: $needle" ;;
	esac
}

assert_order() {
	local haystack="$1"
	local first="$2"
	local second="$3"
	case "$haystack" in
	*"$first"*"$second"*) ;;
	*) fail "expected '$first' before '$second'" ;;
	esac
}

assert_target_uses_build() {
	local target="$1"
	local command="$2"
	local plan
	plan="$(make -n "$target")"
	assert_contains "$plan" "$command"
	assert_order "$plan" "go build ./..." "$command"
}

build_plan="$(make -n build)"
assert_contains "$build_plan" "gofmt -l ."
assert_contains "$build_plan" "go mod tidy -diff"
assert_contains "$build_plan" "go build ./..."
assert_order "$build_plan" "gofmt -l ." "go build ./..."
assert_order "$build_plan" "go mod tidy -diff" "go build ./..."

assert_target_uses_build unit "go test ./pkg/... ./cmd/..."
assert_target_uses_build race "go test -race ./pkg/... ./cmd/..."
assert_target_uses_build integration-compile "go test -run '^$' ./test/integration/..."
assert_target_uses_build consul-integration-compile "go test -run '^$' ./test/integration/..."
assert_target_uses_build metrics-smoke-compile "go test -run '^$' ./test/integration/..."
assert_target_uses_build cli "go build -o bin/helios/helios ./cmd/cli/"

integration_plan="$(make -n integration)"
assert_contains "$integration_plan" "go test -v ./test/integration/... -timeout 600s"
assert_order "$integration_plan" "go test -run '^$' ./test/integration/..." "go test -v ./test/integration/... -timeout 600s"

consul_plan="$(make -n consul-integration)"
assert_contains "$consul_plan" "TestConsulTestHelper"
assert_contains "$consul_plan" "TestHelper"

metrics_plan="$(make -n metrics-smoke)"
assert_contains "$metrics_plan" "go test -v -count=1 -timeout 300s ./test/integration/... -run '^TestContainerizedLeaderServesMetricsWithProductionDefaults$'"
assert_order "$metrics_plan" "go test -run '^$' ./test/integration/..." "go test -v -count=1 -timeout 300s ./test/integration/...";

before="$(git diff -- go.mod go.sum)"
make fmt-check tidy-check >/dev/null
after="$(git diff -- go.mod go.sum)"
if [ "$before" != "$after" ]; then
	fail "hygiene checks modified go.mod or go.sum"
fi

echo "Makefile target assertions: ok"
