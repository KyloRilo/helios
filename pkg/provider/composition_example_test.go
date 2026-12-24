package provider_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
	"github.com/KyloRilo/helios/pkg/provider"
	"github.com/KyloRilo/helios/pkg/provider/aws"
	"github.com/KyloRilo/helios/pkg/provider/docker"
	"github.com/KyloRilo/helios/pkg/service/core"
)

// Example_providerComposition compiles the composition example used in
// docs/compute-controller.md. It is intentionally not executed because
// composeProviders initializes real Docker and AWS clients.
func Example_providerComposition() {
	_ = composeProviders
}

func composeProviders(ctx context.Context) error {
	dockerProvider, err := docker.New(ctx)
	if err != nil {
		return fmt.Errorf("initialize Docker provider: %w", err)
	}

	awsConfig := aws.Config{
		Region:          "us-east-1",
		AccessKeyID:     os.Getenv("AWS_ACCESS_KEY_ID"),
		SecretAccessKey: os.Getenv("AWS_SECRET_ACCESS_KEY"),
		SessionToken:    os.Getenv("AWS_SESSION_TOKEN"),
		EndpointURL:     os.Getenv("HELIOS_AWS_ENDPOINT_URL"),
	}
	awsProvider, err := aws.New(ctx, awsConfig)
	if err != nil {
		return fmt.Errorf("initialize AWS provider: %w", err)
	}

	return composeProviderServices(ctx, dockerProvider, awsProvider)
}

func composeProviderServices(ctx context.Context, dockerProvider, awsProvider infra.Provider) error {
	registry, err := provider.NewRegistry(dockerProvider, awsProvider)
	if err != nil {
		return fmt.Errorf("register providers: %w", err)
	}

	expanders := provider.NewDefaultExpanderRegistry()
	if err := expanders.Register(aws.NewAWSExpander()); err != nil {
		return fmt.Errorf("register AWS expander: %w", err)
	}

	desired := &model.DesiredState{
		ClusterName: "example",
		Resources: []model.DesiredResource{
			{
				ID:       model.ResourceID{Cluster: "example", Name: "web"},
				Provider: "docker",
				Service:  model.ServiceSpec{Image: "nginx:alpine"},
			},
			{
				ID:       model.ResourceID{Cluster: "example", Name: "api"},
				Provider: "aws",
				Service:  model.ServiceSpec{Image: "ami-12345678"},
			},
		},
	}
	expanded, err := infra.ExpandServices(desired, expanders)
	if err != nil {
		return fmt.Errorf("expand services: %w", err)
	}

	controller := infra.NewResourceController(registry)
	for _, resource := range expanded.Resources {
		if err := controller.ValidateResource(resource); err != nil {
			return fmt.Errorf("validate %s: %w", resource.ID.Name, err)
		}
	}
	translations, err := controller.TranslateAll(expanded)
	if err != nil {
		return fmt.Errorf("translate desired state: %w", err)
	}
	for _, translation := range translations {
		for _, warning := range translation.Warnings {
			fmt.Println(warning)
		}
	}

	planner := infra.NewInfraPlanner(infra.WithTranslator(controller))
	planner.Plan(expanded, nil, nil)
	executor := infra.NewPlanExecutor(controller)
	observer := infra.NewClusterObserver(controller)
	operationExecutor := infra.NewOperationExecutor(executor)
	reconciler := infra.NewReconciler(
		observer,
		planner,
		operationExecutor,
		infra.WithReconcilePolicy(infra.PolicyReportOnly),
		infra.WithExpanders(expanders),
	)
	coreSvc := core.NewCoreService(ctx, core.CoreArgs{
		Registry:  registry,
		Expanders: expanders,
	})
	_, _, _, _, _ = executor, observer, operationExecutor, reconciler, coreSvc
	return nil
}

type noopDockerController struct{}

func (noopDockerController) CreateNetwork(context.Context, string) error { return nil }
func (noopDockerController) RemoveNetwork(context.Context, string) error { return nil }
func (noopDockerController) ConnectNetwork(context.Context, string, string) error {
	return nil
}
func (noopDockerController) BuildImage(context.Context, *compute.Node) (string, error) {
	return "", nil
}
func (noopDockerController) CreateNode(context.Context, *compute.Node) (string, error) {
	return "", nil
}
func (noopDockerController) StartNode(context.Context, *compute.Node) error { return nil }
func (noopDockerController) ListNodes(context.Context) ([]*compute.Node, error) {
	return nil, nil
}
func (noopDockerController) StopNode(context.Context, *compute.Node) error   { return nil }
func (noopDockerController) RemoveNode(context.Context, *compute.Node) error { return nil }
func (noopDockerController) NodeStatus(context.Context, *compute.Node) (compute.Status, error) {
	return compute.Ready, nil
}
func (noopDockerController) InspectNode(context.Context, *compute.Node) (*compute.Node, error) {
	return &compute.Node{Status: compute.Ready}, nil
}
func (noopDockerController) WaitForExit(context.Context, *compute.Node) (int64, error) {
	return 0, nil
}

func TestProviderCompositionExample(t *testing.T) {
	dockerProvider, err := docker.NewWithController(noopDockerController{})
	if err != nil {
		t.Fatal(err)
	}
	awsProvider := aws.NewWithClients(nil, nil)
	if err := composeProviderServices(t.Context(), dockerProvider, awsProvider); err != nil {
		t.Fatal(err)
	}
}
