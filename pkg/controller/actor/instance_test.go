package actor

import (
	"testing"

	"github.com/asynkron/protoactor-go/actor"
	"github.com/asynkron/protoactor-go/cluster"
)

func newClusterForInstanceTest(id string) *cluster.Cluster {
	sys := actor.NewActorSystem()
	sys.ID = id
	return &cluster.Cluster{ActorSystem: sys}
}

func TestActorInstanceID_IsProcessUniqueAndNonEmpty(t *testing.T) {
	first := &ActorSysController{}
	second := &ActorSysController{}
	if first.InstanceID() != "" {
		t.Fatalf("zero controller instance ID = %q, want empty", first.InstanceID())
	}

	first.cluster = newClusterForInstanceTest("instance-a")
	second.cluster = newClusterForInstanceTest("instance-b")
	if first.InstanceID() == "" || second.InstanceID() == "" {
		t.Fatal("actor system ID must be non-empty")
	}
	if first.InstanceID() == second.InstanceID() {
		t.Fatal("distinct actor systems must have distinct instance IDs")
	}
}
