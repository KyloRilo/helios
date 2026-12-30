package infra

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func reviewNonSensitiveNamedEnvDesired() *model.DesiredState {
	return model.NewDesiredState(model.HCluster{
		Name: "prod",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"password"},
			Ref:        model.SecretRef{Namespace: "apps", Name: "db", Field: "password"},
			References: []model.SecretRef{{Namespace: "apps", Name: "db", Field: "password"}},
		}},
		Services: []model.HService{{
			Name:          "api",
			Image:         "nginx",
			Environment:   map[string]string{"PUBLIC": "secret.db.password"},
			SecretEnvRefs: map[string]model.SecretRef{"PUBLIC": {Namespace: "apps", Name: "db", Field: "password"}},
		}},
	})
}

func reviewNonSensitiveNamedBuildDesired() *model.DesiredState {
	return model.NewDesiredState(model.HCluster{
		Name: "prod",
		Secrets: []model.SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"token"},
			Ref:        model.SecretRef{Namespace: "apps", Name: "db", Field: "token"},
			References: []model.SecretRef{{Namespace: "apps", Name: "db", Field: "token"}},
		}},
		Services: []model.HService{{
			Name: "api",
			Build: &model.Build{
				Context: ".", Dockerfile: "Dockerfile",
				Args:               map[string]string{"PUBLIC": "secret.db.token"},
				SecretBuildArgRefs: map[string]model.SecretRef{"PUBLIC": {Namespace: "apps", Name: "db", Field: "token"}},
			},
			SecretBuildArgRefs: map[string]model.SecretRef{"PUBLIC": {Namespace: "apps", Name: "db", Field: "token"}},
		}},
	})
}

func TestReview_NonSensitiveNamedRefsNeverReachProvider(t *testing.T) {
	cases := []struct {
		name    string
		desired *model.DesiredState
		kind    string
	}{
		{name: "environment", desired: reviewNonSensitiveNamedEnvDesired(), kind: "environment"},
		{name: "build arg", desired: reviewNonSensitiveNamedBuildDesired(), kind: "build arg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolver := &countingResolver{values: map[string]string{}}
			var providerCalls atomic.Int32
			provider := &execProvider{
				name:  "docker",
				types: []compute.ResourceType{compute.ResContainer},
				createFn: func(_ context.Context, _ *compute.Node) (string, error) {
					providerCalls.Add(1)
					return "id-app", nil
				},
			}
			executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
			state := &model.ClusterResourceState{ClusterName: "prod"}
			plan := NewInfraPlanner().Plan(tc.desired, state, nil)
			if plan.Err != nil {
				t.Fatalf("persistence-only named refs must remain plannable until #306: %v", plan.Err)
			}

			result := executor.Execute(t.Context(), plan, state)

			if providerCalls.Load() != 0 {
				t.Fatalf("provider called %d times with a named ref under a non-sensitive key", providerCalls.Load())
			}
			if resolver.calls.Load() != 0 {
				t.Fatalf("legacy resolver called %d times for a named ref", resolver.calls.Load())
			}
			if !result.HasFailures() || len(result.Results) != 1 {
				t.Fatalf("execution must fail closed for named refs: %#v", result.Results)
			}
			if !strings.Contains(result.Results[0].Error, "PUBLIC") {
				t.Fatalf("error must identify the rejected key: %q", result.Results[0].Error)
			}
		})
	}
}

func TestReview_ProviderBoundCompositePropertiesNeverLeak(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "map of slices of maps", value: func(v string) any {
			return map[string][]map[string]any{"items": {{"password": v}}}
		}},
		{name: "map of maps of string slices", value: func(v string) any {
			return map[string]map[string][]string{"items": {"password": {v}}}
		}},
		{name: "slice of maps of slices", value: func(v string) any {
			return []map[string][]any{{"password": {v}}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := model.NewDesiredState(model.HCluster{
				Name:     "prod",
				Services: []model.HService{{Name: "api", Image: "nginx"}},
			})
			ds.Resources[0].Properties = map[string]any{"credentials": tc.value(sentinel)}
			ds.Revision = model.ConfigRevision(ds.ToHCluster())
			var captured *compute.Node
			provider := &execProvider{
				name:  "docker",
				types: []compute.ResourceType{compute.ResContainer},
				createFn: func(_ context.Context, n *compute.Node) (string, error) {
					captured = n
					return "id-app", nil
				},
			}
			plan := NewInfraPlanner().Plan(ds, &model.ClusterResourceState{ClusterName: "prod"}, nil)
			if plan.Err != nil {
				t.Fatalf("ordinary literal property should remain redacted: %v", plan.Err)
			}
			planJSON := mustJSON(t, plan)
			if strings.Contains(planJSON, sentinel) {
				t.Fatalf("plan leaked raw composite property: %s", planJSON)
			}
			result := NewPlanExecutor(newExecRC(provider)).Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "prod"})
			if result.HasFailures() {
				t.Fatalf("execution failed: %#v", result.Results)
			}
			if captured == nil {
				t.Fatal("provider was not called")
			}
			providerJSON, err := json.Marshal(captured)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(providerJSON), sentinel) {
				t.Fatalf("provider received raw composite property: %s", providerJSON)
			}
		})
	}
}

func TestReview_ProviderBoundStructAndNonStringPropertiesNeverLeak(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "struct", value: func(v string) any {
			return modelPropertyStruct{Password: v, Values: map[string]any{"nested": v}, List: []string{v}}
		}},
		{name: "pointer struct", value: func(v string) any {
			return &modelPropertyStruct{Password: v, Values: map[string]any{"nested": v}, List: []string{v}}
		}},
		{name: "int map", value: func(v string) any {
			return map[int]string{1: v}
		}},
		{name: "any key map", value: func(v string) any {
			return map[any]any{"password": v}
		}},
		{name: "byte slice", value: func(v string) any {
			return []byte(v)
		}},
		{name: "nested int map", value: func(v string) any {
			return map[string]map[int]string{"nested": {1: v}}
		}},
		{name: "slice of int map", value: func(v string) any {
			return []map[int]string{{1: v}}
		}},
		{name: "array of int map", value: func(v string) any {
			return [1]map[int]string{{1: v}}
		}},
		{name: "struct with int map", value: func(v string) any {
			return struct{ Values map[int]string }{Values: map[int]string{1: v}}
		}},
		{name: "nested bool map", value: func(v string) any {
			return map[string]map[bool]string{"nested": {true: v}}
		}},
		{name: "unexported anonymous struct", value: func(v string) any {
			return modelOuterUnexportedAnonymous{
				hiddenModelInnerAnonymous: hiddenModelInnerAnonymous{Value: v},
				Inner:                     hiddenModelInnerAnonymous{Value: v},
			}
		}},
		{name: "unexported anonymous pointer", value: func(v string) any {
			return modelOuterUnexportedAnonymousPointer{
				hiddenModelInnerAnonymous: &hiddenModelInnerAnonymous{Value: v},
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := model.NewDesiredState(model.HCluster{
				Name:     "prod",
				Services: []model.HService{{Name: "api", Image: "nginx"}},
			})
			ds.Resources[0].Properties = map[string]any{"credentials": tc.value(sentinel)}
			ds.Revision = model.ConfigRevision(ds.ToHCluster())
			plan := NewInfraPlanner().Plan(ds, &model.ClusterResourceState{ClusterName: "prod"}, nil)
			if plan.Err != nil {
				t.Fatalf("ordinary literal property should remain redacted: %v", plan.Err)
			}
			planJSON := mustJSON(t, plan)
			if strings.Contains(planJSON, sentinel) || strings.Contains(planJSON, base64ForTest(sentinel)) {
				t.Fatalf("plan leaked raw/base64 property: %s", planJSON)
			}
			var captured *compute.Node
			provider := &execProvider{
				name:  "docker",
				types: []compute.ResourceType{compute.ResContainer},
				createFn: func(_ context.Context, n *compute.Node) (string, error) {
					captured = n
					return "id-app", nil
				},
			}
			result := NewPlanExecutor(newExecRC(provider)).Execute(t.Context(), plan, &model.ClusterResourceState{ClusterName: "prod"})
			if result.HasFailures() {
				t.Fatalf("execution failed: %#v", result.Results)
			}
			if captured == nil {
				t.Fatal("provider was not called")
			}
			providerJSON, err := json.Marshal(captured)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(providerJSON), sentinel) || strings.Contains(string(providerJSON), base64ForTest(sentinel)) {
				t.Fatalf("provider received raw/base64 property: %s", providerJSON)
			}
		})
	}
}

type modelOuterUnexportedAnonymous struct {
	hiddenModelInnerAnonymous
	Inner hiddenModelInnerAnonymous
}

type modelOuterUnexportedAnonymousPointer struct {
	*hiddenModelInnerAnonymous
}

type hiddenModelInnerAnonymous struct {
	Value string
}

type modelPropertyStruct struct {
	Password string
	Values   map[string]any
	List     []string
}

func base64ForTest(value string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	data := []byte(value)
	var out strings.Builder
	for i := 0; i < len(data); i += 3 {
		remaining := len(data) - i
		b0 := data[i]
		var b1, b2 byte
		if remaining > 1 {
			b1 = data[i+1]
		}
		if remaining > 2 {
			b2 = data[i+2]
		}
		out.WriteByte(alphabet[b0>>2])
		out.WriteByte(alphabet[((b0&0x03)<<4)|(b1>>4)])
		if remaining > 1 {
			out.WriteByte(alphabet[((b1&0x0f)<<2)|(b2>>6)])
		} else {
			out.WriteByte('=')
		}
		if remaining > 2 {
			out.WriteByte(alphabet[b2&0x3f])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}

func TestReview_MixedLegacyAndNamedRefsNeverCallResolver(t *testing.T) {
	const legacyRef = "vault:secret/data/db#password"
	cases := []struct {
		name    string
		desired func() *model.DesiredState
	}{
		{
			name: "environment",
			desired: func() *model.DesiredState {
				ds := reviewNonSensitiveNamedEnvDesired()
				ds.Resources[0].Service.Environment["DB_PASSWORD"] = legacyRef
				ds.Revision = model.ConfigRevision(ds.ToHCluster())
				return ds
			},
		},
		{
			name: "build arg",
			desired: func() *model.DesiredState {
				ds := reviewNonSensitiveNamedBuildDesired()
				ds.Resources[0].Service.Build.Args["DB_PASSWORD"] = legacyRef
				ds.Revision = model.ConfigRevision(ds.ToHCluster())
				return ds
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < 100; i++ {
				resolver := &countingResolver{values: map[string]string{
					legacyRef: execSecretSentinel,
				}}
				var providerCalls atomic.Int32
				provider := &execProvider{
					name:  "docker",
					types: []compute.ResourceType{compute.ResContainer},
					createFn: func(_ context.Context, _ *compute.Node) (string, error) {
						providerCalls.Add(1)
						return "id-app", nil
					},
				}
				executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
				state := &model.ClusterResourceState{ClusterName: "prod"}
				plan := NewInfraPlanner().Plan(tc.desired(), state, nil)
				if plan.Err != nil {
					t.Fatalf("mixed refs must remain plannable until #306: %v", plan.Err)
				}

				result := executor.Execute(t.Context(), plan, state)

				if resolver.calls.Load() != 0 {
					t.Fatalf("iteration %d: legacy resolver called before named-ref rejection", i)
				}
				if providerCalls.Load() != 0 {
					t.Fatalf("iteration %d: provider called for a mixed legacy/named map", i)
				}
				if !result.HasFailures() {
					t.Fatalf("iteration %d: mixed named refs must fail closed", i)
				}
			}
		})
	}
}

func TestReview_CrossMapLegacyAndNamedRefsNeverCallResolver(t *testing.T) {
	const legacyEnvRef = "vault:secret/data/db#password"
	const legacyBuildRef = "vault:secret/data/db#token"
	cases := []struct {
		name  string
		env   map[string]string
		args  map[string]string
		named bool
	}{
		{
			name:  "named env and legacy build",
			env:   map[string]string{"PUBLIC_ENV": "secret.db.password"},
			args:  map[string]string{"LEGACY_BUILD": legacyBuildRef},
			named: true,
		},
		{
			name:  "legacy env and named build",
			env:   map[string]string{"LEGACY_ENV": legacyEnvRef},
			args:  map[string]string{"PUBLIC_BUILD": "secret.db.token"},
			named: true,
		},
		{
			name: "both maps mixed",
			env: map[string]string{
				"LEGACY_ENV": legacyEnvRef,
				"PUBLIC_ENV": "secret.db.password",
			},
			args: map[string]string{
				"LEGACY_BUILD": legacyBuildRef,
				"PUBLIC_BUILD": "secret.db.token",
			},
			named: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < 50; i++ {
				resolver := &countingResolver{values: map[string]string{
					legacyEnvRef:   execSecretSentinel,
					legacyBuildRef: execSecretSentinel,
				}}
				var providerCalls atomic.Int32
				provider := &execProvider{
					name:  "docker",
					types: []compute.ResourceType{compute.ResContainer},
					createFn: func(_ context.Context, _ *compute.Node) (string, error) {
						providerCalls.Add(1)
						return "id-app", nil
					},
				}
				executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
				node := &compute.Node{
					Name: "api",
					Env:  cloneStringAnyMapForTest(tc.env),
					Context: &compute.Context{
						Args: cloneStringAnyMapForTest(tc.args),
					},
				}
				err := ResolveNodeSecrets(t.Context(), resolver, node, nil)
				if err == nil {
					t.Fatalf("iteration %d: expected named-ref rejection", i)
				}
				if resolver.calls.Load() != 0 {
					t.Fatalf("iteration %d: resolver called %d times before cross-map rejection", i, resolver.calls.Load())
				}
				if providerCalls.Load() != 0 {
					t.Fatalf("iteration %d: provider called %d times before cross-map rejection", i, providerCalls.Load())
				}
				_ = executor
			}
		})
	}
}

func cloneStringAnyMapForTest(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func TestReview_PureLegacyEnvAndBuildResolve(t *testing.T) {
	const legacyEnvRef = "vault:secret/data/db#password"
	const legacyBuildRef = "vault:secret/data/db#token"
	resolver := &countingResolver{values: map[string]string{
		legacyEnvRef:   "resolved-env",
		legacyBuildRef: "resolved-build",
	}}
	node := &compute.Node{
		Name: "api",
		Env:  map[string]string{"LEGACY_ENV": legacyEnvRef},
		Context: &compute.Context{
			Args: map[string]string{"LEGACY_BUILD": legacyBuildRef},
		},
	}
	if err := ResolveNodeSecrets(t.Context(), resolver, node, nil); err != nil {
		t.Fatalf("pure legacy resolution failed: %v", err)
	}
	if resolver.calls.Load() != 2 {
		t.Fatalf("resolver calls = %d, want 2", resolver.calls.Load())
	}
	if node.Env["LEGACY_ENV"] != "resolved-env" || node.Context.Args["LEGACY_BUILD"] != "resolved-build" {
		t.Fatalf("legacy values not resolved: env=%q build=%q", node.Env["LEGACY_ENV"], node.Context.Args["LEGACY_BUILD"])
	}
}

func reviewInvalidPlan() *InfraPlan {
	desired := reviewNonSensitiveNamedEnvDesired()
	desired.Resources[0].Service.Environment["PUBLIC"] = execSecretSentinel
	return NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
}

func TestReview_ReconcilerInvalidPlanIsNotConverged(t *testing.T) {
	var providerCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, _ *compute.Node) (string, error) {
			providerCalls.Add(1)
			return "id-app", nil
		},
	}
	reconciler, _ := reconcilerSetup(provider)

	result := reconciler.Reconcile(context.Background(), reviewInvalidPlanDesired(), &model.ClusterResourceState{ClusterName: "prod"})

	if result.Status != ReconcileFailed {
		t.Fatalf("status = %s, want failed (error %q)", result.Status, result.Error)
	}
	if result.IsConverged() {
		t.Fatal("invalid plan was reported converged")
	}
	if result.Plan == nil || result.Plan.Err == nil {
		t.Fatal("invalid plan error was not retained on the reconcile result")
	}
	if providerCalls.Load() != 0 {
		t.Fatalf("provider called %d times for an invalid plan", providerCalls.Load())
	}
}

func reviewInvalidPlanDesired() *model.DesiredState {
	desired := reviewNonSensitiveNamedEnvDesired()
	desired.Resources[0].Service.Environment["PUBLIC"] = execSecretSentinel
	return desired
}

func TestReview_OperationExecutorInvalidPlanDoesNotSucceed(t *testing.T) {
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, _ *compute.Node) (string, error) {
			t.Fatal("provider called for invalid plan")
			return "", nil
		},
	}
	plan := reviewInvalidPlan()
	if plan.Err == nil || plan.HasChanges() {
		t.Fatalf("test setup must produce an invalid plan with no changes: err=%v", plan.Err)
	}

	_, op := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteWithOperation(
		context.Background(), plan, &model.ClusterResourceState{ClusterName: "prod"}, model.OpTypeApply,
	)
	if op.Status != model.OpFailed {
		t.Fatalf("operation status = %s, want failed", op.Status)
	}
	if op.Error == "" {
		t.Fatal("failed operation must retain the invalid-plan error")
	}
}

func TestReview_ResumeOperationInvalidPlanDoesNotSucceed(t *testing.T) {
	plan := reviewInvalidPlan()
	op := model.NewOperation("prod", model.OpTypeApply, plan.DesiredRev)
	_ = op.Transition(model.OpAccepted)
	_ = op.Transition(model.OpRunning)
	_ = op.Transition(model.OpFailed)

	_, resumed := NewOperationExecutor(NewPlanExecutor(newExecRC(&execProvider{
		name: "docker", types: []compute.ResourceType{compute.ResContainer},
	}))).ResumeOperation(context.Background(), op, plan, &model.ClusterResourceState{ClusterName: "prod"})
	if resumed.Status != model.OpFailed {
		t.Fatalf("resumed operation status = %s, want failed", resumed.Status)
	}
	if resumed.Error == "" {
		t.Fatal("resumed invalid operation must retain an error")
	}
}

func TestReview_DurableExecutorInvalidPlanDoesNotSucceed(t *testing.T) {
	var providerCalls atomic.Int32
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, _ *compute.Node) (string, error) {
			providerCalls.Add(1)
			return "id-app", nil
		},
	}
	coord := &recordingCoordinator{}
	plan := reviewInvalidPlan()

	_, op, err := NewOperationExecutor(NewPlanExecutor(newExecRC(provider))).ExecuteDurable(
		context.Background(), coord, plan, &model.ClusterResourceState{ClusterName: "prod"}, model.OpTypeApply,
	)
	if err == nil {
		t.Fatal("durable execution of an invalid plan must return an error")
	}
	if op == nil || op.Status != model.OpFailed {
		t.Fatalf("operation status = %v, want failed", op)
	}
	if coord.completeCalls != 1 || coord.lastStatus != model.OpFailed {
		t.Fatalf("durable completion = %d/%s, want 1/failed", coord.completeCalls, coord.lastStatus)
	}
	if providerCalls.Load() != 0 {
		t.Fatalf("provider called %d times for an invalid plan", providerCalls.Load())
	}
}
