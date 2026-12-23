package core

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
)

const coreSecretSentinel = "helios-test-secret-7f3a91"

type coreResolver struct {
	calls  atomic.Int32
	values map[string]string
}

func (r *coreResolver) Resolve(_ context.Context, ref secret.Reference) (string, error) {
	r.calls.Add(1)
	return r.values[ref.Raw], nil
}

type coreCapturingProvider struct {
	*infra.FakeProvider
	seenEnv  map[string]string
	seenArgs map[string]string
	calls    atomic.Int32
}

func newCoreCapturingProvider() *coreCapturingProvider {
	return &coreCapturingProvider{FakeProvider: infra.NewFakeProvider("docker")}
}

func (p *coreCapturingProvider) Create(ctx context.Context, node *compute.Node) (string, error) {
	p.calls.Add(1)
	p.seenEnv = make(map[string]string, len(node.Env))
	for key, value := range node.Env {
		p.seenEnv[key] = value
	}
	if node.Context != nil {
		p.seenArgs = make(map[string]string, len(node.Context.Args))
		for key, value := range node.Context.Args {
			p.seenArgs[key] = value
		}
	}
	return p.FakeProvider.Create(ctx, node)
}

func coreSecretCluster() *model.HCluster {
	return &model.HCluster{
		Name: "test-cluster",
		Services: []model.HService{{
			Name: "app",
			Build: &model.Build{
				Context: ".", Dockerfile: "Dockerfile",
				Args: map[string]string{"API_TOKEN": "vault:secret/data/build#token"},
			},
			Environment: map[string]string{
				"APP_ENV":     "prod",
				"DB_PASSWORD": "vault:secret/data/db#password",
			},
		}},
	}
}

func newSecretCore(t *testing.T, provider *coreCapturingProvider, store *recordingStateStore, resolver secret.Resolver) CoreService {
	t.Helper()
	reg := infra.NewRegistry()
	if err := reg.Register(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	svc := NewCoreService(t.Context(), CoreArgs{
		Conf:           coreSecretCluster(),
		Registry:       reg,
		SecretResolver: resolver,
		StateStore:     store,
	})
	return svc
}

func TestSecretRedaction_CorePersistsReferencesOnly(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	resolver := &coreResolver{values: map[string]string{
		"vault:secret/data/db#password": coreSecretSentinel,
		"vault:secret/data/build#token": coreSecretSentinel,
	}}
	svc := newSecretCore(t, provider, store, resolver)

	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if provider.seenEnv["DB_PASSWORD"] != coreSecretSentinel {
		t.Fatal("provider did not receive resolved env")
	}
	if provider.seenArgs["API_TOKEN"] != coreSecretSentinel {
		t.Fatal("provider did not receive resolved build arg")
	}

	for name, value := range map[string]any{
		"desired":  svc.DesiredState(),
		"resource": svc.ResourceState(),
		"snapshot": svc.DesiredStateSnapshot(),
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		assertCoreNoSecret(t, string(data), coreSecretSentinel)
	}
	for name, value := range map[string]any{
		"desired":  svc.DesiredState(),
		"snapshot": svc.DesiredStateSnapshot(),
	} {
		data, _ := json.Marshal(value)
		if !strings.Contains(string(data), "vault:secret/data/db#password") {
			t.Fatalf("%s lost vault reference", name)
		}
	}

	for _, desired := range store.desired {
		data, _ := json.Marshal(desired)
		assertCoreNoSecret(t, string(data), coreSecretSentinel)
		if !strings.Contains(string(data), "vault:secret/data/db#password") {
			t.Fatal("saved desired state lost vault reference")
		}
	}
	for _, resources := range store.resources {
		data, _ := json.Marshal(resources)
		assertCoreNoSecret(t, string(data), coreSecretSentinel)
	}
}

func TestSecretRedaction_CoreResolverRequired(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	svc := newSecretCore(t, provider, store, nil)

	if err := svc.CreateCluster(t.Context()); err == nil {
		t.Fatal("expected resolver failure")
	}
	if provider.calls.Load() != 0 {
		t.Fatal("provider called without resolver")
	}
	for _, desired := range store.desired {
		data, _ := json.Marshal(desired)
		assertCoreNoSecret(t, string(data), coreSecretSentinel)
	}
}

func TestSecretRedaction_CoreSetterInstallsResolver(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	svc := newSecretCore(t, provider, store, nil)
	resolver := &coreResolver{values: map[string]string{
		"vault:secret/data/db#password": coreSecretSentinel,
		"vault:secret/data/build#token": coreSecretSentinel,
	}}
	svc.SetSecretResolver(resolver)
	if svc.SecretResolver() != resolver {
		t.Fatal("setter did not install resolver")
	}
	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	if provider.seenEnv["DB_PASSWORD"] != coreSecretSentinel {
		t.Fatal("setter-installed resolver was not used")
	}
}

func assertCoreNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, value := range secrets {
		if value != "" && strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}
