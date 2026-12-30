package infra

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
)

const execSecretSentinel = "helios-test-secret-7f3a91"

type countingResolver struct {
	calls  atomic.Int32
	values map[string]string
	err    error
}

func (r *countingResolver) Resolve(_ context.Context, ref secret.Reference) (string, error) {
	r.calls.Add(1)
	if r.err != nil {
		return "", r.err
	}
	if value, ok := r.values[ref.Raw]; ok {
		return value, nil
	}
	return "", fmt.Errorf("reference %s#%s not found", ref.Path, ref.Field)
}

func secretPlanForAction(t *testing.T, resource model.DesiredResource) *InfraPlan {
	t.Helper()
	desired := &model.DesiredState{
		SchemaVersion: 1,
		ClusterID:     model.ClusterID("prod"),
		ClusterName:   "prod",
		Revision:      "rev-secret",
		Resources:     []model.DesiredResource{resource},
	}
	current := &model.ClusterResourceState{ClusterName: "prod"}
	return NewInfraPlanner().Plan(desired, current, nil)
}

func TestSecretRedaction_ResolvesOnlyAtExecutionBoundary(t *testing.T) {
	resolver := &countingResolver{values: map[string]string{
		"vault:secret/data/db#password": execSecretSentinel,
		"vault:secret/data/build#token": execSecretSentinel,
	}}
	var captured *compute.Node
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			captured = n
			return "id-app", nil
		},
	}
	executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))

	plan := secretPlanForAction(t, model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image: "nginx",
			Environment: map[string]string{
				"APP_ENV":     "prod",
				"DB_PASSWORD": "vault:secret/data/db#password",
			},
			Build: &model.BuildSpec{
				Context: ".", Dockerfile: "Dockerfile",
				Args: map[string]string{"BUILD_TOKEN": "vault:secret/data/build#token"},
			},
		},
	})

	state := &model.ClusterResourceState{ClusterName: "prod"}
	result := executor.Execute(t.Context(), plan, state)
	if result.HasFailures() {
		t.Fatal("execution failed")
	}
	if captured == nil {
		t.Fatal("provider was not called")
	}
	if captured.Env["DB_PASSWORD"] != execSecretSentinel {
		t.Fatal("provider did not receive resolved env value")
	}
	if captured.Context == nil || captured.Context.Args["BUILD_TOKEN"] != execSecretSentinel {
		t.Fatal("provider did not receive resolved build arg")
	}
	if captured.Env["APP_ENV"] != "prod" {
		t.Fatal("ordinary env was modified")
	}
	if got := resolver.calls.Load(); got != 2 {
		t.Fatalf("resolver calls = %d, want 2", got)
	}

	action := plan.Actions[0]
	if action.Desired.Service.Environment["DB_PASSWORD"] != "vault:secret/data/db#password" {
		t.Fatal("plan desired state was mutated with resolved secret")
	}
	if action.Desired.Service.Build.Args["BUILD_TOKEN"] != "vault:secret/data/build#token" {
		t.Fatal("plan build args were mutated with resolved secret")
	}

	for name, value := range map[string]any{
		"plan":             plan,
		"cluster state":    state,
		"execution result": result,
	} {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if strings.Contains(string(data), execSecretSentinel) {
			t.Fatalf("resolved secret leaked into %s", name)
		}
	}
}

func TestSecretRedaction_ProviderErrorDoesNotLeakResolvedSecret(t *testing.T) {
	resolver := &countingResolver{values: map[string]string{
		"vault:secret/data/db#password": execSecretSentinel,
	}}
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			return "", fmt.Errorf("auth failed for %s", execSecretSentinel)
		},
	}
	executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
	plan := secretPlanForAction(t, model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:       "nginx",
			Environment: map[string]string{"DB_PASSWORD": "vault:secret/data/db#password"},
		},
	})
	state := &model.ClusterResourceState{ClusterName: "prod"}
	result, op := NewOperationExecutor(executor).ExecuteWithOperation(t.Context(), plan, state, model.OpTypeApply)

	if result.Results[0].Success {
		t.Fatal("expected provider failure")
	}
	for _, text := range map[string]string{
		"result":     result.Results[0].Error,
		"operation":  op.Error,
		"task":       op.Tasks[0].Error,
		"serialized": mustJSON(t, op),
	} {
		assertExecNoSecret(t, text, execSecretSentinel)
	}
	for name, text := range map[string]string{
		"result":     result.Results[0].Error,
		"task":       op.Tasks[0].Error,
		"serialized": mustJSON(t, op),
	} {
		if !strings.Contains(text, secret.Marker) {
			t.Fatalf("expected redaction marker in %s", name)
		}
	}
}

func TestSecretRedaction_NoResolverFailsBeforeProvider(t *testing.T) {
	var calls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			calls.Add(1)
			return "id-app", nil
		},
	}
	executor := NewPlanExecutor(newExecRC(provider))
	plan := secretPlanForAction(t, model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:       "nginx",
			Environment: map[string]string{"DB_PASSWORD": "vault:secret/data/db#password"},
		},
	})
	result := executor.Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "prod"})

	if result.Results[0].Success {
		t.Fatal("expected missing resolver failure")
	}
	if calls.Load() != 0 {
		t.Fatal("provider called before resolver validation")
	}
	assertExecNoSecret(t, result.Results[0].Error, execSecretSentinel)
	if !strings.Contains(result.Results[0].Error, "DB_PASSWORD") {
		t.Fatal("error must identify key")
	}
}

func TestSecretRedaction_LiteralNeverReachesProvider(t *testing.T) {
	for _, value := range []string{execSecretSentinel, secret.Marker} {
		t.Run(value, func(t *testing.T) {
			var calls atomic.Int32
			provider := &execProvider{
				name:  "docker",
				types: []compute.ResourceType{compute.ResContainer},
				createFn: func(_ context.Context, n *compute.Node) (string, error) {
					calls.Add(1)
					return "id-app", nil
				},
			}
			resolver := &countingResolver{values: map[string]string{}}
			executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
			desired := &model.DesiredState{
				SchemaVersion: 2,
				ClusterID:     model.ClusterID("prod"),
				ClusterName:   "prod",
				Secrets: []model.SecretDeclaration{{
					Name: "db", Namespace: "apps", Fields: []string{"password"},
					Ref: model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
				}},
				Resources: []model.DesiredResource{{
					ID:       model.ResourceID{Cluster: "prod", Name: "app"},
					Provider: "docker",
					Service: model.ServiceSpec{
						Image:         "nginx",
						Environment:   map[string]string{"DB_PASSWORD": "secret.db.password"},
						SecretEnvRefs: map[string]model.SecretRef{"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"}},
					},
				}},
			}
			desired.Revision = model.ConfigRevision(desired.ToHCluster())
			desired.Resources[0].Service.Environment["DB_PASSWORD"] = value
			plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
			if plan.Err == nil {
				t.Fatal("planner accepted literal/redacted secret")
			}
			result := executor.Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "prod"})

			if len(result.Results) != 0 {
				t.Fatalf("invalid plan produced results: %#v", result.Results)
			}
			if calls.Load() != 0 {
				t.Fatal("provider received literal/redacted secret")
			}
			assertExecNoSecret(t, plan.Err.Error(), execSecretSentinel)
		})
	}
}

func TestSecretRedaction_BuildArgsResolvedWithoutWriteback(t *testing.T) {
	resolver := &countingResolver{values: map[string]string{
		"vault:secret/data/build#token": execSecretSentinel,
	}}
	var captured *compute.Node
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			captured = n
			return "id-app", nil
		},
	}
	executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
	plan := secretPlanForAction(t, model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "app"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Build: &model.BuildSpec{
				Context: ".", Dockerfile: "Dockerfile",
				Args: map[string]string{"API_TOKEN": "vault:secret/data/build#token"},
			},
		},
	})
	state := &model.ClusterResourceState{ClusterName: "prod"}
	result := executor.Execute(t.Context(), plan, state)
	if result.HasFailures() {
		t.Fatal("execution failed")
	}
	if captured.Context.Args["API_TOKEN"] != execSecretSentinel {
		t.Fatal("provider did not receive resolved build arg")
	}
	if plan.Actions[0].Desired.Service.Build.Args["API_TOKEN"] != "vault:secret/data/build#token" {
		t.Fatal("resolved build arg written back to plan")
	}
	data, err := state.Marshal()
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	assertExecNoSecret(t, string(data), execSecretSentinel)
}

func TestSecretFailClosed_PlanRejectsInvalidStates(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*model.DesiredState)
	}{
		{"literal env", func(ds *model.DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "HELIOS305-ENV-7f3a91"
		}},
		{"redacted marker env", func(ds *model.DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = secret.Marker
		}},
		{"malformed vault", func(ds *model.DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "vault:broken"
		}},
		{"ref mismatch", func(ds *model.DesiredState) {
			ds.Resources[0].Service.Environment["DB_PASSWORD"] = "secret.db.token"
		}},
		{"undeclared ref", func(ds *model.DesiredState) {
			ds.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"] = model.SecretRef{Namespace: "apps", Name: "missing", Field: "password"}
		}},
		{"build literal", func(ds *model.DesiredState) {
			ds.Resources[0].Service.Build = &model.BuildSpec{
				Context: ".", Dockerfile: "Dockerfile",
				Args: map[string]string{"API_TOKEN": "HELIOS305-BUILD-9c4e28"},
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			desired := &model.DesiredState{
				SchemaVersion: 2,
				ClusterID:     model.ClusterID("prod"),
				ClusterName:   "prod",
				Secrets: []model.SecretDeclaration{{
					Name: "db", Namespace: "apps", Fields: []string{"password", "token"},
					Ref:        model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
					References: []model.SecretRef{{Namespace: "apps", Name: "db", Field: "password"}, {Namespace: "apps", Name: "db", Field: "token"}},
				}},
				Resources: []model.DesiredResource{{
					ID:       model.ResourceID{Cluster: "prod", Name: "app"},
					Provider: "docker",
					Service: model.ServiceSpec{
						Image:       "nginx",
						Environment: map[string]string{"DB_PASSWORD": "secret.db.password"},
						SecretEnvRefs: map[string]model.SecretRef{
							"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
						},
					},
				}},
			}
			desired.Revision = model.ConfigRevision(desired.ToHCluster())
			tc.mutate(desired)
			plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
			if plan.Err == nil {
				t.Fatal("planner accepted invalid secret state")
			}
			if plan.HasChanges() {
				t.Fatal("invalid plan must not contain mutating actions")
			}
		})
	}
}

func TestSecretFailClosed_ExecutorDoesNotCallProviderForInvalidPlan(t *testing.T) {
	var calls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			calls.Add(1)
			return "id-app", nil
		},
	}
	executor := NewPlanExecutor(newExecRC(provider))
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{{
			ResourceName: "app",
			ResourceID:   model.ResourceID{Cluster: "prod", Name: "app"},
			Provider:     "docker",
			Op:           InfraOpCreate,
			Desired: &model.DesiredResource{
				ID:       model.ResourceID{Cluster: "prod", Name: "app"},
				Provider: "docker",
				Service: model.ServiceSpec{
					Image:       "nginx",
					Environment: map[string]string{"DB_PASSWORD": "HELIOS305-ENV-7f3a91"},
				},
			},
		}},
	}
	result := executor.Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "prod"})
	if calls.Load() != 0 {
		t.Fatal("provider called for invalid plan")
	}
	if len(result.Results) == 0 || result.Results[0].Success {
		t.Fatalf("invalid execution result = %#v", result.Results)
	}
	assertExecNoSecret(t, result.Results[0].Error, "HELIOS305-ENV-7f3a91")
}

func TestSecretFailClosed_NamedRefsNotPassedToLegacyResolver(t *testing.T) {
	resolver := &countingResolver{values: map[string]string{}}
	var calls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			calls.Add(1)
			return "id-app", nil
		},
	}
	executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
	plan := &InfraPlan{
		ClusterName: "prod",
		DesiredRev:  "rev1",
		Actions: []InfraAction{{
			ResourceName: "app",
			ResourceID:   model.ResourceID{Cluster: "prod", Name: "app"},
			Provider:     "docker",
			Op:           InfraOpCreate,
			Desired: &model.DesiredResource{
				ID:       model.ResourceID{Cluster: "prod", Name: "app"},
				Provider: "docker",
				Service: model.ServiceSpec{
					Image:       "nginx",
					Environment: map[string]string{"DB_PASSWORD": "secret.db.password"},
					SecretEnvRefs: map[string]model.SecretRef{
						"DB_PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
					},
				},
			},
		}},
	}
	result := executor.Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "prod"})
	if calls.Load() != 0 || resolver.calls.Load() != 0 {
		t.Fatalf("provider calls=%d resolver calls=%d, expected zero", calls.Load(), resolver.calls.Load())
	}
	if len(result.Results) == 0 || result.Results[0].Success {
		t.Fatalf("named refs must not execute in HELIOS-305: %#v", result.Results)
	}
}

func TestSecretFailClosed_ProviderPropertyContainers(t *testing.T) {
	desired := &model.DesiredState{
		SchemaVersion: 2,
		ClusterName:   "prod",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "app"},
			Provider: "docker",
			Properties: map[string]any{
				"credentials": []any{map[string]any{"value": "HELIOS305-MAP-2d71f4"}},
			},
			Service: model.ServiceSpec{Image: "nginx"},
		}},
	}
	desired.Revision = model.ConfigRevision(desired.ToHCluster())
	plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if plan.Err != nil {
		t.Fatalf("ordinary literal property should remain redacted, not rejected: %v", plan.Err)
	}
	data := mustJSON(t, plan)
	assertExecNoSecret(t, data, "HELIOS305-MAP-2d71f4")

	for _, value := range []any{
		map[string]any{"password": map[string]any{"value": secret.Marker}},
		map[string]any{"credentials": []any{map[string]any{"value": "vault:broken"}}},
		map[string]any{"auth": map[string]string{"value": "secret.db.password"}},
	} {
		desired.Resources[0].Properties = value.(map[string]any)
		plan = NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
		if plan.Err == nil {
			t.Fatalf("planner accepted invalid properties %#v", value)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(data)
}

func assertExecNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, value := range secrets {
		if value != "" && strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}
