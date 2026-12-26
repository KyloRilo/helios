package leader

import (
	"context"
	"sync"
	"testing"

	"github.com/KyloRilo/helios/pkg/controller/actor"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type sideEffectCounts struct {
	ProviderCreates int
	ProviderUpdates int
	ProviderStarts  int
	ProviderStops   int
	ProviderRemoves int

	OperationRecords     int
	OperationSubmissions int
	OperationStarts      int
	OperationUpdates     int
	OperationCompletions int

	ProcessStarts  int
	ListenerStarts int
}

type countingProvider struct {
	*recordingProvider

	mu           sync.Mutex
	counts       sideEffectCounts
	providerKeys map[string]int
}

func newCountingProvider(name string) *countingProvider {
	return &countingProvider{
		recordingProvider: newRecordingProvider(name),
		providerKeys:      make(map[string]int),
	}
}

func (p *countingProvider) mutate(fn func()) {
	p.mu.Lock()
	fn()
	p.mu.Unlock()
}

func (p *countingProvider) Create(ctx context.Context, node *compute.Node) (string, error) {
	p.mutate(func() {
		key := node.Name
		if p.providerKeys[key] == 0 {
			p.counts.ProviderCreates++
		} else {
			p.counts.ProviderUpdates++
		}
		p.providerKeys[key]++
		p.counts.ProcessStarts++
	})
	return p.recordingProvider.Create(ctx, node)
}

func (p *countingProvider) Start(ctx context.Context, node *compute.Node) error {
	p.mutate(func() { p.counts.ProviderStarts++ })
	return p.recordingProvider.Start(ctx, node)
}

func (p *countingProvider) Stop(ctx context.Context, node *compute.Node) error {
	p.mutate(func() { p.counts.ProviderStops++ })
	return p.recordingProvider.Stop(ctx, node)
}

func (p *countingProvider) Remove(ctx context.Context, node *compute.Node) error {
	p.mutate(func() { p.counts.ProviderRemoves++ })
	return p.recordingProvider.Remove(ctx, node)
}

func (p *countingProvider) snapshot() sideEffectCounts {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts
}

type countingOperationCoordinator struct {
	mu     sync.Mutex
	counts sideEffectCounts
	ops    map[string]*model.Operation
}

func newCountingOperationCoordinator() *countingOperationCoordinator {
	return &countingOperationCoordinator{ops: make(map[string]*model.Operation)}
}

func (c *countingOperationCoordinator) Submit(_ context.Context, op *model.Operation) (*infra.SubmittedOperation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts.OperationSubmissions++
	c.counts.OperationRecords++
	clone := op.Clone()
	clone.FencingToken = 1
	_ = clone.Transition(model.OpAccepted)
	c.ops[clone.ID] = clone
	return &infra.SubmittedOperation{
		Operation: *clone,
		Lease: infra.OperationLease{
			ClusterName:  clone.ClusterName,
			OperationID:  clone.ID,
			FencingToken: clone.FencingToken,
		},
	}, nil
}

func (c *countingOperationCoordinator) Acquire(_ context.Context, clusterName, operationID string) (*infra.OperationLease, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return &infra.OperationLease{ClusterName: clusterName, OperationID: operationID, FencingToken: 1}, nil
}

func (c *countingOperationCoordinator) Start(_ context.Context, _ infra.OperationLease) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts.OperationStarts++
	return nil
}

func (c *countingOperationCoordinator) Validate(context.Context, infra.OperationLease) error {
	return nil
}

func (c *countingOperationCoordinator) UpdateTask(context.Context, infra.OperationLease, string, model.TaskStatus, string, string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts.OperationUpdates++
	return nil
}

func (c *countingOperationCoordinator) Complete(_ context.Context, _ infra.OperationLease, _ model.OpStatus, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts.OperationCompletions++
	return nil
}

func (c *countingOperationCoordinator) Clear(context.Context, infra.OperationLease) error {
	return nil
}

func (c *countingOperationCoordinator) snapshot() sideEffectCounts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts
}

func TestUnchangedPlanApplyReconcileHasNoDuplicateSideEffects(t *testing.T) {
	provider := newCountingProvider("docker")
	cluster := &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
		},
	}
	coordinator := newCountingOperationCoordinator()
	listenerStarts := 0
	listenerStops := 0
	telemetry := &actor.TelemetryConfig{
		Mode: actor.TelemetryNoop,
		ListenerObserver: func(state actor.ListenerState) {
			if state.Started {
				listenerStarts++
			} else if state.Addr != "" || state.Err != nil {
				listenerStops++
			}
		},
	}

	leader := newPlanTestLeader(t, cluster, provider)
	leader.core.SetOperationCoordinator(coordinator)
	electTestLeader(t, leader)

	if err := leader.CreateCluster(t.Context()); err != nil {
		t.Fatalf("converge cluster: %v", err)
	}
	desired := leader.core.DesiredState()
	if desired == nil {
		t.Fatal("converged leader has no desired state")
	}
	warmup := leader.core.Reconciler().Reconcile(t.Context(), desired, leader.core.ResourceState())
	if !warmup.IsConverged() {
		t.Fatalf("warm-up reconcile status = %s, error = %s", warmup.Status, warmup.Error)
	}

	baseline := provider.snapshot()
	coordBaseline := coordinator.snapshot()
	listenerBaseline := listenerStarts
	if baseline.ProviderCreates == 0 {
		t.Fatal("converge phase did not exercise provider creates")
	}
	if baseline.ProviderStarts == 0 {
		t.Fatal("converge phase did not exercise provider starts")
	}
	if baseline.ProcessStarts != baseline.ProviderCreates {
		t.Fatalf("process starts = %d, want one per provider create (%d)", baseline.ProcessStarts, baseline.ProviderCreates)
	}
	if coordBaseline.OperationRecords == 0 {
		t.Fatal("converge phase did not record operations")
	}
	if coordBaseline.OperationSubmissions == 0 {
		t.Fatal("converge phase did not submit operations")
	}
	if coordBaseline.OperationStarts != coordBaseline.OperationRecords {
		t.Fatalf("operation starts = %d, want %d", coordBaseline.OperationStarts, coordBaseline.OperationRecords)
	}
	if coordBaseline.OperationCompletions != coordBaseline.OperationRecords {
		t.Fatalf("operation completions = %d, want %d", coordBaseline.OperationCompletions, coordBaseline.OperationRecords)
	}

	for pass := 0; pass < 3; pass++ {
		plan, err := leader.PlanUpdate(desired)
		if err != nil {
			t.Fatalf("pass %d PlanUpdate: %v", pass+1, err)
		}
		if plan.HasChanges() {
			t.Fatalf("pass %d plan has unexpected changes: %#v", pass+1, plan.Actions)
		}
		if err := leader.ApplyPlan(t.Context(), plan, desired); err != nil {
			t.Fatalf("pass %d ApplyPlan: %v", pass+1, err)
		}
		result := leader.core.Reconciler().Reconcile(t.Context(), desired, leader.core.ResourceState())
		if !result.IsConverged() {
			t.Fatalf("pass %d reconcile status = %s, error = %s, plan=%#v drift=%+v state=%+v", pass+1, result.Status, result.Error, result.Plan, result.DriftReport, leader.core.ResourceState().Resources)
		}

		providerAfter := provider.snapshot()
		if providerAfter != baseline {
			t.Fatalf("pass %d provider mutations: before=%+v after=%+v", pass+1, baseline, providerAfter)
		}
		coordAfter := coordinator.snapshot()
		if coordAfter != coordBaseline {
			t.Fatalf("pass %d operation side effects: before=%+v after=%+v", pass+1, coordBaseline, coordAfter)
		}
		if listenerStarts != listenerBaseline {
			t.Fatalf("pass %d listener starts: before=%d after=%d", pass+1, listenerBaseline, listenerStarts)
		}
	}

	if telemetry.Mode != actor.TelemetryNoop {
		t.Fatal("test telemetry must remain listener-free")
	}
	if provider.snapshot().ProcessStarts != baseline.ProcessStarts {
		t.Fatal("unchanged passes started additional processes")
	}
	if listenerStarts != 0 {
		t.Fatalf("listener starts = %d, want zero", listenerStarts)
	}
	if listenerStops != 0 {
		t.Fatalf("no-op telemetry listener stop events = %d, want zero", listenerStops)
	}
}
