package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/secret"
)

const cliSecretSentinel = "helios-test-secret-7f3a91"

func TestSecretRedaction_CLIPlanOutput(t *testing.T) {
	dir := t.TempDir()
	current := filepath.Join(dir, "current.hcl")
	desired := filepath.Join(dir, "desired.hcl")
	if err := os.WriteFile(current, []byte(`
cluster "prod" {
  service "app" {
    image = "nginx:1.27"
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(desired, []byte(`
cluster "prod" {
  service "app" {
    image = "nginx:1.27"
    environment = {
      APP_ENV = "prod"
      DB_PASSWORD_REF = "vault:secret/data/db#password"
    }
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	base := &fakeApplyClient{plan: &pb.PlanUpdateResponse{
		HasChanges: true,
		Summary:    "password=" + cliSecretSentinel,
		Actions: []*pb.PlanAction{{
			Level: 0, Name: "app", Op: "update", Reason: "token=" + cliSecretSentinel,
		}},
	}}
	client := &hookApplyClient{fake: base, onPlan: func(req *pb.PlanUpdateRequest) {
		base.plan.DesiredRevision = req.DesiredRevision
		base.plan.SnapshotSha256 = req.SnapshotSha256
	}}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runPlan([]string{current, desired}, nil, nil)
	})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	assertCLINoSecret(t, output, cliSecretSentinel)
	if !strings.Contains(output, secret.Marker) {
		t.Fatal("expected plan output to redact secret-shaped values")
	}

	invalid := filepath.Join(dir, "invalid.hcl")
	if err := os.WriteFile(invalid, []byte(`
cluster "prod" {
  service "app" {
    image = "nginx:1.27"
    environment = {
      DB_PASSWORD = "`+cliSecretSentinel+`"
    }
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err = captureStdout(t, func() error {
		return runPlan([]string{current, invalid}, nil, nil)
	})
	if err == nil {
		t.Fatal("expected literal rejection")
	}
	assertCLINoSecret(t, output+err.Error(), cliSecretSentinel)
	if !strings.Contains(err.Error(), "DB_PASSWORD") {
		t.Fatal("error must identify sensitive key")
	}
}

func TestSecretRedaction_CLITruncationKeepsMarkerAndNoSecret(t *testing.T) {
	old := cliSecretRedactor
	cliSecretRedactor = secret.NewRedactor(cliSecretSentinel)
	t.Cleanup(func() { cliSecretRedactor = old })

	list := &pb.ListOperationsResponse{
		Operations: []*pb.OperationSummary{{
			Id:       "op-" + cliSecretSentinel,
			Revision: "rev-" + cliSecretSentinel,
			Type:     "apply",
			Status:   "failed",
		}},
	}
	var listOut bytes.Buffer
	if err := renderOpsList(&listOut, list); err != nil {
		t.Fatalf("render list: %v", err)
	}
	assertCLINoSecret(t, listOut.String(), cliSecretSentinel)
	if strings.Contains(strings.ReplaceAll(listOut.String(), secret.Marker, ""), "[REDACT") {
		t.Fatalf("truncated redaction marker in list: %q", listOut.String())
	}

	detail := &pb.GetOperationResponse{
		Operation: &pb.OperationDetail{
			Id: "op-1",
			Tasks: []*pb.TaskDetail{{
				ProviderId: "provider-" + cliSecretSentinel,
				Error:      "password=" + cliSecretSentinel,
			}},
		},
	}
	var detailOut bytes.Buffer
	if err := renderOpsDetail(&detailOut, detail); err != nil {
		t.Fatalf("render detail: %v", err)
	}
	assertCLINoSecret(t, detailOut.String(), cliSecretSentinel)
	if strings.Contains(strings.ReplaceAll(detailOut.String(), secret.Marker, ""), "[REDACT") {
		t.Fatalf("truncated redaction marker in detail: %q", detailOut.String())
	}
	if strings.Contains(detailOut.String(), secret.Marker+"...") {
		t.Fatalf("redaction marker should not be followed by a truncation suffix: %q", detailOut.String())
	}
}

func TestSecretRedaction_CLIErrors(t *testing.T) {
	old := cliSecretRedactor
	cliSecretRedactor = secret.NewRedactor(cliSecretSentinel)
	t.Cleanup(func() { cliSecretRedactor = old })

	cause := errors.New("root cause")
	err := sanitizeCLIError(fmt.Errorf("password=%s bare=%s: %w", cliSecretSentinel, cliSecretSentinel, cause))
	assertCLINoSecret(t, err.Error(), cliSecretSentinel)
	if !strings.Contains(err.Error(), secret.Marker) {
		t.Fatal("expected redaction marker")
	}
	if !errors.Is(err, cause) {
		t.Fatal("CLI error wrapper must preserve errors.Is")
	}
}

func TestSecretRedaction_CLIOpsOutput(t *testing.T) {
	old := cliSecretRedactor
	cliSecretRedactor = secret.NewRedactor(cliSecretSentinel)
	t.Cleanup(func() { cliSecretRedactor = old })

	list := &pb.ListOperationsResponse{
		Operations: []*pb.OperationSummary{{
			Id:             "op-" + cliSecretSentinel,
			Type:           "apply",
			Status:         "failed",
			Revision:       "rev-" + cliSecretSentinel,
			TotalTasks:     1,
			FailedTasks:    1,
			SucceededTasks: 0,
			CreatedAt:      "2026-01-01T00:00:00Z",
		}},
	}
	var listOut bytes.Buffer
	if err := renderOpsList(&listOut, list); err != nil {
		t.Fatalf("render list: %v", err)
	}
	assertCLINoSecret(t, listOut.String(), cliSecretSentinel)
	if !strings.Contains(listOut.String(), "op-") || !strings.Contains(listOut.String(), "failed") {
		t.Fatal("list output lost operation identity/status")
	}

	detail := &pb.GetOperationResponse{
		Operation: &pb.OperationDetail{
			Id:          "op-1",
			ClusterName: "prod",
			Type:        "apply",
			Status:      "failed",
			Revision:    "rev1",
			Tasks: []*pb.TaskDetail{{
				Id:           "task-1",
				ResourceName: "app",
				Action:       "create",
				Status:       "failed",
				Error:        "password=" + cliSecretSentinel,
				ProviderId:   "provider-" + cliSecretSentinel,
				Attempts:     1,
			}},
		},
	}
	var detailOut bytes.Buffer
	if err := renderOpsDetail(&detailOut, detail); err != nil {
		t.Fatalf("render detail: %v", err)
	}
	assertCLINoSecret(t, detailOut.String(), cliSecretSentinel)
	if !strings.Contains(detailOut.String(), "op-1") || !strings.Contains(detailOut.String(), "app") ||
		!strings.Contains(detailOut.String(), "failed") {
		t.Fatal("detail output lost operation/task identifiers or status")
	}
	if !strings.Contains(detailOut.String(), secret.Marker) {
		t.Fatal("expected redacted operation/task error")
	}
}

func assertCLINoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, value := range secrets {
		if value != "" && strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}

func assertCLINoSecretForms(t *testing.T, text string, secrets ...string) {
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

func helios305CLIManifest(t *testing.T, envSentinel, buildSentinel string) string {
	t.Helper()
	return writeCLIPlanManifest(t, `variable "db_credentials" {
  sensitive = true
  default   = "`+envSentinel+`"
}

variable "build_credentials" {
  sensitive = true
  default   = "`+buildSentinel+`"
}

cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.db_credentials
  }

  secret "build" {
    namespace = "apps"
    value     = var.build_credentials
  }

  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        BUILD_TOKEN = secret.build.value
      }
    }
    environment = {
      DB_PASSWORD = secret.db.value
      APP_ENV     = "prod"
    }
  }
}
`)
}

func writeCLIPlanManifest(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cluster.hcl")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCLINamedSecretSnapshotPersistsOnlyReferences(t *testing.T) {
	const (
		envSentinel   = "HELIOS305-ENV-7f3a91"
		buildSentinel = "HELIOS305-BUILD-9c4e28"
		mapSentinel   = "HELIOS305-MAP-2d71f4"
	)
	manifest := helios305CLIManifest(t, envSentinel, buildSentinel)

	base := &fakeApplyClient{apply: &pb.OperationResponse{Success: true}}
	client := &recordingApplyClient{
		fake: base,
		onPlan: func(req *pb.PlanUpdateRequest) {
			base.plan = boundPlanResponse(req, true,
				"create 1, update 0, replace 0, delete 0, noop 0, unknown 0",
				&pb.PlanAction{Name: "api", Op: "create", Reason: "new resource", Level: 0})
		},
		onApply: func(req *pb.ApplyPlanRequest) {
			base.apply.DesiredRevision = req.DesiredRevision
			base.apply.SnapshotSha256 = req.SnapshotSha256
		},
	}
	withFakeApply(t, client)

	output, err := captureStdout(t, func() error {
		return runApply([]string{manifest}, nil, nil)
	})
	if err != nil {
		t.Fatalf("runApply: %v", err)
	}
	assertCLINoSecretForms(t, output, envSentinel, buildSentinel, mapSentinel)

	if len(base.calls) != 2 {
		t.Fatalf("apply calls = %d, want plan and apply", len(base.calls))
	}
	planReq, ok := base.calls[0].(*pb.PlanUpdateRequest)
	if !ok {
		t.Fatalf("plan request = %T", base.calls[0])
	}
	applyReq, ok := base.calls[1].(*pb.ApplyPlanRequest)
	if !ok {
		t.Fatalf("apply request = %T", base.calls[1])
	}
	if planReq.DesiredRevision == "" || planReq.SnapshotSha256 == "" {
		t.Fatalf("request missing revision/digest binding: %#v", planReq)
	}
	if planReq.DesiredRevision != applyReq.DesiredRevision ||
		planReq.SnapshotSha256 != applyReq.SnapshotSha256 ||
		string(planReq.DesiredState) != string(applyReq.DesiredState) {
		t.Fatal("plan/apply snapshot binding differs")
	}
	assertCLINoSecretForms(t, string(planReq.DesiredState), envSentinel, buildSentinel, mapSentinel)

	desired, err := model.UnmarshalDesiredState(planReq.DesiredState)
	if err != nil {
		t.Fatalf("unmarshal sent snapshot: %v", err)
	}
	if desired.Revision != planReq.DesiredRevision {
		t.Fatalf("revision = %q, request = %q", desired.Revision, planReq.DesiredRevision)
	}
	if len(desired.Secrets) != 2 {
		t.Fatalf("declarations = %#v", desired.Secrets)
	}
	envRef := desired.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"]
	if envRef.CanonicalIdentity() != "apps/db/default/value" {
		t.Fatalf("env ref = %q", envRef.CanonicalIdentity())
	}
	buildRef := desired.Resources[0].Service.Build.SecretArgRefs["BUILD_TOKEN"]
	if buildRef.CanonicalIdentity() != "apps/build/default/value" {
		t.Fatalf("build ref = %q", buildRef.CanonicalIdentity())
	}
	if desired.Resources[0].Service.Environment["DB_PASSWORD"] != envRef.ReferenceName() {
		t.Fatalf("env compatibility rendering = %q", desired.Resources[0].Service.Environment["DB_PASSWORD"])
	}
	if desired.Resources[0].Service.Build.Args["BUILD_TOKEN"] != buildRef.ReferenceName() {
		t.Fatalf("build compatibility rendering = %q", desired.Resources[0].Service.Build.Args["BUILD_TOKEN"])
	}
}
