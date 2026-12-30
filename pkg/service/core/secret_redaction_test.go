package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
)

const (
	coreSecretSentinel      = "helios-test-secret-7f3a91"
	coreBuildSecretSentinel = "helios-test-build-secret-91b7c2"
)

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
	seenEnv   map[string]string
	seenArgs  map[string]string
	calls     atomic.Int32
	createErr func(*compute.Node) error
	startErr  func(*compute.Node) error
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
	if p.createErr != nil {
		return "", p.createErr(node)
	}
	return p.FakeProvider.Create(ctx, node)
}

func (p *coreCapturingProvider) Start(ctx context.Context, node *compute.Node) error {
	if p.startErr != nil {
		return p.startErr(node)
	}
	return p.FakeProvider.Start(ctx, node)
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

func TestSecretRedaction_CreateAndStartNodeResolvesAtBoundary(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	resolver := &coreResolver{values: map[string]string{
		"vault:secret/data/db#password": coreSecretSentinel,
		"vault:secret/data/build#token": coreSecretSentinel,
	}}
	svc := newSecretCore(t, provider, store, resolver)
	original := svc.conf.Services[0]

	node, err := svc.CreateAndStartNode(t.Context(), original, "helios-test-cluster")
	if err != nil {
		t.Fatalf("CreateAndStartNode: %v", err)
	}
	if node == nil {
		t.Fatal("expected created node")
	}
	if provider.seenEnv["DB_PASSWORD"] != coreSecretSentinel {
		t.Fatal("provider did not receive resolved env")
	}
	if provider.seenArgs["API_TOKEN"] != coreSecretSentinel {
		t.Fatal("provider did not receive resolved build arg")
	}
	if resolver.calls.Load() != 2 {
		t.Fatalf("resolver calls = %d, want 2", resolver.calls.Load())
	}
	if original.Environment["DB_PASSWORD"] != "vault:secret/data/db#password" {
		t.Fatal("resolved env written back to source service")
	}
	if original.Build.Args["API_TOKEN"] != "vault:secret/data/build#token" {
		t.Fatal("resolved build args written back to source service")
	}
}

func TestSecretRedaction_CreateAndStartNodeRejectsLiteralAlias(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	svc := newSecretCore(t, provider, store, &coreResolver{values: map[string]string{}})
	svc.conf.Services[0].Environment = map[string]string{"DB_PASS": coreSecretSentinel}
	svc.conf.Services[0].Build = nil

	_, err := svc.CreateAndStartNode(t.Context(), svc.conf.Services[0], "helios-test-cluster")
	if err == nil {
		t.Fatal("expected literal secret rejection")
	}
	assertCoreNoSecret(t, err.Error(), coreSecretSentinel)
	if !strings.Contains(err.Error(), "DB_PASS") {
		t.Fatal("error must identify sensitive key")
	}
	if provider.calls.Load() != 0 {
		t.Fatal("provider called with literal sensitive value")
	}
}

func TestSecretRedaction_CreateAndStartNodeProviderErrorsRedacted(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*coreCapturingProvider)
		wantNode  bool
	}{
		{
			name: "create",
			configure: func(provider *coreCapturingProvider) {
				provider.createErr = func(node *compute.Node) error {
					return fmt.Errorf("provider create echoed env=%s build-arg=%s",
						node.Env["DB_PASSWORD"], node.Context.Args["API_TOKEN"])
				}
			},
		},
		{
			name: "start",
			configure: func(provider *coreCapturingProvider) {
				provider.startErr = func(node *compute.Node) error {
					return fmt.Errorf("provider start echoed env=%s build-arg=%s",
						node.Env["DB_PASSWORD"], node.Context.Args["API_TOKEN"])
				}
			},
			wantNode: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := newCoreCapturingProvider()
			resolver := &coreResolver{values: map[string]string{
				"vault:secret/data/db#password": coreSecretSentinel,
				"vault:secret/data/build#token": coreBuildSecretSentinel,
			}}
			svc := newSecretCore(t, provider, &recordingStateStore{}, resolver)
			tc.configure(provider)

			node, err := svc.CreateAndStartNode(t.Context(), svc.conf.Services[0], "helios-test-cluster")
			if err == nil {
				t.Fatal("expected provider failure")
			}
			if (node != nil) != tc.wantNode {
				t.Fatalf("node presence = %v, want %v", node != nil, tc.wantNode)
			}
			assertCoreNoSecret(t, err.Error(), coreSecretSentinel, coreBuildSecretSentinel)
			if !strings.Contains(err.Error(), secret.Marker) {
				t.Fatalf("expected redaction marker in %q", err.Error())
			}
		})
	}
}

func TestSecretRedaction_HealthMonitorRestartProviderErrorsRedacted(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*coreCapturingProvider)
	}{
		{
			name: "create",
			configure: func(provider *coreCapturingProvider) {
				provider.createErr = func(node *compute.Node) error {
					return fmt.Errorf("provider create echoed env=%s build-arg=%s",
						node.Env["DB_PASSWORD"], node.Context.Args["API_TOKEN"])
				}
			},
		},
		{
			name: "start",
			configure: func(provider *coreCapturingProvider) {
				provider.startErr = func(node *compute.Node) error {
					return fmt.Errorf("provider start echoed env=%s build-arg=%s",
						node.Env["DB_PASSWORD"], node.Context.Args["API_TOKEN"])
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := newCoreCapturingProvider()
			resolver := &coreResolver{values: map[string]string{
				"vault:secret/data/db#password": coreSecretSentinel,
				"vault:secret/data/build#token": coreBuildSecretSentinel,
			}}
			svc := newSecretCore(t, provider, &recordingStateStore{}, resolver)
			svc.conf.Services[0].Restart = string(compute.RestartAlways)
			if err := svc.CreateCluster(t.Context()); err != nil {
				t.Fatalf("CreateCluster: %v", err)
			}
			tc.configure(provider)
			svc.SetHealthQuerier(&healthQuerierStub{unhealthy: map[string]bool{"app": true}})

			var logs strings.Builder
			previous := log.Writer()
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(previous) })

			hm := NewHealthMonitor(&svc, 50*time.Millisecond)
			err := hm.check(t.Context())
			if err == nil {
				t.Fatal("expected provider failure")
			}
			assertCoreNoSecret(t, err.Error(), coreSecretSentinel, coreBuildSecretSentinel)
			assertCoreNoSecret(t, logs.String(), coreSecretSentinel, coreBuildSecretSentinel)
			if !strings.Contains(err.Error(), secret.Marker) {
				t.Fatalf("expected redaction marker in %q", err.Error())
			}
			if !strings.Contains(logs.String(), secret.Marker) {
				t.Fatalf("expected redaction marker in health logs %q", logs.String())
			}
		})
	}
}

func TestSecretRedaction_HealthMonitorRestartResolvesAtBoundary(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	resolver := &coreResolver{values: map[string]string{
		"vault:secret/data/db#password": coreSecretSentinel,
		"vault:secret/data/build#token": coreSecretSentinel,
	}}
	svc := newSecretCore(t, provider, store, resolver)
	svc.conf.Services[0].Restart = string(compute.RestartAlways)
	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	resolver.calls.Store(0)
	provider.calls.Store(0)
	svc.SetHealthQuerier(&healthQuerierStub{unhealthy: map[string]bool{"app": true}})

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	if err := hm.check(t.Context()); err != nil {
		t.Fatalf("health check: %v", err)
	}
	if provider.calls.Load() == 0 {
		t.Fatal("health restart did not create replacement")
	}
	if provider.seenEnv["DB_PASSWORD"] != coreSecretSentinel {
		t.Fatalf("restarted provider env was not resolved: %#v", provider.seenEnv)
	}
	if provider.seenArgs["API_TOKEN"] != coreSecretSentinel {
		t.Fatalf("restarted provider build args were not resolved: %#v", provider.seenArgs)
	}
	if resolver.calls.Load() != 2 {
		t.Fatalf("resolver calls on restart = %d, want 2", resolver.calls.Load())
	}
	if svc.conf.Services[0].Environment["DB_PASSWORD"] != "vault:secret/data/db#password" {
		t.Fatal("health restart wrote resolved env back to service config")
	}
	if svc.conf.Services[0].Build.Args["API_TOKEN"] != "vault:secret/data/build#token" {
		t.Fatal("health restart wrote resolved build args back to service config")
	}
}

func TestSecretRedaction_HealthMonitorRestartRejectsLiteralAlias(t *testing.T) {
	provider := newCoreCapturingProvider()
	store := &recordingStateStore{}
	resolver := &coreResolver{values: map[string]string{
		"vault:secret/data/db#password": coreSecretSentinel,
		"vault:secret/data/build#token": coreSecretSentinel,
	}}
	svc := newSecretCore(t, provider, store, resolver)
	svc.conf.Services[0].Restart = string(compute.RestartAlways)
	if err := svc.CreateCluster(t.Context()); err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	svc.conf.Services[0].Environment = map[string]string{"AUTH": coreSecretSentinel}
	svc.conf.Services[0].Build = nil
	resolver.calls.Store(0)
	provider.calls.Store(0)
	svc.SetHealthQuerier(&healthQuerierStub{unhealthy: map[string]bool{"app": true}})

	hm := NewHealthMonitor(&svc, 50*time.Millisecond)
	err := hm.check(t.Context())
	if err == nil {
		t.Fatal("expected literal secret rejection")
	}
	assertCoreNoSecret(t, err.Error(), coreSecretSentinel)
	if !strings.Contains(err.Error(), "AUTH") {
		t.Fatal("error must identify sensitive key")
	}
	if provider.calls.Load() != 0 {
		t.Fatal("provider called with literal sensitive value")
	}
}

func assertCoreNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	assertCoreNoSecretForms(t, text, secrets...)
}

func assertCoreNoSecretForms(t *testing.T, text string, secrets ...string) {
	t.Helper()
	forms := map[string]bool{}
	for _, value := range secrets {
		if value == "" {
			continue
		}
		forms[value] = true
		forms[base64.StdEncoding.EncodeToString([]byte(value))] = true
		forms[base64.RawURLEncoding.EncodeToString([]byte(value))] = true
		forms[url.QueryEscape(value)] = true
		forms[url.PathEscape(value)] = true
		encoded, _ := json.Marshal(value)
		forms[string(encoded)] = true
		forms[strings.Trim(string(encoded), `"`)] = true
	}
	for form := range forms {
		if form != "" && strings.Contains(text, form) {
			t.Fatalf("secret leaked in form %q", form)
		}
	}
}

func helios305CoreDesired(t *testing.T, sentinel string) *model.DesiredState {
	t.Helper()
	cluster, err := model.ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + sentinel + `"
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
	return model.NewDesiredState(*cluster)
}

func assertCore305SnapshotMetadata(t *testing.T, snapshot *model.LeaderConfigSnapshot, sentinel string) {
	t.Helper()
	if snapshot == nil {
		t.Fatal("missing leader config snapshot")
	}
	if len(snapshot.Secrets) != 1 || snapshot.Secrets[0].Name != "db" {
		t.Fatalf("snapshot declarations = %#v", snapshot.Secrets)
	}
	if snapshot.SecretRefs["api"].Environment["DB_PASSWORD"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("snapshot env refs = %#v", snapshot.SecretRefs)
	}
	if snapshot.SecretRefs["api"].BuildArgs["BUILD_TOKEN"].CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("snapshot build refs = %#v", snapshot.SecretRefs)
	}
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	serialized := string(data)
	assertCoreNoSecret(t, serialized, sentinel)
	if !strings.Contains(serialized, `"secrets"`) || !strings.Contains(serialized, `"secret_refs"`) {
		t.Fatalf("snapshot omitted explicit metadata: %s", serialized)
	}
	for _, form := range []string{
		"HELIOS305-ENV-7f3a91",
		"SEVMSLDMzMDVFTlYtN2YzYTkx",
		"SEVMSLDMzMDVFTlYtN2YzYTkx",
		"HELIOS305%2DENV%2D7f3a91",
	} {
		if form != "" && strings.Contains(serialized, form) {
			t.Fatalf("snapshot contains encoded sentinel %q", form)
		}
	}
}

func TestCorePersistLeaderConfigSnapshotForDesiredKeepsSecretMetadata(t *testing.T) {
	const sentinel = "HELIOS305-ENV-7f3a91"
	desired := helios305CoreDesired(t, sentinel)
	store := &recordingStateStore{}
	svc := clusterWithStore(newTestProvider(), store)

	if err := svc.PersistLeaderConfigSnapshotForDesired(desired); err != nil {
		t.Fatalf("PersistLeaderConfigSnapshotForDesired: %v", err)
	}
	assertCore305SnapshotMetadata(t, store.config, sentinel)
	if len(svc.conf.Secrets) != 1 || svc.conf.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatalf("in-memory config lost metadata: %#v %#v", svc.conf.Secrets, svc.conf.SecretRefs)
	}
	if model.ConfigRevision(*svc.conf) != desired.Revision {
		t.Fatal("in-memory config revision does not match desired")
	}
}

func TestCorePersistLeaderConfigHandoffKeepsSecretMetadata(t *testing.T) {
	const sentinel = "HELIOS305-BUILD-9c4e28"
	desired := helios305CoreDesired(t, sentinel)
	store := &recordingStateStore{}
	svc := clusterWithStore(newTestProvider(), store)

	if err := svc.PersistLeaderConfigHandoff(desired, store); err != nil {
		t.Fatalf("PersistLeaderConfigHandoff: %v", err)
	}
	assertCore305SnapshotMetadata(t, store.config, sentinel)
	if svc.conf.Secrets[0].Namespace != "apps" {
		t.Fatal("handoff config lost declarations")
	}
}

func TestCoreSetLeaderConfigForDesiredKeepsSecretMetadataWithoutSharing(t *testing.T) {
	desired := helios305CoreDesired(t, "HELIOS305-MAP-2d71f4")
	store := &recordingStateStore{}
	svc := clusterWithStore(newTestProvider(), store)
	svc.setLeaderConfigForDesired(desired)

	svc.conf.Secrets[0].Fields[0] = "changed"
	svc.conf.SecretRefs["api"].Environment["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	svc.conf.Services[0].SecretEnvRefs["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if desired.Secrets[0].Fields[0] != "value" {
		t.Fatal("handoff shared declaration fields with desired")
	}
	if desired.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatal("handoff shared aggregate refs with desired")
	}
	if desired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("handoff shared service refs with desired")
	}
}

func TestMergeRuntimeConfigRestoresSecretMetadataFromDesired(t *testing.T) {
	desired := helios305CoreDesired(t, "HELIOS305-ENV-7f3a91")
	stored := model.HCluster{
		Name: "prod",
		Services: []model.HService{{
			Name:  "api",
			Image: "example/api:1",
			Environment: map[string]string{
				"DB_PASSWORD": "[REDACTED]",
			},
		}},
	}
	effective := mergeRuntimeConfig(stored, desired)
	if len(effective.Secrets) != 1 || effective.Secrets[0].Name != "db" {
		t.Fatalf("merged declarations = %#v", effective.Secrets)
	}
	if effective.SecretRefs["api"].BuildArgs["BUILD_TOKEN"].Name != "db" {
		t.Fatalf("merged aggregate refs = %#v", effective.SecretRefs)
	}
	svc := effective.Services[0]
	if svc.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatalf("merged service env refs = %#v", svc.SecretEnvRefs)
	}
	if svc.Build == nil || svc.Build.SecretBuildArgRefs["BUILD_TOKEN"].Name != "db" {
		t.Fatalf("merged service build refs = %#v", svc.SecretBuildArgRefs)
	}
	if model.ConfigRevision(effective) != desired.Revision {
		t.Fatal("merged config revision does not match desired")
	}
	data, err := json.Marshal(effective)
	if err != nil {
		t.Fatalf("marshal merged config: %v", err)
	}
	assertCoreNoSecret(t, string(data), "HELIOS305-ENV-7f3a91")
}
