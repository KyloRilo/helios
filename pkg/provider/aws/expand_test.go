package aws

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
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
			if vpcRef.OutputKey != "id" {
				t.Errorf("subnet vpc_id ref: expected output key 'id', got %s", vpcRef.OutputKey)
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
			rules, ok := r.Properties["ingress_rules"].([]map[string]any)
			if !ok {
				t.Fatal("expected ingress_rules as []map[string]any")
			}
			if len(rules) != 2 {
				t.Errorf("expected 2 ingress rules, got %d", len(rules))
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
	for _, o := range outputs {
		names[o.OutputName] = true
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
