package leader

import (
	"bytes"
	"encoding/json"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

type previewRecordingStore struct {
	savedDesired    int
	savedResources  int
	pruned          int
	deletedDesired  int
	deletedResource int
}

func (s *previewRecordingStore) SaveDesiredState(*model.DesiredState) error {
	s.savedDesired++
	return nil
}

func (s *previewRecordingStore) LoadDesiredState(string) (*model.DesiredState, error) {
	return nil, nil
}

func (s *previewRecordingStore) LoadDesiredStateByRevision(string, string) (*model.DesiredState, error) {
	return nil, nil
}

func (s *previewRecordingStore) ListDesiredStateRevisions(string) ([]string, error) {
	return nil, nil
}

func (s *previewRecordingStore) PruneDesiredStateRevisions(string, int) (int, error) {
	s.pruned++
	return 0, nil
}

func (s *previewRecordingStore) DeleteDesiredState(string) error {
	s.deletedDesired++
	return nil
}

func (s *previewRecordingStore) SaveResourceState(*model.ClusterResourceState) error {
	s.savedResources++
	return nil
}

func (s *previewRecordingStore) LoadResourceState(string) (*model.ClusterResourceState, error) {
	return nil, nil
}

func (s *previewRecordingStore) SaveSingleResourceState(string, *model.ResourceState) error {
	s.savedResources++
	return nil
}

func (s *previewRecordingStore) DeleteResourceState(string) error {
	s.deletedResource++
	return nil
}

func cloneResourceStateForTest(t *testing.T, state *model.ClusterResourceState) *model.ClusterResourceState {
	t.Helper()
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal resource state: %v", err)
	}
	var clone model.ClusterResourceState
	if err := json.Unmarshal(data, &clone); err != nil {
		t.Fatalf("unmarshal resource state: %v", err)
	}
	return &clone
}

func marshalJSONForTest(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}

func TestPlanPreviewDoesNotMutateStateOrProviders(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	store := &previewRecordingStore{}
	l.desiredStore = store
	l.core.SetDesiredStateStore(store)
	l.core.SetResourceStateStore(store)

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16", Labels: map[string]string{"tier": "data"}},
			{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
			{Name: "web", Image: "caddy:2", DependsOn: []string{"api"}},
		},
	})
	before := cloneResourceStateForTest(t, l.core.ResourceState())
	beforeGenerations := map[string]int{
		"db":  provider.Generation("db"),
		"api": provider.Generation("api"),
		"web": provider.Generation("web"),
	}

	resp := l.handlePlanUpdate(planRequestFor(t, "", desired))
	if resp.Error != "" {
		t.Fatalf("plan failed: %s", resp.Error)
	}
	if !resp.HasChanges {
		t.Fatal("expected create/update/delete plan")
	}
	if store.savedDesired != 0 || store.savedResources != 0 || store.pruned != 0 ||
		store.deletedDesired != 0 || store.deletedResource != 0 {
		t.Fatalf("preview mutated store: %#v", store)
	}
	for name, generation := range beforeGenerations {
		if got := provider.Generation(name); got != generation {
			t.Fatalf("preview mutated provider %s: generation %d -> %d", name, generation, got)
		}
	}
	after := cloneResourceStateForTest(t, l.core.ResourceState())
	if !bytes.Equal(marshalJSONForTest(t, before), marshalJSONForTest(t, after)) {
		t.Fatalf("preview mutated resource state:\nbefore: %#v\nafter:  %#v", before, after)
	}
}

func plannedOps(actions []*pb.PlanAction) map[string]string {
	ops := make(map[string]string)
	for _, action := range actions {
		if infra.InfraOp(action.Op).IsMutating() {
			ops[action.Name] = action.Op
		}
	}
	return ops
}

func TestPlanActionsMatchApplyExecution(t *testing.T) {
	const clusterName = "test-cluster"
	baseServices := []model.HService{
		{Name: "db", Image: "postgres:16"},
		{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
		{Name: "worker", Image: "busybox:1", DependsOn: []string{"db"}},
	}

	tests := []struct {
		name      string
		target    func(base model.HCluster) model.HCluster
		mutate    func(t *testing.T, l *LeaderService)
		wantOps   map[string]string
		wantAfter func(t *testing.T, l *LeaderService, provider *recordingProvider, before map[string]int)
	}{
		{
			name: "create",
			target: func(base model.HCluster) model.HCluster {
				base.Services = append(base.Services, model.HService{Name: "web", Image: "caddy:2", DependsOn: []string{"api"}})
				return base
			},
			wantOps: map[string]string{"web": "create"},
			wantAfter: func(t *testing.T, l *LeaderService, provider *recordingProvider, before map[string]int) {
				if provider.Generation("web") != before["web"]+1 || provider.createdNode("web") == nil {
					t.Fatalf("create was not executed: generation=%d node=%#v", provider.Generation("web"), provider.createdNode("web"))
				}
				if rs := l.core.ResourceState().ResourceByName("web"); rs == nil || rs.Status != model.ResStatusActive {
					t.Fatalf("created resource state = %#v", rs)
				}
			},
		},
		{
			name: "update",
			target: func(base model.HCluster) model.HCluster {
				for i := range base.Services {
					if base.Services[i].Name == "api" {
						base.Services[i].Labels = map[string]string{"tier": "frontend"}
						base.Services[i].Environment = map[string]string{"MODE": "prod"}
					}
				}
				return base
			},
			wantOps: map[string]string{"api": "update"},
			wantAfter: func(t *testing.T, l *LeaderService, provider *recordingProvider, before map[string]int) {
				if provider.Generation("api") != before["api"]+1 {
					t.Fatalf("update did not recreate api: generation %d -> %d", before["api"], provider.Generation("api"))
				}
				node := provider.createdNode("api")
				if node == nil || node.Labels["tier"] != "frontend" || node.Env["MODE"] != "prod" {
					t.Fatalf("updated node = %#v", node)
				}
			},
		},
		{
			name: "replace",
			mutate: func(t *testing.T, l *LeaderService) {
				rs := l.core.ResourceState().ResourceByName("worker")
				if rs == nil {
					t.Fatal("worker state missing")
				}
				rs.Status = model.ResStatusFailed
				rs.ProviderID = "fake-worker"
			},
			wantOps: map[string]string{"worker": "replace"},
			wantAfter: func(t *testing.T, l *LeaderService, provider *recordingProvider, before map[string]int) {
				if provider.Generation("worker") != before["worker"]+1 {
					t.Fatalf("replace did not recreate worker: generation %d -> %d", before["worker"], provider.Generation("worker"))
				}
				if rs := l.core.ResourceState().ResourceByName("worker"); rs == nil || rs.Status != model.ResStatusActive {
					t.Fatalf("replaced resource state = %#v", rs)
				}
			},
		},
		{
			name: "delete",
			target: func(base model.HCluster) model.HCluster {
				kept := base.Services[:0]
				for _, service := range base.Services {
					if service.Name != "worker" {
						kept = append(kept, service)
					}
				}
				base.Services = kept
				return base
			},
			wantOps: map[string]string{"worker": "delete"},
			wantAfter: func(t *testing.T, l *LeaderService, provider *recordingProvider, _ map[string]int) {
				if provider.removeCount("worker") != 1 {
					t.Fatalf("delete provider removals = %d, want 1", provider.removeCount("worker"))
				}
				if rs := l.core.ResourceState().ResourceByName("worker"); rs == nil || rs.Status != model.ResStatusDestroyed {
					t.Fatalf("deleted resource state = %#v", rs)
				}
			},
		},
		{
			name:    "noop",
			wantOps: map[string]string{},
			wantAfter: func(t *testing.T, _ *LeaderService, provider *recordingProvider, before map[string]int) {
				for name, generation := range before {
					if got := provider.Generation(name); got != generation {
						t.Fatalf("noop changed provider %s: generation %d -> %d", name, generation, got)
					}
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := newRecordingProvider("docker")
			base := &model.HCluster{Name: clusterName, Services: append([]model.HService(nil), baseServices...)}
			l := newPlanTestLeader(t, base, provider)
			electTestLeader(t, l)
			createPlanTestCluster(t, l)

			if tc.mutate != nil {
				tc.mutate(t, l)
			}
			target := *base
			if tc.target != nil {
				target = tc.target(target)
			}
			desired := model.NewDesiredState(target)
			planResp := l.handlePlanUpdate(planRequestFor(t, "", desired))
			if planResp.Error != "" {
				t.Fatalf("plan failed: %s", planResp.Error)
			}
			gotOps := plannedOps(planResp.Actions)
			if len(gotOps) != len(tc.wantOps) {
				t.Fatalf("mutating plan ops = %#v, want %#v (all actions %#v)", gotOps, tc.wantOps, planResp.Actions)
			}
			for name, op := range tc.wantOps {
				if gotOps[name] != op {
					t.Fatalf("mutating plan ops = %#v, want %#v", gotOps, tc.wantOps)
				}
			}

			before := map[string]int{}
			for _, name := range []string{"db", "api", "worker", "web"} {
				before[name] = provider.Generation(name)
			}
			applyResp := l.handleApplyPlan(applyRequestFor(t, "", desired))
			if !applyResp.Success {
				t.Fatalf("apply failed: %s", applyResp.Error)
			}
			tc.wantAfter(t, l, provider, before)

			replan := l.handlePlanUpdate(planRequestFor(t, "", desired))
			if replan.Error != "" {
				t.Fatalf("replan failed: %s", replan.Error)
			}
			if replan.HasChanges {
				t.Fatalf("expected post-apply noop plan, got %#v", replan.Actions)
			}
			for _, action := range replan.Actions {
				if action.Op != string(infra.InfraOpNoop) {
					t.Fatalf("post-apply action %s = %s, want noop", action.Name, action.Op)
				}
			}
		})
	}
}

func mutatingPlanActionLevels(actions []*pb.PlanAction) map[string]int32 {
	levels := make(map[string]int32, len(actions))
	for _, action := range actions {
		if infra.InfraOp(action.Op).IsMutating() {
			levels[action.Name] = action.Level
		}
	}
	return levels
}

func TestPlanPreviewUsesApplyExecutionLevelOrder(t *testing.T) {
	const clusterName = "test-cluster"
	tests := []struct {
		name   string
		base   []model.HService
		target []model.HService
		want   map[string]int32
	}{
		{
			name: "creates run before deletes",
			base: []model.HService{
				{Name: "old-db", Image: "postgres:16"},
			},
			target: []model.HService{
				{Name: "new-web", Image: "caddy:2"},
			},
			want: map[string]int32{"new-web": 0, "old-db": 1},
		},
		{
			name: "create ignores unchanged dependency",
			base: []model.HService{
				{Name: "db", Image: "postgres:16"},
			},
			target: []model.HService{
				{Name: "db", Image: "postgres:16"},
				{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
			},
			want: map[string]int32{"api": 0},
		},
		{
			name: "deletes run in reverse dependency order",
			base: []model.HService{
				{Name: "db", Image: "postgres:16"},
				{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
				{Name: "worker", Image: "busybox:1", DependsOn: []string{"db"}},
				{Name: "gateway", Image: "traefik:3"},
			},
			target: []model.HService{
				{Name: "gateway", Image: "traefik:3"},
			},
			want: map[string]int32{"api": 0, "worker": 0, "db": 1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := newRecordingProvider("docker")
			base := &model.HCluster{Name: clusterName, Services: append([]model.HService(nil), tc.base...)}
			l := newPlanTestLeader(t, base, provider)
			electTestLeader(t, l)
			createPlanTestCluster(t, l)

			desired := model.NewDesiredState(model.HCluster{
				Name:     clusterName,
				Services: append([]model.HService(nil), tc.target...),
			})
			resp := l.handlePlanUpdate(planRequestFor(t, "", desired))
			if resp.Error != "" {
				t.Fatalf("plan failed: %s", resp.Error)
			}
			got := mutatingPlanActionLevels(resp.Actions)
			if len(got) != len(tc.want) {
				t.Fatalf("plan action levels = %#v, want %#v (all actions %#v)", got, tc.want, resp.Actions)
			}
			for name, wantLevel := range tc.want {
				if got[name] != wantLevel {
					t.Fatalf("plan action levels = %#v, want %#v", got, tc.want)
				}
			}
		})
	}
}

func TestPlanPreviewUsesSameSnapshotRevisionAndDigest(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "api", Image: "nginx:1.27", Labels: map[string]string{"tier": "frontend"}},
		},
	})
	snapshot := marshalDesired(t, desired)
	planResp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	})
	if planResp.Error != "" {
		t.Fatalf("plan failed: %s", planResp.Error)
	}
	applyResp := l.handleApplyPlan(&pb.ApplyPlanRequest{
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	})
	if !applyResp.Success {
		t.Fatalf("apply failed: %s", applyResp.Error)
	}
	if planResp.DesiredRevision != applyResp.DesiredRevision || planResp.SnapshotSha256 != applyResp.SnapshotSha256 {
		t.Fatalf("plan/apply binding differs: %q/%q vs %q/%q",
			planResp.DesiredRevision, planResp.SnapshotSha256, applyResp.DesiredRevision, applyResp.SnapshotSha256)
	}

	replan := l.handlePlanUpdate(planRequestFor(t, "", desired))
	if replan.Error != "" {
		t.Fatalf("replan failed: %s", replan.Error)
	}
	if len(plannedOps(planResp.Actions)) == 0 {
		t.Fatal("expected an initial mutating plan")
	}
	if replan.HasChanges {
		t.Fatalf("expected post-apply noop plan, got %#v", replan.Actions)
	}
	for _, action := range replan.Actions {
		if action.Op != string(infra.InfraOpNoop) {
			t.Fatalf("post-apply action %s = %s, want noop", action.Name, action.Op)
		}
	}
}
