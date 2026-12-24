package compute

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	computemodel "github.com/KyloRilo/helios/pkg/model/compute"
)

func testAWSNode(status computemodel.Status) *computemodel.Node {
	return computemodel.NewNode(
		computemodel.WithName("legacy-aws-node"),
		computemodel.WithStatus(status),
		computemodel.WithContext(&computemodel.Context{Path: "."}),
	)
}

func TestAwsCtrlDoesNotEmbedNilShim(t *testing.T) {
	a := AwsCtrl{}
	if err := a.createNetwork(t.Context(), "network"); !errors.Is(err, ErrLegacyAWSUnsupported) {
		t.Fatalf("createNetwork() error = %v, want ErrLegacyAWSUnsupported", err)
	}
}

func TestAwsCtrlAllShimOperationsReturnUnsupportedErrors(t *testing.T) {
	tests := []struct {
		name string
		call func(AwsCtrl) error
	}{
		{
			name: "createNetwork",
			call: func(a AwsCtrl) error {
				return a.createNetwork(t.Context(), "network")
			},
		},
		{
			name: "removeNetwork",
			call: func(a AwsCtrl) error {
				return a.removeNetwork(t.Context(), "network")
			},
		},
		{
			name: "connectNetwork",
			call: func(a AwsCtrl) error {
				return a.connectNetwork(t.Context(), "container", "network")
			},
		},
		{
			name: "buildImage",
			call: func(a AwsCtrl) error {
				return a.buildImage(t.Context(), testAWSNode(computemodel.Ready))
			},
		},
		{
			name: "createNode",
			call: func(a AwsCtrl) error {
				id, err := a.createNode(t.Context(), testAWSNode(computemodel.Ready))
				if id != "" {
					return fmt.Errorf("id = %q, want empty", id)
				}
				return err
			},
		},
		{
			name: "startNode",
			call: func(a AwsCtrl) error {
				return a.startNode(t.Context(), testAWSNode(computemodel.Created))
			},
		},
		{
			name: "listNodes",
			call: func(a AwsCtrl) error {
				nodes, err := a.listNodes(t.Context())
				if nodes != nil {
					return fmt.Errorf("nodes = %v, want nil", nodes)
				}
				return err
			},
		},
		{
			name: "stopNode",
			call: func(a AwsCtrl) error {
				return a.stopNode(t.Context(), testAWSNode(computemodel.Up))
			},
		},
		{
			name: "removeNode",
			call: func(a AwsCtrl) error {
				return a.removeNode(t.Context(), testAWSNode(computemodel.Created))
			},
		},
		{
			name: "nodeStatus",
			call: func(a AwsCtrl) error {
				status, err := a.nodeStatus(t.Context(), testAWSNode(computemodel.Up))
				if status != computemodel.Status("") {
					return fmt.Errorf("status = %q, want empty", status)
				}
				return err
			},
		},
		{
			name: "inspectNode",
			call: func(a AwsCtrl) error {
				node, err := a.inspectNode(t.Context(), testAWSNode(computemodel.Up))
				if node != nil {
					return fmt.Errorf("node = %#v, want nil", node)
				}
				return err
			},
		},
		{
			name: "waitForExit",
			call: func(a AwsCtrl) error {
				code, err := a.waitForExit(t.Context(), testAWSNode(computemodel.Up))
				if code != int64(0) {
					return fmt.Errorf("code = %d, want 0", code)
				}
				return err
			},
		},
	}

	a := AwsCtrl{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call(a)
			if !errors.Is(err, ErrLegacyAWSUnsupported) {
				t.Fatalf("error = %v, want ErrLegacyAWSUnsupported", err)
			}
			if !strings.Contains(err.Error(), tt.name) {
				t.Errorf("error = %q, want operation name %q", err, tt.name)
			}
			if !strings.Contains(err.Error(), "pkg/provider/aws") {
				t.Errorf("error = %q, want supported provider path", err)
			}
		})
	}
}

func TestAwsCtrlPublicLifecycleOperationsDoNotPanic(t *testing.T) {
	ctrl, err := NewComputeController(t.Context(), ControllerArgs{AwsCreds: &AwsCreds{}})
	if err != nil {
		t.Fatalf("NewComputeController() error = %v", err)
	}

	tests := []struct {
		name string
		call func(ComputeController) error
	}{
		{
			name: "CreateNetwork",
			call: func(c ComputeController) error {
				return c.CreateNetwork(t.Context(), "network")
			},
		},
		{
			name: "RemoveNetwork",
			call: func(c ComputeController) error {
				return c.RemoveNetwork(t.Context(), "network")
			},
		},
		{
			name: "ConnectNetwork",
			call: func(c ComputeController) error {
				return c.ConnectNetwork(t.Context(), "container", "network")
			},
		},
		{
			name: "BuildImage",
			call: func(c ComputeController) error {
				image, err := c.BuildImage(t.Context(), testAWSNode(computemodel.Ready))
				if image != "" {
					return fmt.Errorf("image = %q, want empty", image)
				}
				return err
			},
		},
		{
			name: "CreateNode",
			call: func(c ComputeController) error {
				id, err := c.CreateNode(t.Context(), testAWSNode(computemodel.Ready))
				if id != "" {
					return fmt.Errorf("id = %q, want empty", id)
				}
				return err
			},
		},
		{
			name: "StartNode",
			call: func(c ComputeController) error {
				return c.StartNode(t.Context(), testAWSNode(computemodel.Created))
			},
		},
		{
			name: "ListNodes",
			call: func(c ComputeController) error {
				nodes, err := c.ListNodes(t.Context())
				if nodes != nil {
					return fmt.Errorf("nodes = %v, want nil", nodes)
				}
				return err
			},
		},
		{
			name: "StopNode",
			call: func(c ComputeController) error {
				return c.StopNode(t.Context(), testAWSNode(computemodel.Up))
			},
		},
		{
			name: "RemoveNode",
			call: func(c ComputeController) error {
				return c.RemoveNode(t.Context(), testAWSNode(computemodel.Created))
			},
		},
		{
			name: "NodeStatus",
			call: func(c ComputeController) error {
				status, err := c.NodeStatus(t.Context(), testAWSNode(computemodel.Up))
				if status != computemodel.Status("") {
					return fmt.Errorf("status = %q, want empty", status)
				}
				return err
			},
		},
		{
			name: "InspectNode",
			call: func(c ComputeController) error {
				node, err := c.InspectNode(t.Context(), testAWSNode(computemodel.Up))
				if node != nil {
					return fmt.Errorf("node = %#v, want nil", node)
				}
				return err
			},
		},
		{
			name: "WaitForExit",
			call: func(c ComputeController) error {
				code, err := c.WaitForExit(t.Context(), testAWSNode(computemodel.Up))
				if code != int64(0) {
					return fmt.Errorf("code = %d, want 0", code)
				}
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(ctrl); !errors.Is(err, ErrLegacyAWSUnsupported) {
				t.Fatalf("error = %v, want ErrLegacyAWSUnsupported", err)
			}
		})
	}
}

func TestNewAwsCtrlCredentialValidation(t *testing.T) {
	const (
		accessKey = "access-key-canary"
		secretKey = "secret-key-canary"
		session   = "session-token-canary"
	)

	tests := []struct {
		name     string
		creds    AwsCreds
		wantErr  string
		wantCode string
	}{
		{
			name:  "default credential chain",
			creds: AwsCreds{},
		},
		{
			name:  "static credentials",
			creds: AwsCreds{AccessKeyID: accessKey, SecretAccessKey: secretKey},
		},
		{
			name:  "static credentials with session token",
			creds: AwsCreds{AccessKeyID: accessKey, SecretAccessKey: secretKey, SessionToken: session},
		},
		{
			name:     "access key only",
			creds:    AwsCreds{AccessKeyID: accessKey},
			wantErr:  "secret access key",
			wantCode: accessKey,
		},
		{
			name:     "secret key only",
			creds:    AwsCreds{SecretAccessKey: secretKey},
			wantErr:  "access key ID",
			wantCode: secretKey,
		},
		{
			name:     "session token only",
			creds:    AwsCreds{SessionToken: session},
			wantErr:  "session token",
			wantCode: session,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shim, err := newAwsCtrl(t.Context(), tt.creds)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("newAwsCtrl() error = %v", err)
				}
				if _, ok := shim.(AwsCtrl); !ok {
					t.Fatalf("newAwsCtrl() shim = %T, want AwsCtrl", shim)
				}
				return
			}

			if err == nil {
				t.Fatal("newAwsCtrl() error = nil, want validation error")
			}
			if !errors.Is(err, errInvalidAWSCredentials) {
				t.Errorf("error = %v, want errInvalidAWSCredentials", err)
			}
			if !strings.Contains(err.Error(), "legacy AWS compute controller") {
				t.Errorf("error = %q, want construction phase", err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want missing field %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), tt.wantCode) {
				t.Errorf("error = %q, must not contain credential value", err)
			}
		})
	}
}

func TestNewAwsCtrlContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	shim, err := newAwsCtrl(ctx, AwsCreds{})
	if err == nil {
		t.Fatal("newAwsCtrl() error = nil, want context error")
	}
	if shim != nil {
		t.Fatalf("newAwsCtrl() shim = %T, want nil", shim)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "legacy AWS compute controller") {
		t.Errorf("error = %q, want construction phase", err)
	}
}

func TestNewComputeControllerAWSFailureReturnsError(t *testing.T) {
	const accessKey = "access-key-canary"

	ctrl, err := NewComputeController(t.Context(), ControllerArgs{
		AwsCreds: &AwsCreds{AccessKeyID: accessKey},
	})
	if err == nil {
		t.Fatal("NewComputeController() error = nil, want validation error")
	}
	if ctrl != nil {
		t.Fatalf("NewComputeController() controller = %T, want nil", ctrl)
	}
	if !errors.Is(err, errInvalidAWSCredentials) {
		t.Errorf("error = %v, want errInvalidAWSCredentials", err)
	}
	if !strings.Contains(err.Error(), "legacy AWS compute controller initialization") {
		t.Errorf("error = %q, want initialization phase", err)
	}
	if strings.Contains(err.Error(), accessKey) {
		t.Errorf("error = %q, must not contain credential value", err)
	}
}

func TestNewComputeControllerAWSSuccessIsNotDocker(t *testing.T) {
	ctrl, err := NewComputeController(t.Context(), ControllerArgs{AwsCreds: &AwsCreds{}})
	if err != nil {
		t.Fatalf("NewComputeController() error = %v", err)
	}

	comp, ok := ctrl.(CompImpl)
	if !ok {
		t.Fatalf("NewComputeController() controller = %T, want CompImpl", ctrl)
	}
	if _, ok := comp.CtrlShim.(AwsCtrl); !ok {
		t.Fatalf("NewComputeController() shim = %T, want AwsCtrl", comp.CtrlShim)
	}
	if _, ok := comp.CtrlShim.(*DockerCtrl); ok {
		t.Fatal("NewComputeController() selected Docker instead of legacy AWS")
	}
	if ctrl.GetProvider() != "" {
		t.Errorf("GetProvider() = %q, want unchanged empty provider", ctrl.GetProvider())
	}
}
