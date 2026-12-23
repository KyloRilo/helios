package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/KyloRilo/helios/pkg/api/proto"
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
