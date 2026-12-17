package aws

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"

	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/iam"
)

var (
	_ infra.Provider   = (*Provider)(nil)
	_ infra.Translator = (*Provider)(nil)
)

var supportedTypes = []compute.ResourceType{
	compute.ResVPC,
	compute.ResSubnet,
	compute.ResSecurityGroup,
	compute.ResRouteTable,
	compute.ResInstance,
	compute.ResEBSVolume,
	compute.ResNetInterface,
	compute.ResIAMRole,
	compute.ResIAMProfile,
}

// Provider implements infra.Provider and infra.Translator for AWS resources
// using the AWS SDK for Go v2.
type Provider struct {
	ec2 EC2API
	iam IAMAPI
}

// EC2API is the subset of the EC2 client used by the provider.
// Defined as an interface for testing without real AWS credentials.
type EC2API interface {
	CreateVpc(ctx context.Context, params *ec2.CreateVpcInput, optFns ...func(*ec2.Options)) (*ec2.CreateVpcOutput, error)
	DeleteVpc(ctx context.Context, params *ec2.DeleteVpcInput, optFns ...func(*ec2.Options)) (*ec2.DeleteVpcOutput, error)
	DescribeVpcs(ctx context.Context, params *ec2.DescribeVpcsInput, optFns ...func(*ec2.Options)) (*ec2.DescribeVpcsOutput, error)
	ModifyVpcAttribute(ctx context.Context, params *ec2.ModifyVpcAttributeInput, optFns ...func(*ec2.Options)) (*ec2.ModifyVpcAttributeOutput, error)

	CreateSubnet(ctx context.Context, params *ec2.CreateSubnetInput, optFns ...func(*ec2.Options)) (*ec2.CreateSubnetOutput, error)
	DeleteSubnet(ctx context.Context, params *ec2.DeleteSubnetInput, optFns ...func(*ec2.Options)) (*ec2.DeleteSubnetOutput, error)
	DescribeSubnets(ctx context.Context, params *ec2.DescribeSubnetsInput, optFns ...func(*ec2.Options)) (*ec2.DescribeSubnetsOutput, error)

	CreateSecurityGroup(ctx context.Context, params *ec2.CreateSecurityGroupInput, optFns ...func(*ec2.Options)) (*ec2.CreateSecurityGroupOutput, error)
	DeleteSecurityGroup(ctx context.Context, params *ec2.DeleteSecurityGroupInput, optFns ...func(*ec2.Options)) (*ec2.DeleteSecurityGroupOutput, error)
	DescribeSecurityGroups(ctx context.Context, params *ec2.DescribeSecurityGroupsInput, optFns ...func(*ec2.Options)) (*ec2.DescribeSecurityGroupsOutput, error)
	AuthorizeSecurityGroupIngress(ctx context.Context, params *ec2.AuthorizeSecurityGroupIngressInput, optFns ...func(*ec2.Options)) (*ec2.AuthorizeSecurityGroupIngressOutput, error)

	CreateRouteTable(ctx context.Context, params *ec2.CreateRouteTableInput, optFns ...func(*ec2.Options)) (*ec2.CreateRouteTableOutput, error)
	DeleteRouteTable(ctx context.Context, params *ec2.DeleteRouteTableInput, optFns ...func(*ec2.Options)) (*ec2.DeleteRouteTableOutput, error)
	DescribeRouteTables(ctx context.Context, params *ec2.DescribeRouteTablesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeRouteTablesOutput, error)

	RunInstances(ctx context.Context, params *ec2.RunInstancesInput, optFns ...func(*ec2.Options)) (*ec2.RunInstancesOutput, error)
	TerminateInstances(ctx context.Context, params *ec2.TerminateInstancesInput, optFns ...func(*ec2.Options)) (*ec2.TerminateInstancesOutput, error)
	StartInstances(ctx context.Context, params *ec2.StartInstancesInput, optFns ...func(*ec2.Options)) (*ec2.StartInstancesOutput, error)
	StopInstances(ctx context.Context, params *ec2.StopInstancesInput, optFns ...func(*ec2.Options)) (*ec2.StopInstancesOutput, error)
	DescribeInstances(ctx context.Context, params *ec2.DescribeInstancesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error)

	CreateVolume(ctx context.Context, params *ec2.CreateVolumeInput, optFns ...func(*ec2.Options)) (*ec2.CreateVolumeOutput, error)
	DeleteVolume(ctx context.Context, params *ec2.DeleteVolumeInput, optFns ...func(*ec2.Options)) (*ec2.DeleteVolumeOutput, error)
	DescribeVolumes(ctx context.Context, params *ec2.DescribeVolumesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeVolumesOutput, error)

	CreateNetworkInterface(ctx context.Context, params *ec2.CreateNetworkInterfaceInput, optFns ...func(*ec2.Options)) (*ec2.CreateNetworkInterfaceOutput, error)
	DeleteNetworkInterface(ctx context.Context, params *ec2.DeleteNetworkInterfaceInput, optFns ...func(*ec2.Options)) (*ec2.DeleteNetworkInterfaceOutput, error)
	DescribeNetworkInterfaces(ctx context.Context, params *ec2.DescribeNetworkInterfacesInput, optFns ...func(*ec2.Options)) (*ec2.DescribeNetworkInterfacesOutput, error)

	CreateTags(ctx context.Context, params *ec2.CreateTagsInput, optFns ...func(*ec2.Options)) (*ec2.CreateTagsOutput, error)
}

// IAMAPI is the subset of the IAM client used by the provider.
type IAMAPI interface {
	CreateRole(ctx context.Context, params *iam.CreateRoleInput, optFns ...func(*iam.Options)) (*iam.CreateRoleOutput, error)
	DeleteRole(ctx context.Context, params *iam.DeleteRoleInput, optFns ...func(*iam.Options)) (*iam.DeleteRoleOutput, error)
	GetRole(ctx context.Context, params *iam.GetRoleInput, optFns ...func(*iam.Options)) (*iam.GetRoleOutput, error)

	CreateInstanceProfile(ctx context.Context, params *iam.CreateInstanceProfileInput, optFns ...func(*iam.Options)) (*iam.CreateInstanceProfileOutput, error)
	DeleteInstanceProfile(ctx context.Context, params *iam.DeleteInstanceProfileInput, optFns ...func(*iam.Options)) (*iam.DeleteInstanceProfileOutput, error)
	GetInstanceProfile(ctx context.Context, params *iam.GetInstanceProfileInput, optFns ...func(*iam.Options)) (*iam.GetInstanceProfileOutput, error)
	AddRoleToInstanceProfile(ctx context.Context, params *iam.AddRoleToInstanceProfileInput, optFns ...func(*iam.Options)) (*iam.AddRoleToInstanceProfileOutput, error)
}

// New creates an AWS provider from the given configuration.
func New(ctx context.Context, cfg Config) (*Provider, error) {
	awsCfg, err := cfg.loadAWSConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("loading AWS config: %w", err)
	}
	return &Provider{
		ec2: ec2.NewFromConfig(awsCfg),
		iam: iam.NewFromConfig(awsCfg),
	}, nil
}

// NewWithClients creates an AWS provider with pre-configured API clients.
// Used for testing with mock/stub clients.
func NewWithClients(ec2Client EC2API, iamClient IAMAPI) *Provider {
	return &Provider{ec2: ec2Client, iam: iamClient}
}

func (p *Provider) Name() string { return "aws" }

func (p *Provider) SupportedTypes() []compute.ResourceType {
	return supportedTypes
}

func (p *Provider) Supports(rt compute.ResourceType) bool {
	for _, t := range supportedTypes {
		if t == rt {
			return true
		}
	}
	return false
}

func (p *Provider) Capabilities() []infra.ResourceCapability {
	caps := make([]infra.ResourceCapability, len(supportedTypes))
	for i, rt := range supportedTypes {
		caps[i] = infra.DefaultCapabilities(rt)
	}
	return caps
}

// StartsOnCreate reports that RunInstances already launches EC2 instances.
// Calling StartInstances immediately afterwards fails while the instance is
// pending or running.
func (p *Provider) StartsOnCreate(rt compute.ResourceType) bool {
	return rt == compute.ResInstance
}

func (p *Provider) Create(ctx context.Context, node *compute.Node) (string, error) {
	rt := node.EffectiveType()
	switch rt {
	case compute.ResVPC:
		return p.createVPC(ctx, node)
	case compute.ResSubnet:
		return p.createSubnet(ctx, node)
	case compute.ResSecurityGroup:
		return p.createSecurityGroup(ctx, node)
	case compute.ResRouteTable:
		return p.createRouteTable(ctx, node)
	case compute.ResInstance:
		return p.createInstance(ctx, node)
	case compute.ResEBSVolume:
		return p.createVolume(ctx, node)
	case compute.ResNetInterface:
		return p.createNetworkInterface(ctx, node)
	case compute.ResIAMRole:
		return p.createIAMRole(ctx, node)
	case compute.ResIAMProfile:
		return p.createInstanceProfile(ctx, node)
	default:
		return "", fmt.Errorf("unsupported resource type: %s", rt)
	}
}

func (p *Provider) Start(ctx context.Context, node *compute.Node) error {
	if node.EffectiveType() != compute.ResInstance {
		return fmt.Errorf("start not supported for %s", node.EffectiveType())
	}
	return p.startInstance(ctx, node)
}

func (p *Provider) Stop(ctx context.Context, node *compute.Node) error {
	if node.EffectiveType() != compute.ResInstance {
		return fmt.Errorf("stop not supported for %s", node.EffectiveType())
	}
	return p.stopInstance(ctx, node)
}

func (p *Provider) Remove(ctx context.Context, node *compute.Node) error {
	rt := node.EffectiveType()
	switch rt {
	case compute.ResVPC:
		return p.deleteVPC(ctx, node)
	case compute.ResSubnet:
		return p.deleteSubnet(ctx, node)
	case compute.ResSecurityGroup:
		return p.deleteSecurityGroup(ctx, node)
	case compute.ResRouteTable:
		return p.deleteRouteTable(ctx, node)
	case compute.ResInstance:
		return p.terminateInstance(ctx, node)
	case compute.ResEBSVolume:
		return p.deleteVolume(ctx, node)
	case compute.ResNetInterface:
		return p.deleteNetworkInterface(ctx, node)
	case compute.ResIAMRole:
		return p.deleteIAMRole(ctx, node)
	case compute.ResIAMProfile:
		return p.deleteInstanceProfile(ctx, node)
	default:
		return fmt.Errorf("unsupported resource type: %s", rt)
	}
}

func (p *Provider) Inspect(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	rt := node.EffectiveType()
	switch rt {
	case compute.ResVPC:
		return p.inspectVPC(ctx, node)
	case compute.ResSubnet:
		return p.inspectSubnet(ctx, node)
	case compute.ResSecurityGroup:
		return p.inspectSecurityGroup(ctx, node)
	case compute.ResRouteTable:
		return p.inspectRouteTable(ctx, node)
	case compute.ResInstance:
		return p.inspectInstance(ctx, node)
	case compute.ResEBSVolume:
		return p.inspectVolume(ctx, node)
	case compute.ResNetInterface:
		return p.inspectNetworkInterface(ctx, node)
	case compute.ResIAMRole:
		return p.inspectIAMRole(ctx, node)
	case compute.ResIAMProfile:
		return p.inspectInstanceProfile(ctx, node)
	default:
		return nil, fmt.Errorf("unsupported resource type: %s", rt)
	}
}

func (p *Provider) List(ctx context.Context, rt compute.ResourceType) ([]*compute.Node, error) {
	return nil, fmt.Errorf("list not yet implemented for AWS resource type %s", rt)
}

func heliosTags(node *compute.Node) map[string]string {
	tags := make(map[string]string)
	for k, v := range node.Labels {
		tags[k] = v
	}
	tags["helios:managed"] = "true"
	tags["helios:name"] = node.Name
	if node.Scope != "" {
		tags["helios:scope"] = node.Scope
	}
	return tags
}
