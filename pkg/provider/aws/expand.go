package aws

import (
	"fmt"
	"sort"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// AWSExpander converts a service-level DesiredResource into an AWS construct
// tree containing EC2 instance, security group, and optionally VPC/subnet
// resources. This is Core's internal expansion — users declare services,
// the expander produces the AWS infrastructure.
type AWSExpander struct {
	defaultAMI          string
	defaultInstanceType string
	defaultVPCCIDR      string
	defaultSubnetCIDR   string
}

type AWSExpanderOption func(*AWSExpander)

func WithDefaultAMI(ami string) AWSExpanderOption {
	return func(e *AWSExpander) { e.defaultAMI = ami }
}

func WithDefaultInstanceType(t string) AWSExpanderOption {
	return func(e *AWSExpander) { e.defaultInstanceType = t }
}

func NewAWSExpander(opts ...AWSExpanderOption) *AWSExpander {
	e := &AWSExpander{
		defaultAMI:          "ami-0c55b159cbfafe1f0",
		defaultInstanceType: "t3.micro",
		defaultVPCCIDR:      "10.0.0.0/16",
		defaultSubnetCIDR:   "10.0.1.0/24",
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

func (e *AWSExpander) Provider() string { return "aws" }

func (e *AWSExpander) Expand(clusterName string, resource model.DesiredResource) (infra.Construct, error) {
	svc := resource.Service
	c := infra.NewConstruct(resource.ID.Name)

	// VPC
	vpc := &compute.Node{
		Name:         resource.ID.Name + "-vpc",
		ResourceType: compute.ResVPC,
		Status:       compute.Ready,
		Properties: map[string]any{
			"cidr_block":              e.defaultVPCCIDR,
			"enable_dns_support":      true,
			"enable_dns_hostnames":    true,
			infra.ProviderMetadataKey: "aws",
		},
	}
	if err := c.AddResource(vpc); err != nil {
		return nil, err
	}

	// Subnet
	subnet := &compute.Node{
		Name:         resource.ID.Name + "-subnet",
		ResourceType: compute.ResSubnet,
		Status:       compute.Ready,
		Properties: map[string]any{
			"cidr_block":              e.defaultSubnetCIDR,
			"vpc_id":                  infra.ResourceRef{ResourceName: vpc.Name, OutputKey: "vpc_id", Ref: true},
			infra.ProviderMetadataKey: "aws",
		},
		DependsOn: []string{vpc.Name},
	}
	if err := c.AddResource(subnet); err != nil {
		return nil, err
	}

	// Security group
	sg := &compute.Node{
		Name:         resource.ID.Name + "-sg",
		ResourceType: compute.ResSecurityGroup,
		Status:       compute.Ready,
		Properties: map[string]any{
			"vpc_id":                  infra.ResourceRef{ResourceName: vpc.Name, OutputKey: "vpc_id", Ref: true},
			"description":             fmt.Sprintf("Security group for %s", resource.ID.Name),
			infra.ProviderMetadataKey: "aws",
		},
		DependsOn: []string{vpc.Name},
	}

	if len(svc.Ports) > 0 {
		hostPorts := make([]string, 0, len(svc.Ports))
		for hostPort := range svc.Ports {
			hostPorts = append(hostPorts, hostPort)
		}
		sort.Strings(hostPorts)
		ingress := make([]string, 0, len(svc.Ports))
		for _, hostPort := range hostPorts {
			// Security groups protect the EC2 host, so expose the host port.
			ingress = append(ingress, fmt.Sprintf("tcp %s %s 0.0.0.0/0", hostPort, hostPort))
		}
		sg.Properties["ingress_rules"] = ingress
	}

	if err := c.AddResource(sg); err != nil {
		return nil, err
	}

	// EC2 instance
	ami := e.defaultAMI
	instanceType := e.defaultInstanceType
	if svc.Image != "" {
		ami = svc.Image
	}

	labels := make(map[string]string, len(svc.Labels)+len(svc.Environment))
	for key, value := range svc.Labels {
		labels[key] = value
	}
	for key, value := range svc.Environment {
		labels[key] = value
	}

	instance := &compute.Node{
		Name:         resource.ID.Name,
		ResourceType: compute.ResInstance,
		Status:       compute.Ready,
		Hostname:     svc.Hostname,
		Labels:       labels,
		Properties: map[string]any{
			"ami":           ami,
			"instance_type": instanceType,
			"subnet_id":     infra.ResourceRef{ResourceName: subnet.Name, OutputKey: "subnet_id", Ref: true},
			"security_group_ids": []any{
				infra.ResourceRef{ResourceName: sg.Name, OutputKey: "group_id", Ref: true},
			},
			infra.ProviderMetadataKey: "aws",
		},
		DependsOn: []string{subnet.Name, sg.Name},
	}

	if svc.Command != "" {
		instance.Properties["user_data"] = svc.Command
	}

	if resource.DependsOn != nil {
		instance.DependsOn = append(instance.DependsOn, resource.DependsOn...)
	}

	if err := c.AddResource(instance); err != nil {
		return nil, err
	}

	// Expose outputs for cross-service references. Output keys match the
	// keys the AWS provider writes into Node.Outputs.
	infra.DeclareOutputs(vpc, infra.OutputDeclaration{Name: "vpc_id", Type: "id"})
	infra.DeclareOutputs(subnet, infra.OutputDeclaration{Name: "subnet_id", Type: "id"})
	infra.DeclareOutputs(sg, infra.OutputDeclaration{Name: "group_id", Type: "id"})
	infra.DeclareOutputs(instance, infra.OutputDeclaration{Name: "instance_id", Type: "id"})
	for _, output := range []struct {
		name, resource, key string
	}{
		{"instance_id", resource.ID.Name, "instance_id"},
		{"vpc_id", vpc.Name, "vpc_id"},
		{"subnet_id", subnet.Name, "subnet_id"},
		{"security_group_id", sg.Name, "group_id"},
	} {
		if err := c.ExposeOutput(output.name, output.resource, output.key); err != nil {
			return nil, err
		}
	}

	return c, nil
}
