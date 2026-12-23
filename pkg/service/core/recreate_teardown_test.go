package core

import (
	"context"
	"testing"

	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestTeardownAfterRecreateUsesFreshOperationAndRemovesNewResources(t *testing.T) {
	tp := newTestProvider()
	store := &recordingStateStore{}
	raftSvc, cleanup, err := heliosRaft.NewLeaderRaftServiceForTest()
	if err != nil {
		t.Fatalf("NewLeaderRaftServiceForTest: %v", err)
	}
	t.Cleanup(cleanup)
	svc := NewCoreService(context.Background(), CoreArgs{
		Conf:                        genClusterConfig(),
		Registry:                    buildRegistry(tp),
		StateStore:                  store,
		OperationCoordinator:        heliosRaft.NewOperationCoordinator(raftSvc),
		RequireOperationCoordinator: true,
	})

	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("first TeardownCluster: %v", err)
	}
	if tp.removeCalls != 2 {
		t.Fatalf("first teardown provider removals = %d, want 2", tp.removeCalls)
	}

	svc.SetConfig(genClusterConfig())
	if err := svc.CreateCluster(context.Background()); err != nil {
		t.Fatalf("recreate CreateCluster: %v", err)
	}
	if got := tp.Generation("db"); got != 2 {
		t.Fatalf("recreated provider generation = %d, want 2", got)
	}
	removalsBefore := tp.removeCalls
	deletionsBefore := len(store.deletedResource)
	if err := svc.TeardownCluster(context.Background()); err != nil {
		t.Fatalf("second TeardownCluster: %v", err)
	}

	if got := tp.removeCalls - removalsBefore; got != 2 {
		t.Fatalf("second teardown provider removals = %d, want 2", got)
	}
	if len(store.deletedResource) != deletionsBefore+1 {
		t.Fatalf("resource state deletions = %d, want %d", len(store.deletedResource), deletionsBefore+1)
	}
	for _, name := range []string{"db", "api"} {
		obs, err := tp.Inspect(context.Background(), &compute.Node{Name: name})
		if err != nil {
			t.Fatalf("Inspect(%s): %v", name, err)
		}
		if obs.Status != model.ObsNotFound {
			t.Fatalf("provider resource %s still exists after recreated teardown: %#v", name, obs)
		}
	}

	destroys := 0
	for _, op := range raftSvc.FSM().ListOperations("test-cluster") {
		if op.Type == model.OpTypeDestroy {
			destroys++
		}
	}
	if destroys != 2 {
		t.Fatalf("destroy operations = %d, want 2", destroys)
	}
}
