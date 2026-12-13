package aws

import (
	"context"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
)

func awsServiceResource(name, image string) model.DesiredResource {
	return model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: name},
		Provider: "aws",
		Service:  model.ServiceSpec{Image: image},
	}
}

func TestAWSExpander_Provider(t *testing.T) {
	e := NewAWSExpander()
	if e.Provider() != "aws" {
		t.Errorf("expected aws, got %s", e.Provider())
	}
}

func TestAWSExpander_ProducesConstructTree(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("web", "ami-12345")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	resources := c.Resources()
	if len(resources) != 4 {
		t.Fatalf("expected 4 resources (vpc, subnet, sg, instance), got %d", len(resources))
	}

	types := make(map[compute.ResourceType]string)
	for _, r := range resources {
		types[r.ResourceType] = r.Name
	}

	if _, ok := types[compute.ResVPC]; !ok {
		t.Error("missing VPC resource")
	}
	if _, ok := types[compute.ResSubnet]; !ok {
		t.Error("missing subnet resource")
	}
	if _, ok := types[compute.ResSecurityGroup]; !ok {
		t.Error("missing security group resource")
	}
	if _, ok := types[compute.ResInstance]; !ok {
		t.Error("missing EC2 instance resource")
	}
}

func TestAWSExpander_InstanceUsesAMIFromImage(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("web", "ami-custom")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType == compute.ResInstance {
			ami, _ := r.Properties["ami"].(string)
			if ami != "ami-custom" {
				t.Errorf("expected ami-custom, got %s", ami)
			}
			return
		}
	}
	t.Error("instance not found")
}

func TestAWSExpander_DefaultAMI(t *testing.T) {
	e := NewAWSExpander(WithDefaultAMI("ami-default"))
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "web"},
		Provider: "aws",
		Service:  model.ServiceSpec{},
	}

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType == compute.ResInstance {
			ami, _ := r.Properties["ami"].(string)
			if ami != "ami-default" {
				t.Errorf("expected ami-default, got %s", ami)
			}
			return
		}
	}
	t.Error("instance not found")
}

func TestAWSExpander_DependencyChain(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("api", "ami-123")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	resourceMap := make(map[string]*compute.Node)
	for _, r := range c.Resources() {
		resourceMap[r.Name] = r
	}

	subnet := resourceMap["api-subnet"]
	if subnet == nil {
		t.Fatal("missing subnet")
	}
	if len(subnet.DependsOn) == 0 || subnet.DependsOn[0] != "api-vpc" {
		t.Errorf("subnet should depend on vpc, got %v", subnet.DependsOn)
	}

	sg := resourceMap["api-sg"]
	if sg == nil {
		t.Fatal("missing sg")
	}
	if len(sg.DependsOn) == 0 || sg.DependsOn[0] != "api-vpc" {
		t.Errorf("sg should depend on vpc, got %v", sg.DependsOn)
	}

	instance := resourceMap["api"]
	if instance == nil {
		t.Fatal("missing instance")
	}
	hasSub, hasSG := false, false
	for _, d := range instance.DependsOn {
		if d == "api-subnet" {
			hasSub = true
		}
		if d == "api-sg" {
			hasSG = true
		}
	}
	if !hasSub || !hasSG {
		t.Errorf("instance should depend on subnet and sg, got %v", instance.DependsOn)
	}
}

func TestAWSExpander_ResourceRefsInProperties(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("web", "ami-123")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType == compute.ResSubnet {
			vpcRef, ok := r.Properties["vpc_id"].(infra.ResourceRef)
			if !ok {
				t.Fatal("subnet vpc_id should be a ResourceRef")
			}
			if vpcRef.ResourceName != "web-vpc" {
				t.Errorf("subnet vpc_id ref: expected web-vpc, got %s", vpcRef.ResourceName)
			}
			if vpcRef.OutputKey != "vpc_id" {
				t.Errorf("subnet vpc_id ref: expected output key 'vpc_id', got %s", vpcRef.OutputKey)
			}
			return
		}
	}
	t.Error("subnet not found")
}

func TestAWSExpander_PortsMappedToSecurityGroupIngress(t *testing.T) {
	e := NewAWSExpander()
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "web"},
		Provider: "aws",
		Service: model.ServiceSpec{
			Image: "ami-123",
			Ports: map[string]string{"8080": "80", "443": "443"},
		},
	}

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType == compute.ResSecurityGroup {
			rules, ok := r.Properties["ingress_rules"].([]string)
			if !ok {
				t.Fatal("expected ingress_rules as []string")
			}
			want := []string{"tcp 443 443 0.0.0.0/0", "tcp 8080 8080 0.0.0.0/0"}
			if len(rules) != len(want) {
				t.Fatalf("expected %d ingress rules, got %d: %v", len(want), len(rules), rules)
			}
			for i := range want {
				if rules[i] != want[i] {
					t.Errorf("ingress rule %d = %q, want %q", i, rules[i], want[i])
				}
			}
			return
		}
	}
	t.Error("security group not found")
}

func TestAWSExpander_UserDataFromCommand(t *testing.T) {
	e := NewAWSExpander()
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "worker"},
		Provider: "aws",
		Service: model.ServiceSpec{
			Image:   "ami-123",
			Command: "#!/bin/bash\necho hello",
		},
	}

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType == compute.ResInstance {
			ud, ok := r.Properties["user_data"].(string)
			if !ok || ud == "" {
				t.Error("expected user_data from command")
			}
			return
		}
	}
	t.Error("instance not found")
}

func TestAWSExpander_PreservesServiceDependencies(t *testing.T) {
	e := NewAWSExpander()
	resource := model.DesiredResource{
		ID:        model.ResourceID{Cluster: "prod", Name: "api"},
		Provider:  "aws",
		DependsOn: []string{"db", "cache"},
		Service:   model.ServiceSpec{Image: "ami-123"},
	}

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType == compute.ResInstance {
			hasDB, hasCache := false, false
			for _, d := range r.DependsOn {
				if d == "db" {
					hasDB = true
				}
				if d == "cache" {
					hasCache = true
				}
			}
			if !hasDB || !hasCache {
				t.Errorf("instance should preserve service deps, got %v", r.DependsOn)
			}
			return
		}
	}
	t.Error("instance not found")
}

func TestAWSExpander_ExposesOutputs(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("web", "ami-123")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	exposer, ok := c.(infra.OutputExposer)
	if !ok {
		t.Fatal("construct should implement OutputExposer")
	}

	outputs := exposer.DeclaredOutputs()
	if len(outputs) != 4 {
		t.Fatalf("expected 4 outputs, got %d", len(outputs))
	}

	names := make(map[string]bool)
	keys := make(map[string]string)
	for _, o := range outputs {
		names[o.OutputName] = true
		keys[o.OutputName] = o.OutputKey
	}
	if keys["instance_id"] != "instance_id" || keys["vpc_id"] != "vpc_id" ||
		keys["subnet_id"] != "subnet_id" || keys["security_group_id"] != "group_id" {
		t.Errorf("exposed output keys do not match provider outputs: %#v", keys)
	}

	for _, expected := range []string{"instance_id", "vpc_id", "subnet_id", "security_group_id"} {
		if !names[expected] {
			t.Errorf("missing output %q", expected)
		}
	}
}

func TestAWSExpander_ConstructName(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("my-service", "ami-123")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	if c.Name() != "my-service" {
		t.Errorf("expected construct name my-service, got %s", c.Name())
	}
}

func TestAWSExpander_EnvironmentBecomesInstanceLabels(t *testing.T) {
	e := NewAWSExpander()
	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "web"},
		Provider: "aws",
		Service: model.ServiceSpec{
			Image:       "ami-123",
			Environment: map[string]string{"env": "prod", "tier": "backend"},
		},
	}

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range c.Resources() {
		if r.ResourceType != compute.ResInstance {
			continue
		}
		if r.Labels["env"] != "prod" || r.Labels["tier"] != "backend" {
			t.Fatalf("instance labels = %#v", r.Labels)
		}
		if _, ok := r.Properties["tags"]; ok {
			t.Fatal("unused Properties[tags] should not be set")
		}
		return
	}
	t.Fatal("instance not found")
}

func TestAWSExpander_OutputKeysMatchProviderOutputs(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("web", "ami-123")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	exposer := c.(infra.OutputExposer)
	outputs := exposer.DeclaredOutputs()
	want := map[string]string{
		"instance_id":       "instance_id",
		"vpc_id":            "vpc_id",
		"subnet_id":         "subnet_id",
		"security_group_id": "group_id",
	}
	for _, out := range outputs {
		if want[out.OutputName] != out.OutputKey {
			t.Errorf("output %s key = %s, want %s", out.OutputName, out.OutputKey, want[out.OutputName])
		}
	}
}

func TestAWSExpander_NestedSecurityGroupRefsResolve(t *testing.T) {
	e := NewAWSExpander()
	resource := awsServiceResource("web", "ami-123")

	c, err := e.Expand("prod", resource)
	if err != nil {
		t.Fatal(err)
	}

	nodes := c.Resources()
	index := infra.BuildOutputIndex(nodes)
	if errs := infra.ValidateReferences(nodes, index); len(errs) != 0 {
		t.Fatalf("nested AWS refs should validate against expander declarations: %v", errs)
	}
}

func TestAWSExpandPlanExecute_ProviderInputAndOutputs(t *testing.T) {
	reg := infra.NewExpanderRegistry()
	if err := reg.Register(NewAWSExpander()); err != nil {
		t.Fatal(err)
	}
	desired := &model.DesiredState{
		SchemaVersion: 1,
		ClusterID:     "cluster-prod",
		ClusterName:   "prod",
		Revision:      "sha256:test",
		Resources: []model.DesiredResource{{
			ID:       model.ResourceID{Cluster: "prod", Name: "web"},
			Provider: "aws",
			Service: model.ServiceSpec{
				Image:       "ami-123",
				Command:     "#!/bin/sh\necho hi",
				Ports:       map[string]string{"8080": "80", "443": "443"},
				Environment: map[string]string{"env": "prod", "tier": "backend"},
				Labels:      map[string]string{"team": "platform"},
			},
		}},
	}

	expanded, err := infra.ExpandServices(desired, reg)
	if err != nil {
		t.Fatal(err)
	}
	if !expanded.Expanded || len(expanded.Resources) != 4 {
		t.Fatalf("unexpected expansion: %#v", expanded)
	}
	if expanded.Outputs["web/vpc_id"].OutputKey != "vpc_id" {
		t.Fatalf("public vpc output missing: %#v", expanded.Outputs)
	}

	capture := &capturingEC2{mockEC2: &mockEC2{
		vpcID: "vpc-123", subnetID: "subnet-456", sgID: "sg-789", instID: "i-def",
	}}
	provider := NewWithClients(capture, &mockIAM{})
	registry := infra.NewRegistry()
	if err := registry.Register(provider); err != nil {
		t.Fatal(err)
	}
	planner := infra.NewInfraPlanner(infra.WithTranslator(infra.NewResourceController(registry)))
	plan := planner.Plan(expanded, &model.ClusterResourceState{ClusterName: "prod"}, nil)
	if len(plan.Outputs) == 0 || plan.Outputs["web/vpc_id"].OutputKey != "vpc_id" {
		t.Fatalf("plan outputs missing: %#v", plan.Outputs)
	}

	state := &model.ClusterResourceState{ClusterName: "prod"}
	for _, dr := range expanded.Resources {
		state.Resources = append(state.Resources, *model.NewResourceState(dr.ID, dr.Provider, dr.EffectiveType(), model.ResourceRevisionForDesired(dr)))
	}
	executor := infra.NewPlanExecutor(infra.NewResourceController(registry))
	result := executor.Execute(t.Context(), plan, state)
	if result.HasFailures() {
		t.Fatalf("execution failed: %#v", result.FailedResources())
	}
	if capture.startInstancesCalls != 0 {
		t.Fatalf("RunInstances already starts EC2; StartInstances called %d times", capture.startInstancesCalls)
	}

	instance := capture.runInstanceInput
	if instance == nil {
		t.Fatal("expected RunInstances call")
	}
	if got := aws.ToString(instance.SubnetId); got != "subnet-456" {
		t.Fatalf("subnet_id = %q", got)
	}
	if len(instance.SecurityGroupIds) != 1 || instance.SecurityGroupIds[0] != "sg-789" {
		t.Fatalf("security_group_ids = %#v", instance.SecurityGroupIds)
	}
	if aws.ToString(instance.UserData) != "#!/bin/sh\necho hi" {
		t.Fatalf("user_data = %q", aws.ToString(instance.UserData))
	}
	tags := make(map[string]string)
	for _, tag := range instance.TagSpecifications[0].Tags {
		tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	if tags["env"] != "prod" || tags["tier"] != "backend" || tags["team"] != "platform" {
		t.Fatalf("tags = %#v", tags)
	}

	instanceState := state.ResourceByName("web")
	if instanceState == nil || instanceState.Outputs["instance_id"] != "i-def" {
		t.Fatalf("instance outputs = %#v", instanceState)
	}
	if _, err := infra.ResolvePropertiesFromStateWithOutputs(map[string]any{
		"vpc":    infra.ResourceRef{ResourceName: "web", OutputKey: "vpc_id", Ref: true},
		"subnet": infra.ResourceRef{ResourceName: "web", OutputKey: "subnet_id", Ref: true},
	}, model.ResourceID{Cluster: "prod", Name: "consumer"}, state, plan.Outputs); err != nil {
		t.Fatalf("public output resolution: %v", err)
	}
}

type capturingEC2 struct {
	*mockEC2
	runInstanceInput *ec2.RunInstancesInput
}

func (c *capturingEC2) RunInstances(ctx context.Context, input *ec2.RunInstancesInput, optFns ...func(*ec2.Options)) (*ec2.RunInstancesOutput, error) {
	c.runInstanceInput = input
	return c.mockEC2.RunInstances(ctx, input, optFns...)
}
