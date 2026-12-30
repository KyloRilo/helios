package infra

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/secret"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func assertExecNoSecretForms(t *testing.T, text string, secrets ...string) {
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

func TestSecretRedaction_RecoveryRecordAndOperationPayloads(t *testing.T) {
	const sentinel = "HELIOS305-BUILD-9c4e28"
	redactor := secret.NewRedactor(sentinel)

	op := model.NewOperation("prod", model.OpTypeApply, "sha256:named-ref-revision")
	op.SetRedactor(redactor)
	op.Recovery = &model.OperationRecovery{
		ClusterName: "prod",
		Action:      "resume",
		Reason:      "reason " + sentinel,
		Error:       "error " + sentinel,
	}
	task := model.NewTask(op.ID, "api", "create")
	task.SetRedactor(redactor)
	task.ProviderID = "provider-" + sentinel
	task.Error = "task error " + sentinel
	op.AddTasks(task)

	data, err := json.Marshal(op)
	if err != nil {
		t.Fatalf("marshal operation: %v", err)
	}
	assertExecNoSecretForms(t, string(data), sentinel)
	if !strings.Contains(string(data), secret.Marker) {
		t.Fatalf("expected marker in %s", data)
	}
	if strings.Contains(string(data), "secret_env_refs") || strings.Contains(string(data), "secret_arg_refs") {
		t.Fatalf("operation gained a secret payload: %s", data)
	}

	record := model.RecoveryRecord{
		ClusterName: "prod",
		Errors:      []string{"recovery failed " + sentinel},
		RecoveredOperations: []model.RecoveryOperationRecord{{
			OperationID: op.ID,
			Action:      "resume",
			Reason:      "reason " + sentinel,
			Error:       "error " + sentinel,
		}},
	}
	record.SetRedactor(redactor)
	recordData, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("marshal recovery record: %v", err)
	}
	assertExecNoSecretForms(t, string(recordData), sentinel)
	if !strings.Contains(string(recordData), secret.Marker) {
		t.Fatalf("expected recovery marker in %s", recordData)
	}
}

func TestSecretRedaction_OperationHistory(t *testing.T) {
	t.Run("ExecuteWithOperation success and failure", func(t *testing.T) {
		for _, failing := range []bool{false, true} {
			t.Run(fmt.Sprintf("failing=%v", failing), func(t *testing.T) {
				resolver := &countingResolver{values: map[string]string{
					"vault:secret/data/db#password": execSecretSentinel,
				}}
				provider := &execProvider{
					name:  "docker",
					types: []compute.ResourceType{compute.ResContainer},
					createFn: func(_ context.Context, n *compute.Node) (string, error) {
						if failing {
							return "provider-" + execSecretSentinel, fmt.Errorf("password=%s: %s", execSecretSentinel, execSecretSentinel)
						}
						return "provider-" + execSecretSentinel, nil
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

				for name, value := range map[string]any{
					"result":    result,
					"operation": op,
					"state":     state,
				} {
					data, err := json.Marshal(value)
					if err != nil {
						t.Fatalf("marshal %s: %v", name, err)
					}
					assertExecNoSecret(t, string(data), execSecretSentinel)
				}
			})
		}
	})

	t.Run("ExecuteDurable redacts coordinator and returned errors", func(t *testing.T) {
		resolver := &countingResolver{values: map[string]string{
			"vault:secret/data/db#password": execSecretSentinel,
		}}
		provider := &execProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
			createFn: func(_ context.Context, n *compute.Node) (string, error) {
				return "provider-" + execSecretSentinel, fmt.Errorf("token=%s", execSecretSentinel)
			},
		}
		executor := NewPlanExecutor(newExecRC(provider), WithSecretResolver(resolver))
		coord := &capturingCoordinator{}
		plan := secretPlanForAction(t, model.DesiredResource{
			ID:       model.ResourceID{Cluster: "prod", Name: "app"},
			Provider: "docker",
			Service: model.ServiceSpec{
				Image:       "nginx",
				Environment: map[string]string{"DB_PASSWORD": "vault:secret/data/db#password"},
			},
		})
		state := &model.ClusterResourceState{ClusterName: "prod"}
		result, op, err := NewOperationExecutor(executor).ExecuteDurable(t.Context(), coord, plan, state, model.OpTypeApply)

		if err == nil {
			t.Fatal("expected durable failure")
		}
		for _, text := range []string{
			result.Results[0].Error,
			op.Error,
			op.Tasks[0].Error,
			err.Error(),
			coord.completeErr,
			coord.lastUpdateErr,
		} {
			assertExecNoSecret(t, text, execSecretSentinel)
		}
	})
}

type capturingCoordinator struct {
	mu            sync.Mutex
	submitted     *SubmittedOperation
	completeErr   string
	lastUpdateErr string
}

func (c *capturingCoordinator) Submit(_ context.Context, op *model.Operation) (*SubmittedOperation, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	op.FencingToken = 1
	_ = op.Transition(model.OpAccepted)
	c.submitted = &SubmittedOperation{
		Operation: *op.Clone(),
		Lease:     OperationLease{ClusterName: op.ClusterName, OperationID: op.ID, FencingToken: 1},
	}
	return c.submitted, nil
}

func (c *capturingCoordinator) Acquire(context.Context, string, string) (*OperationLease, error) {
	return nil, errors.New("not implemented")
}
func (c *capturingCoordinator) Start(context.Context, OperationLease) error { return nil }
func (c *capturingCoordinator) Validate(context.Context, OperationLease) error {
	return nil
}
func (c *capturingCoordinator) UpdateTask(_ context.Context, _ OperationLease, _ string, _ model.TaskStatus, _, errMsg string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastUpdateErr = errMsg
	return nil
}
func (c *capturingCoordinator) Complete(_ context.Context, _ OperationLease, _ model.OpStatus, errMsg string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.completeErr = errMsg
	return nil
}
func (c *capturingCoordinator) Clear(context.Context, OperationLease) error { return nil }

func TestSecretRedaction_InfraPlan(t *testing.T) {
	cluster, err := model.ParseClusterConfig(`
cluster "prod" {
  service "app" {
    image = "nginx"
    environment = {
      APP_ENV     = "prod"
      DB_PASSWORD = "vault:secret/data/db#password"
    }
  }
}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	desired := model.NewDesiredState(*cluster)
	plan := NewInfraPlanner().Plan(desired, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if plan.Err != nil {
		t.Fatalf("plan error: %v", plan.Err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Desired == nil {
		t.Fatal("expected a create action with desired resource")
	}
	env := plan.Actions[0].Desired.Service.Environment
	if env["APP_ENV"] != "prod" {
		t.Fatal("ordinary env changed")
	}
	if env["DB_PASSWORD"] != "vault:secret/data/db#password" {
		t.Fatal("plan did not preserve reference")
	}
	assertExecNoSecret(t, mustJSON(t, plan), execSecretSentinel)
	if !strings.Contains(mustJSON(t, plan), "vault:secret/data/db#password") {
		t.Fatal("serialized plan lost reference")
	}
}

func TestSecretRedaction_PropertySlicesEnterExecutionRedactor(t *testing.T) {
	resolver := &countingResolver{values: map[string]string{
		"vault:secret/data/db#password": execSecretSentinel,
	}}
	provider := &execProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
		createFn: func(_ context.Context, n *compute.Node) (string, error) {
			return "", fmt.Errorf("provider rejected %s", execSecretSentinel)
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
		Properties: map[string]any{
			"password": []string{execSecretSentinel},
			"credentials": []any{
				execSecretSentinel,
				map[string]any{"value": execSecretSentinel, "region": "local"},
				[]string{execSecretSentinel},
			},
		},
	})
	state := &model.ClusterResourceState{ClusterName: "prod"}
	result, op := NewOperationExecutor(executor).ExecuteWithOperation(t.Context(), plan, state, model.OpTypeApply)

	if result.Results[0].Success {
		t.Fatal("expected provider failure")
	}
	for _, text := range []string{
		result.Results[0].Error,
		op.Error,
		op.Tasks[0].Error,
	} {
		assertExecNoSecret(t, text, execSecretSentinel)
	}
	for name, text := range map[string]string{
		"result": result.Results[0].Error,
		"task":   op.Tasks[0].Error,
	} {
		if !strings.Contains(text, secret.Marker) {
			t.Fatalf("expected redaction marker in %s", name)
		}
	}
}

func TestSecretRedaction_PropertyContainerShapesEnterExecutionRedactor(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{
			name: "map of string slices",
			value: func(value string) any {
				return map[string][]string{"items": {value}}
			},
		},
		{
			name: "slice of maps",
			value: func(value string) any {
				return []map[string]any{{"value": value}}
			},
		},
		{
			name: "map of string maps",
			value: func(value string) any {
				return map[string]map[string]string{"inner": {"value": value}}
			},
		},
		{
			name: "combinations through any slice",
			value: func(value string) any {
				return []any{
					map[string][]string{"items": {value}},
					[]map[string]any{{"value": value}},
					map[string]map[string]string{"inner": {"value": value}},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			redactor := secret.NewRedactor()
			collectPropertyValues(redactor, map[string]any{
				"credentials": tc.value(execSecretSentinel),
			})

			got := redactor.Redact("prefix " + execSecretSentinel + " suffix")
			assertExecNoSecret(t, got, execSecretSentinel)
			if !strings.Contains(got, secret.Marker) {
				t.Fatalf("expected redaction marker in %q", got)
			}
		})
	}
}

func TestSecretRedaction_ReconcilerError(t *testing.T) {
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
	rc := newExecRC(provider)
	observer := NewClusterObserver(rc)
	planner := NewInfraPlanner()
	executor := NewPlanExecutor(rc, WithSecretResolver(resolver))
	opExec := NewOperationExecutor(executor)
	reconciler := NewReconciler(observer, planner, opExec, WithReconcilePolicy(PolicyAutoCorrect))

	desired := &model.DesiredState{
		ClusterName: "prod",
		Revision:    "rev2",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "app"},
			Provider: "docker",
			Service: model.ServiceSpec{
				Image:       "nginx",
				Environment: map[string]string{"DB_PASSWORD": "vault:secret/data/db#password"},
			},
		}},
	}
	rs := model.NewResourceState(model.ResourceID{Cluster: "prod", Name: "app"}, "docker", compute.ResContainer, "rev1")
	rs.Status = model.ResStatusActive
	rs.ProviderID = "container-1"
	crs := &model.ClusterResourceState{ClusterName: "prod", Resources: []model.ResourceState{*rs}}

	result := reconciler.Reconcile(t.Context(), desired, crs)
	if result.Status != ReconcileFailed {
		t.Fatalf("status = %s, want failed", result.Status)
	}
	assertExecNoSecret(t, result.Error, execSecretSentinel)
	if result.Operation != nil {
		assertExecNoSecret(t, mustJSON(t, result.Operation), execSecretSentinel)
	}
	if result.Execution != nil {
		assertExecNoSecret(t, mustJSON(t, result.Execution), execSecretSentinel)
	}
}

func TestSecretRedaction_Logs(t *testing.T) {
	var buf strings.Builder
	previous := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(previous) })

	redactor := secret.NewRedactor(execSecretSentinel)
	logger := &OpLogger{
		OperationID: "op-1",
		ClusterName: "prod",
		Revision:    "rev1",
		Redactor:    redactor,
	}
	err := fmt.Errorf("auth failed for %s", execSecretSentinel)
	logger.OpStart("apply")
	logger.OpEnd("apply", "failed", time.Second)
	logger.OpError("apply", err)
	logger.TaskStart("task-1", "app", "create")
	logger.TaskEnd("task-1", "app", "create", "failed", time.Second)
	logger.TaskError("task-1", "app", "create", err)
	logger.ReconcileStart()
	logger.ReconcileEnd("failed", time.Second, err)

	assertExecNoSecret(t, buf.String(), execSecretSentinel)
	if !strings.Contains(buf.String(), secret.Marker) {
		t.Fatal("expected redacted marker in logs")
	}
	if !strings.Contains(buf.String(), "op=op-1") || !strings.Contains(buf.String(), "task=task-1") {
		t.Fatal("correlation IDs were lost")
	}
}

func TestSecretRedaction_MetricsAndTraces(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	spanRecorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))

	oldMeterProvider := otel.GetMeterProvider()
	oldTracerProvider := otel.GetTracerProvider()
	otel.SetMeterProvider(meterProvider)
	otel.SetTracerProvider(tracerProvider)
	t.Cleanup(func() {
		otel.SetMeterProvider(oldMeterProvider)
		otel.SetTracerProvider(oldTracerProvider)
		_ = meterProvider.Shutdown(context.Background())
		_ = tracerProvider.Shutdown(context.Background())
	})

	redactor := secret.NewRedactor(execSecretSentinel)
	metrics := NewMetrics(WithMetricsRedactor(redactor))
	ctx := context.Background()

	ctx, span := metrics.RecordOperationStart(ctx, "cluster-"+execSecretSentinel, "apply", "op-"+execSecretSentinel, "rev-"+execSecretSentinel)
	metrics.RecordOperationEnd(ctx, "cluster-"+execSecretSentinel, "apply", "failed", time.Second)
	metrics.RecordReconcile(ctx, "cluster-"+execSecretSentinel, time.Second, "failed", fmt.Errorf("password=%s", execSecretSentinel))
	_, taskSpan := metrics.StartTaskSpan(ctx, "task-"+execSecretSentinel, "resource-"+execSecretSentinel, "create")
	taskSpan.End()
	span.End()

	var metricData metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &metricData); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	metricJSON, err := json.Marshal(metricData)
	if err != nil {
		t.Fatalf("marshal metrics: %v", err)
	}
	assertExecNoSecret(t, string(metricJSON), execSecretSentinel)

	var spans strings.Builder
	for _, recorded := range spanRecorder.Ended() {
		data, err := json.Marshal(recorded)
		if err != nil {
			t.Fatalf("marshal span: %v", err)
		}
		spans.Write(data)
	}
	assertExecNoSecret(t, spans.String(), execSecretSentinel)
	if !strings.Contains(string(metricJSON), secret.Marker) {
		t.Fatal("expected redacted metric attributes")
	}
	if strings.Contains(string(metricJSON), "password") {
		t.Fatal("RecordReconcile must not add error text as a metric attribute")
	}
}
