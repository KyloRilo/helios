package consul

import (
	"testing"
)

func TestClusterKey(t *testing.T) {
	got := clusterKey("my-cluster")
	want := "helios/clusters/my-cluster/state"
	if got != want {
		t.Errorf("clusterKey = %q, want %q", got, want)
	}
}

func TestNodeKey(t *testing.T) {
	got := nodeKey("my-cluster", "redis")
	want := "helios/clusters/my-cluster/nodes/redis"
	if got != want {
		t.Errorf("nodeKey = %q, want %q", got, want)
	}
}

func TestNodeKeyPrefix(t *testing.T) {
	got := nodeKeyPrefix("my-cluster")
	want := "helios/clusters/my-cluster/nodes/"
	if got != want {
		t.Errorf("nodeKeyPrefix = %q, want %q", got, want)
	}
}

func TestKeyNotFoundError(t *testing.T) {
	err := &KeyNotFoundError{Key: "helios/clusters/foo/state"}
	if err.Error() != "key not found: helios/clusters/foo/state" {
		t.Errorf("unexpected error message: %s", err.Error())
	}

	if !IsKeyNotFound(err) {
		t.Error("IsKeyNotFound returned false for KeyNotFoundError")
	}

	if IsKeyNotFound(nil) {
		t.Error("IsKeyNotFound returned true for nil")
	}
}
