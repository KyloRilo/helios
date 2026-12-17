package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

func TestNewCoreServiceProviderInitializationFailure(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return nil, errors.New("docker daemon unavailable")
	}

	cs, err := newCoreService(&model.HCluster{Name: "prod"}, nil)
	if err == nil {
		t.Fatal("expected provider initialization to fail")
	}
	if !strings.Contains(err.Error(), "provider registry initialization") ||
		!strings.Contains(err.Error(), "docker daemon unavailable") {
		t.Fatalf("error must identify phase and wrap cause: %v", err)
	}
	if cs.Registry() != nil || cs.Controller() != nil {
		t.Fatal("core service must not be constructed after provider initialization failure")
	}
}

func TestNewCoreServiceRejectsNilRegistry(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return nil, nil
	}

	cs, err := newCoreService(&model.HCluster{Name: "prod"}, nil)
	if err == nil {
		t.Fatal("expected nil registry to fail")
	}
	if !strings.Contains(err.Error(), "nil registry") {
		t.Fatalf("expected nil registry error, got %v", err)
	}
	if cs.Registry() != nil {
		t.Fatal("core service must not be constructed with a nil registry")
	}
}

func TestNewCoreServiceProviderInitializationSuccessUsesRegistry(t *testing.T) {
	original := newProviderRegistry
	t.Cleanup(func() { newProviderRegistry = original })

	registry := infra.NewRegistry()
	newProviderRegistry = func(context.Context) (*infra.Registry, error) {
		return registry, nil
	}

	cs, err := newCoreService(&model.HCluster{Name: "prod"}, nil)
	if err != nil {
		t.Fatalf("newCoreService: %v", err)
	}
	if cs.Registry() != registry {
		t.Fatal("core service did not use the initialized registry")
	}
}

func TestCLIExitsNonZeroOnProviderInitializationFailure(t *testing.T) {
	if os.Getenv("HELIOS_CLI_HELPER") == "1" {
		newProviderRegistry = func(context.Context) (*infra.Registry, error) {
			return nil, errors.New("injected provider failure")
		}
		manifest := filepath.Join(t.TempDir(), "cluster.hcl")
		if err := os.WriteFile(manifest, []byte(`cluster "prod" {
  service "api" {
    image = "nginx:latest"
  }
}
`), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Args = []string{"helios", "up", manifest}
		main()
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestCLIExitsNonZeroOnProviderInitializationFailure")
	cmd.Env = append(os.Environ(), "HELIOS_CLI_HELPER=1")
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected non-zero exit, got success; output:\n%s", output)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("expected exit error, got %T: %v", err, err)
	}
	if exitErr.ExitCode() == 0 {
		t.Fatalf("expected non-zero exit code; output:\n%s", output)
	}
	if !strings.Contains(string(output), "provider registry initialization") ||
		!strings.Contains(string(output), "injected provider failure") {
		t.Fatalf("expected wrapped provider failure in output:\n%s", output)
	}
}
