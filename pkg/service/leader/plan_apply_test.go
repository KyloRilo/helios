package leader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/service/core"
)

type recordingProvider struct {
	*infra.FakeProvider
	mu      sync.Mutex
	nodes   map[string]*compute.Node
	removed map[string]int
}

func newRecordingProvider(name string) *recordingProvider {
	return &recordingProvider{
		FakeProvider: infra.NewFakeProvider(name),
		nodes:        make(map[string]*compute.Node),
		removed:      make(map[string]int),
	}
}

func (p *recordingProvider) Remove(ctx context.Context, node *compute.Node) error {
	p.mu.Lock()
	p.removed[node.Name]++
	p.mu.Unlock()
	return p.FakeProvider.Remove(ctx, node)
}

func (p *recordingProvider) removeCount(name string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.removed[name]
}

func (p *recordingProvider) Create(ctx context.Context, node *compute.Node) (string, error) {
	p.mu.Lock()
	clone := *node
	p.nodes[node.Name] = &clone
	p.mu.Unlock()
	return p.FakeProvider.Create(ctx, node)
}

func (p *recordingProvider) createdNode(name string) *compute.Node {
	p.mu.Lock()
	defer p.mu.Unlock()
	node := p.nodes[name]
	if node == nil {
		return nil
	}
	clone := *node
	return &clone
}

func newPlanTestLeader(t *testing.T, conf *model.HCluster, provider infra.Provider) *LeaderService {
	t.Helper()
	reg := infra.NewRegistry()
	if provider != nil {
		if err := reg.Register(provider); err != nil {
			t.Fatalf("register provider: %v", err)
		}
	}
	l, err := NewLeader(t.Context(), LeaderArgs{
		Stub: true,
		CoreArgs: core.CoreArgs{
			Conf:     conf,
			Registry: reg,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	return l
}

func electTestLeader(t *testing.T, l *LeaderService) {
	t.Helper()
	rs, cleanup, err := heliosRaft.NewLeaderRaftServiceForTest()
	if err != nil {
		t.Fatalf("elect test leader: %v", err)
	}
	l.raft = rs
	t.Cleanup(cleanup)
}

func createPlanTestCluster(t *testing.T, l *LeaderService) {
	t.Helper()
	if err := l.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
}

func marshalDesired(t *testing.T, desired *model.DesiredState) []byte {
	t.Helper()
	data, err := desired.Marshal()
	if err != nil {
		t.Fatalf("marshal desired state: %v", err)
	}
	return data
}

func snapshotDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func planRequestFor(t *testing.T, manifestPath string, desired *model.DesiredState) *pb.PlanUpdateRequest {
	t.Helper()
	snapshot := marshalDesired(t, desired)
	return &pb.PlanUpdateRequest{
		ManifestPath:    manifestPath,
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	}
}

func applyRequestFor(t *testing.T, manifestPath string, desired *model.DesiredState) *pb.ApplyPlanRequest {
	t.Helper()
	snapshot := marshalDesired(t, desired)
	return &pb.ApplyPlanRequest{
		ManifestPath:    manifestPath,
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	}
}

func TestHandlePlanUpdateNotLeaderHasExplicitError(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), newRecordingProvider("docker"))
	desired := model.NewDesiredState(*genClusterConfig())

	resp := l.handlePlanUpdate(planRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Error == "" || !strings.Contains(resp.Error, "not the raft leader") {
		t.Fatalf("expected explicit not-leader error, got %q", resp.Error)
	}
	if resp.HasChanges {
		t.Fatal("failed plan must not report changes")
	}
	if resp.Summary != "" {
		t.Fatalf("failed plan summary must be empty, got %q", resp.Summary)
	}
}

func TestHandlePlanUpdateMissingStateHasExplicitError(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), newRecordingProvider("docker"))
	electTestLeader(t, l)
	desired := model.NewDesiredState(*genClusterConfig())

	resp := l.handlePlanUpdate(planRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Error == "" || !strings.Contains(resp.Error, "no current state") {
		t.Fatalf("expected missing-state error, got %q", resp.Error)
	}
	if resp.HasChanges {
		t.Fatal("failed plan must not report changes")
	}
}

func TestHandlePlanUpdateInvalidManifestHasExplicitError(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), newRecordingProvider("docker"))
	electTestLeader(t, l)

	tests := map[string]string{
		"parse error": `cluster "broken" {`,
		"semantic error": `cluster "empty" {
}`,
	}
	for name, contents := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invalid.hcl")
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			resp := l.handlePlanUpdate(&pb.PlanUpdateRequest{ManifestPath: path})
			if resp.Error == "" {
				t.Fatal("expected invalid manifest error")
			}
			if resp.HasChanges {
				t.Fatal("failed plan must not report changes")
			}
		})
	}
}

func TestHandlePlanUpdateProviderFailureHasExplicitError(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	desired := &model.DesiredState{
		ClusterID:   model.ClusterID("test-cluster"),
		ClusterName: "test-cluster",
		Revision:    "provider-failure",
		Resources: []model.DesiredResource{{
			ID:           model.ResourceID{Cluster: "test-cluster", Name: "vpc"},
			Provider:     "aws",
			ResourceType: compute.ResVPC,
			Properties:   map[string]any{"cidr_block": "10.0.0.0/16"},
		}},
	}

	resp := l.handlePlanUpdate(planRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Error == "" || !strings.Contains(resp.Error, "validating resource") {
		t.Fatalf("expected provider validation error, got %q", resp.Error)
	}
	if resp.HasChanges {
		t.Fatal("failed plan must not report changes")
	}
}

func TestHandlePlanUpdateGenuineNoop(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	desired := model.NewDesiredState(*genClusterConfig())

	resp := l.handlePlanUpdate(planRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Error != "" {
		t.Fatalf("unexpected plan error: %s", resp.Error)
	}
	if resp.HasChanges {
		t.Fatalf("expected genuine no-op, got %#v", resp.Actions)
	}
	if resp.DesiredRevision != desired.Revision {
		t.Fatalf("plan revision = %q, want %q", resp.DesiredRevision, desired.Revision)
	}
	if len(resp.Actions) == 0 {
		t.Fatal("expected noop actions for an unchanged plan")
	}
	for _, action := range resp.Actions {
		if action.Op != string(infra.InfraOpNoop) {
			t.Fatalf("action %s = %s, want noop", action.Name, action.Op)
		}
	}
}

func TestPlanAndApplyUseSameProvidedSnapshot(t *testing.T) {
	provider := newRecordingProvider("docker")
	base := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newPlanTestLeader(t, base, provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
			{Name: "web", Image: "caddy:2", DependsOn: []string{"api"}},
		},
	})

	planSnapshot := marshalDesired(t, desired)
	planResp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		ManifestPath:    filepath.Join(t.TempDir(), "must-not-be-read.hcl"),
		DesiredState:    planSnapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(planSnapshot),
	})
	if planResp.Error != "" {
		t.Fatalf("plan failed with authoritative snapshot: %s", planResp.Error)
	}
	if !planResp.HasChanges {
		t.Fatal("expected snapshot to add resources")
	}
	if planResp.DesiredRevision != desired.Revision {
		t.Fatalf("plan revision = %q, want %q", planResp.DesiredRevision, desired.Revision)
	}

	applySnapshot := marshalDesired(t, desired)
	applyResp := l.handleApplyPlan(&pb.ApplyPlanRequest{
		ManifestPath:    filepath.Join(t.TempDir(), "must-not-be-read.hcl"),
		DesiredState:    applySnapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(applySnapshot),
	})
	if !applyResp.Success {
		t.Fatalf("apply failed: %s", applyResp.Error)
	}
	if applyResp.DesiredRevision != desired.Revision {
		t.Fatalf("apply revision = %q, want %q", applyResp.DesiredRevision, desired.Revision)
	}
	if want := snapshotDigest(applySnapshot); applyResp.SnapshotSha256 != want {
		t.Fatalf("apply snapshot digest = %q, want %q", applyResp.SnapshotSha256, want)
	}
	if node := provider.createdNode("web"); node == nil || node.Image != "caddy:2" {
		t.Fatalf("apply did not use provided snapshot: %#v", node)
	}

	replan := l.handlePlanUpdate(planRequestFor(t, "/does/not/matter.hcl", desired))
	if replan.Error != "" {
		t.Fatalf("replan failed: %s", replan.Error)
	}
	if replan.HasChanges {
		t.Fatalf("expected no-op after applying snapshot, got %#v", replan.Actions)
	}
}

func TestPlanAndApplyBindRevisionToSnapshot(t *testing.T) {
	provider := newRecordingProvider("docker")
	base := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newPlanTestLeader(t, base, provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
			{Name: "web", Image: "caddy:2", DependsOn: []string{"api"}},
		},
	})
	snapshot := marshalDesired(t, desired)
	planResp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	})
	if planResp.Error != "" {
		t.Fatalf("plan failed: %s", planResp.Error)
	}

	mutated := append([]byte(nil), snapshot...)
	mutated = []byte(strings.Replace(string(mutated), "caddy:2", "caddy:3", 1))
	applyResp := l.handleApplyPlan(&pb.ApplyPlanRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    mutated,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(mutated),
	})
	if applyResp.Success || !strings.Contains(applyResp.Error, "revision mismatch") {
		t.Fatalf("apply must reject a mutated snapshot under the planned revision, got %#v", applyResp)
	}
	if node := provider.createdNode("web"); node != nil {
		t.Fatalf("mutated snapshot must not be applied, got node %#v", node)
	}
}

func TestNamedSecretDesiredSnapshotRoundTripSelfValidates(t *testing.T) {
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "HELIOS304-DESIRED-SNAPSHOT-SENTINEL"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  secret "unused" {
    namespace = "other"
    fields    = ["token", "extra"]
  }
  service "api" {
    image = "example/api:1"
    environment = {
      DB_PASSWORD = secret.db.value
    }
  }
}
`)
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}

	desired := model.NewDesiredState(*cluster)
	data := marshalDesired(t, desired)
	if strings.Contains(string(data), "HELIOS304-DESIRED-SNAPSHOT-SENTINEL") {
		t.Fatal("desired state persisted sensitive value material")
	}

	restored, err := model.UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("UnmarshalDesiredState: %v", err)
	}
	if err := validateDesiredSnapshot(restored); err != nil {
		t.Fatalf("named-secret desired snapshot must self-validate: %v", err)
	}
	if restored.Revision != desired.Revision {
		t.Fatalf("revision changed across round trip: got %q, want %q", restored.Revision, desired.Revision)
	}
	if got := restored.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity(); got != "apps/db/default/value" {
		t.Fatalf("structured reference did not survive round trip: %q", got)
	}
}

func TestBuildOnlyNamedSecretDesiredSnapshotRoundTripSelfValidates(t *testing.T) {
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "HELIOS304-BUILD-SNAPSHOT-SENTINEL"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        DB_PASSWORD = secret.db.value
      }
    }
  }
}
`)
	if err != nil {
		t.Fatalf("ParseClusterConfig: %v", err)
	}

	desired := model.NewDesiredState(*cluster)
	data := marshalDesired(t, desired)
	if strings.Contains(string(data), "HELIOS304-BUILD-SNAPSHOT-SENTINEL") {
		t.Fatal("desired state persisted sensitive value material")
	}

	restored, err := model.UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("UnmarshalDesiredState: %v", err)
	}
	if err := validateDesiredSnapshot(restored); err != nil {
		t.Fatalf("build-only named-secret desired snapshot must self-validate: %v", err)
	}
	if restored.Revision != desired.Revision {
		t.Fatalf("revision changed across round trip: got %q, want %q", restored.Revision, desired.Revision)
	}
	rebuilt := restored.ToHCluster()
	if got := rebuilt.Services[0].SecretBuildArgRefs["DB_PASSWORD"].CanonicalIdentity(); got != "apps/db/default/value" {
		t.Fatalf("rebuilt service build-arg ref = %q", got)
	}
	if got := rebuilt.SecretRefs["api"].BuildArgs["DB_PASSWORD"].CanonicalIdentity(); got != "apps/db/default/value" {
		t.Fatalf("rebuilt SecretRefs build-arg ref = %q", got)
	}
}

func TestPlanAndApplyRejectMismatchedRevision(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), newRecordingProvider("docker"))
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	desired := model.NewDesiredState(*genClusterConfig())

	req := planRequestFor(t, "/does/not/matter.hcl", desired)
	req.DesiredRevision = "sha256:stale"
	if resp := l.handlePlanUpdate(req); !strings.Contains(resp.Error, "revision mismatch") {
		t.Fatalf("plan expected revision mismatch, got %q", resp.Error)
	}

	applyReq := applyRequestFor(t, "/does/not/matter.hcl", desired)
	applyReq.DesiredRevision = "sha256:stale"
	if resp := l.handleApplyPlan(applyReq); resp.Success || !strings.Contains(resp.Error, "revision mismatch") {
		t.Fatalf("apply expected revision mismatch, got %#v", resp)
	}
}

func TestHandleApplyPlanProviderFailure(t *testing.T) {
	provider := newRecordingProvider("docker")
	base := &model.HCluster{
		Name:     "test-cluster",
		Services: []model.HService{{Name: "db", Image: "postgres:16"}},
	}
	l := newPlanTestLeader(t, base, provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	provider.AddResource(&infra.FakeResource{
		Name:      "web",
		CreateErr: fmt.Errorf("docker daemon unavailable"),
	})
	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "web", Image: "caddy:2"},
		},
	})

	resp := l.handleApplyPlan(applyRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Success || !strings.Contains(resp.Error, "docker daemon unavailable") {
		t.Fatalf("expected provider apply failure, got %#v", resp)
	}
}

func TestPlanAndApplyRejectSnapshotDigestMismatch(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)
	desired := model.NewDesiredState(model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "api", Image: "nginx:1.27", DependsOn: []string{"db"}},
			{Name: "web", Image: "caddy:2", DependsOn: []string{"api"}},
		},
	})
	snapshot := marshalDesired(t, desired)

	planResp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  strings.Repeat("0", 64),
	})
	if planResp.Error == "" || !strings.Contains(planResp.Error, "digest mismatch") {
		t.Fatalf("plan expected digest mismatch, got %q", planResp.Error)
	}

	applyResp := l.handleApplyPlan(&pb.ApplyPlanRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  strings.Repeat("0", 64),
	})
	if applyResp.Success || !strings.Contains(applyResp.Error, "digest mismatch") {
		t.Fatalf("apply expected digest mismatch, got %#v", applyResp)
	}
	if node := provider.createdNode("web"); node != nil {
		t.Fatalf("digest-mismatched snapshot must not be applied, got %#v", node)
	}
}

func TestHandlePlanUpdateRejectsExpandedSnapshot(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	desired := model.NewDesiredState(*genClusterConfig())
	expanded, err := l.core.PlanUpdate(desired)
	if err != nil {
		t.Fatalf("expand desired: %v", err)
	}
	_ = expanded

	// Mark a valid service-level snapshot as already expanded; the leader must
	// reject it instead of planning expanded resources again.
	raw := marshalDesired(t, desired)
	marked := strings.Replace(string(raw), `"expanded":false`, `"expanded":true`, 1)
	if marked == string(raw) {
		marked = strings.Replace(string(raw), `"resources":`, `"expanded":true,"resources":`, 1)
	}
	resp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    []byte(marked),
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest([]byte(marked)),
	})
	if resp.Error == "" || !strings.Contains(resp.Error, "must be service-level") {
		t.Fatalf("expected expanded snapshot to be rejected, got %q", resp.Error)
	}
}

func TestHandlePlanUpdateRejectsMalformedSnapshot(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), newRecordingProvider("docker"))
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	resp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    []byte(`{"cluster_name":`),
		DesiredRevision: "sha256:anything",
		SnapshotSha256:  snapshotDigest([]byte(`{"cluster_name":`)),
	})
	if resp.Error == "" || !strings.Contains(resp.Error, "not valid JSON") {
		t.Fatalf("expected malformed snapshot error, got %q", resp.Error)
	}
}

func TestPlanAndApplyRejectSnapshotFromAnotherCluster(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	foreign := model.NewDesiredState(model.HCluster{
		Name: "other-cluster",
		Services: []model.HService{
			{Name: "web", Image: "nginx:1.27"},
		},
	})
	foreignSnapshot := marshalDesired(t, foreign)

	planResp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    foreignSnapshot,
		DesiredRevision: foreign.Revision,
		SnapshotSha256:  snapshotDigest(foreignSnapshot),
	})
	if planResp.Error == "" || !strings.Contains(planResp.Error, "cluster identity mismatch") {
		t.Fatalf("plan expected cross-cluster rejection, got %q", planResp.Error)
	}

	applyResp := l.handleApplyPlan(&pb.ApplyPlanRequest{
		ManifestPath:    "/does/not/matter.hcl",
		DesiredState:    foreignSnapshot,
		DesiredRevision: foreign.Revision,
		SnapshotSha256:  snapshotDigest(foreignSnapshot),
	})
	if applyResp.Success || !strings.Contains(applyResp.Error, "cluster identity mismatch") {
		t.Fatalf("apply expected cross-cluster rejection, got %#v", applyResp)
	}
	if node := provider.createdNode("web"); node != nil {
		t.Fatalf("cross-cluster snapshot must not be applied, got node %#v", node)
	}
}

func TestPlanRejectsSnapshotWithForeignClusterID(t *testing.T) {
	l := newPlanTestLeader(t, genClusterConfig(), newRecordingProvider("docker"))
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	desired := model.NewDesiredState(*genClusterConfig())
	desired.ClusterID = model.ClusterID("other-cluster")
	resp := l.handlePlanUpdate(planRequestFor(t, "/does/not/matter.hcl", desired))
	if resp.Error == "" || !strings.Contains(resp.Error, "cluster identity mismatch") {
		t.Fatalf("expected cluster ID mismatch, got %q", resp.Error)
	}
}

func TestPlanManifestOnlyResponseOmitsSnapshotDigest(t *testing.T) {
	provider := newRecordingProvider("docker")
	l := newPlanTestLeader(t, genClusterConfig(), provider)
	electTestLeader(t, l)
	createPlanTestCluster(t, l)

	manifest := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(manifest, []byte(`cluster "test-cluster" {
  service "db" {
    image = "postgres:16"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	resp := l.handlePlanUpdate(&pb.PlanUpdateRequest{ManifestPath: manifest})
	if resp.Error != "" {
		t.Fatalf("manifest-only plan failed: %s", resp.Error)
	}
	if resp.DesiredRevision == "" {
		t.Fatal("manifest-only plan must return the revision it used")
	}
	if resp.SnapshotSha256 != "" {
		t.Fatalf("manifest-only plan must not claim a snapshot digest, got %q", resp.SnapshotSha256)
	}
}

func helios305LeaderCluster(t *testing.T) *model.HCluster {
	t.Helper()
	return helios305LeaderClusterNamed(t, "prod")
}

func helios305LeaderClusterNamed(t *testing.T, clusterName string) *model.HCluster {
	t.Helper()
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "HELIOS305-ENV-7f3a91"
}
cluster "` + clusterName + `" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        BUILD_TOKEN = secret.db.value
      }
    }
    environment = {
      DB_PASSWORD = secret.db.value
    }
  }
}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cluster
}

func newNamedSecretLeaderWithStore(t *testing.T, cluster *model.HCluster, provider *recordingProvider) (*LeaderService, *leaderHydrationStore, *model.DesiredState) {
	t.Helper()
	reg := infra.NewRegistry()
	if err := reg.Register(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	store := &leaderHydrationStore{}
	l, err := NewLeader(t.Context(), LeaderArgs{
		Stub: true,
		Conf: &model.LeaderConfig{Name: "leader-1", ClusterName: cluster.Name},
		CoreArgs: core.CoreArgs{
			Registry:           reg,
			StateStore:         store,
			ResourceStateStore: store,
			LeaderConfigStore:  store,
		},
	})
	if err != nil {
		t.Fatalf("NewLeader: %v", err)
	}
	desired := model.NewDesiredState(*cluster)
	store.desired = desired
	store.resources = &model.ClusterResourceState{
		ClusterID:   model.ClusterID(cluster.Name),
		ClusterName: cluster.Name,
	}
	store.config = model.NewLeaderConfigSnapshot(*cluster, desired.Revision)
	if err := l.Hydrate(t.Context()); err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	electTestLeader(t, l)
	l.core.SetOperationCoordinator(heliosRaft.NewOperationCoordinator(l.raft))
	return l, store, desired
}

func TestLeaderNamedSecretSnapshotPlanApplyFailsClosedBeforeProvider(t *testing.T) {
	cluster := helios305LeaderClusterNamed(t, "test-cluster")
	provider := newRecordingProvider("docker")
	l, store, desired := newNamedSecretLeaderWithStore(t, cluster, provider)
	snapshot := marshalDesired(t, desired)
	assertLeaderNoSecret(t, string(snapshot), "HELIOS305-ENV-7f3a91")

	planResp := l.handlePlanUpdate(&pb.PlanUpdateRequest{
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	})
	if planResp.Error != "" {
		t.Fatalf("plan failed: %s", planResp.Error)
	}
	if !planResp.HasChanges || planResp.DesiredRevision != desired.Revision || planResp.SnapshotSha256 != snapshotDigest(snapshot) {
		t.Fatalf("plan binding = %#v", planResp)
	}
	if len(planResp.Actions) != 1 || planResp.Actions[0].Name != "api" || planResp.Actions[0].Op != "create" {
		t.Fatalf("plan actions = %#v", planResp.Actions)
	}

	applyResp := l.handleApplyPlan(&pb.ApplyPlanRequest{
		DesiredState:    snapshot,
		DesiredRevision: desired.Revision,
		SnapshotSha256:  snapshotDigest(snapshot),
	})
	if applyResp.Success || !strings.Contains(applyResp.Error, "applying plan") {
		t.Fatalf("named refs must fail before provider mutation: %#v", applyResp)
	}
	assertLeaderNoSecret(t, applyResp.Error, "HELIOS305-ENV-7f3a91")
	if provider.createdNode("api") != nil {
		t.Fatal("provider mutated before named-ref rejection")
	}

	ops := l.handleListOperations(&pb.ListOperationsRequest{ClusterName: "test-cluster"}).Operations
	apply := operationByType(ops, model.OpTypeApply)
	if apply == nil {
		t.Fatalf("apply operation missing from history: %#v", ops)
	}
	if apply.Revision != desired.Revision {
		t.Fatalf("operation revision = %q, want %q", apply.Revision, desired.Revision)
	}
	detail := l.handleGetOperation(&pb.GetOperationRequest{OperationId: apply.Id})
	if detail.Error != "" {
		t.Fatalf("GetOperation: %s", detail.Error)
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("marshal operation detail: %v", err)
	}
	assertLeaderNoSecretForms(t, string(encoded), "HELIOS305-ENV-7f3a91")
	if len(detail.Operation.Tasks) != 1 || detail.Operation.Tasks[0].Status != string(model.TaskFailed) {
		t.Fatalf("operation tasks = %#v", detail.Operation.Tasks)
	}

	if store.config == nil || store.desired == nil {
		t.Fatal("apply did not persist desired/leader config")
	}
	configData, err := store.config.Marshal()
	if err != nil {
		t.Fatalf("marshal leader config snapshot: %v", err)
	}
	assertLeaderNoSecretForms(t, string(configData), "HELIOS305-ENV-7f3a91")
	restoredConfig, err := model.UnmarshalLeaderConfigSnapshot(configData)
	if err != nil {
		t.Fatalf("round-trip leader config snapshot: %v", err)
	}
	if err := restoredConfig.Validate("test-cluster"); err != nil {
		t.Fatalf("persisted leader config is invalid: %v", err)
	}
	if len(restoredConfig.Secrets) != 1 || restoredConfig.Secrets[0].Name != "db" {
		t.Fatalf("leader config declarations = %#v", restoredConfig.Secrets)
	}
	if restoredConfig.SecretRefs["api"].Environment["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("leader config env refs = %#v", restoredConfig.SecretRefs)
	}
	if restoredConfig.SecretRefs["api"].BuildArgs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("leader config build refs = %#v", restoredConfig.SecretRefs)
	}
	if store.desired == nil || store.desired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("saved desired lost env ref")
	}
	if store.desired.Resources[0].Service.Build.SecretArgRefs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("saved desired lost build ref")
	}
}

func TestLeaderNamedSecretSnapshotPreservesDeclarationsAndRevision(t *testing.T) {
	cluster := helios305LeaderCluster(t)
	desired := model.NewDesiredState(*cluster)
	data, err := desired.Marshal()
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	if strings.Contains(string(data), "HELIOS305-ENV-7f3a91") {
		t.Fatal("desired state persisted sensitive value")
	}
	restored, err := model.UnmarshalDesiredState(data)
	if err != nil {
		t.Fatalf("unmarshal desired: %v", err)
	}
	if err := validateDesiredSnapshot(restored); err != nil {
		t.Fatalf("validate desired: %v", err)
	}

	snapshot := model.NewLeaderConfigSnapshot(restored.ToHCluster(), restored.Revision)
	configData, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal config snapshot: %v", err)
	}
	assertLeaderNoSecret(t, string(configData), "HELIOS305-ENV-7f3a91")
	configRestored, err := model.UnmarshalLeaderConfigSnapshot(configData)
	if err != nil {
		t.Fatalf("unmarshal config snapshot: %v", err)
	}
	if err := configRestored.Validate("prod"); err != nil {
		t.Fatalf("validate config snapshot: %v", err)
	}
	rebuilt := configRestored.Cluster
	rebuilt.Secrets = append([]model.SecretDeclaration(nil), configRestored.Secrets...)
	rebuilt.SecretRefs = map[string]model.ServiceSecretRefs{}
	for name, refs := range configRestored.SecretRefs {
		rebuilt.SecretRefs[name] = refs
	}
	if model.ConfigRevision(rebuilt) != desired.Revision {
		t.Fatal("restored leader config revision does not match desired")
	}
	if rebuilt.Services[0].SecretEnvRefs["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("restored env ref missing")
	}
	if rebuilt.Services[0].Build.SecretBuildArgRefs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatal("restored build ref missing")
	}
}
