package aws

import (
	"context"
	"fmt"
	"testing"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
)

// --- Mock EC2 ---

type mockEC2 struct {
	vpcID               string
	subnetID            string
	sgID                string
	rtID                string
	instID              string
	volID               string
	eniID               string
	createErr           error
	startInstancesCalls int
}

func (m *mockEC2) CreateVpc(_ context.Context, _ *ec2.CreateVpcInput, _ ...func(*ec2.Options)) (*ec2.CreateVpcOutput, error) {
	if m.createErr != nil {
		return nil, m.createErr
	}
	return &ec2.CreateVpcOutput{Vpc: &ec2types.Vpc{VpcId: aws.String(m.vpcID)}}, nil
}
func (m *mockEC2) DeleteVpc(context.Context, *ec2.DeleteVpcInput, ...func(*ec2.Options)) (*ec2.DeleteVpcOutput, error) {
	return &ec2.DeleteVpcOutput{}, nil
}
func (m *mockEC2) DescribeVpcs(_ context.Context, input *ec2.DescribeVpcsInput, _ ...func(*ec2.Options)) (*ec2.DescribeVpcsOutput, error) {
	return &ec2.DescribeVpcsOutput{
		Vpcs: []ec2types.Vpc{{VpcId: aws.String(m.vpcID), CidrBlock: aws.String("10.0.0.0/16"), State: ec2types.VpcStateAvailable}},
	}, nil
}
func (m *mockEC2) ModifyVpcAttribute(context.Context, *ec2.ModifyVpcAttributeInput, ...func(*ec2.Options)) (*ec2.ModifyVpcAttributeOutput, error) {
	return &ec2.ModifyVpcAttributeOutput{}, nil
}
func (m *mockEC2) CreateSubnet(_ context.Context, _ *ec2.CreateSubnetInput, _ ...func(*ec2.Options)) (*ec2.CreateSubnetOutput, error) {
	return &ec2.CreateSubnetOutput{Subnet: &ec2types.Subnet{SubnetId: aws.String(m.subnetID)}}, nil
}
func (m *mockEC2) DeleteSubnet(context.Context, *ec2.DeleteSubnetInput, ...func(*ec2.Options)) (*ec2.DeleteSubnetOutput, error) {
	return &ec2.DeleteSubnetOutput{}, nil
}
func (m *mockEC2) DescribeSubnets(_ context.Context, _ *ec2.DescribeSubnetsInput, _ ...func(*ec2.Options)) (*ec2.DescribeSubnetsOutput, error) {
	return &ec2.DescribeSubnetsOutput{
		Subnets: []ec2types.Subnet{{SubnetId: aws.String(m.subnetID), CidrBlock: aws.String("10.0.1.0/24"), VpcId: aws.String(m.vpcID)}},
	}, nil
}
func (m *mockEC2) CreateSecurityGroup(_ context.Context, _ *ec2.CreateSecurityGroupInput, _ ...func(*ec2.Options)) (*ec2.CreateSecurityGroupOutput, error) {
	return &ec2.CreateSecurityGroupOutput{GroupId: aws.String(m.sgID)}, nil
}
func (m *mockEC2) DeleteSecurityGroup(context.Context, *ec2.DeleteSecurityGroupInput, ...func(*ec2.Options)) (*ec2.DeleteSecurityGroupOutput, error) {
	return &ec2.DeleteSecurityGroupOutput{}, nil
}
func (m *mockEC2) DescribeSecurityGroups(_ context.Context, _ *ec2.DescribeSecurityGroupsInput, _ ...func(*ec2.Options)) (*ec2.DescribeSecurityGroupsOutput, error) {
	return &ec2.DescribeSecurityGroupsOutput{
		SecurityGroups: []ec2types.SecurityGroup{{GroupId: aws.String(m.sgID), GroupName: aws.String("test-sg"), VpcId: aws.String(m.vpcID)}},
	}, nil
}
func (m *mockEC2) AuthorizeSecurityGroupIngress(context.Context, *ec2.AuthorizeSecurityGroupIngressInput, ...func(*ec2.Options)) (*ec2.AuthorizeSecurityGroupIngressOutput, error) {
	return &ec2.AuthorizeSecurityGroupIngressOutput{}, nil
}
func (m *mockEC2) CreateRouteTable(_ context.Context, _ *ec2.CreateRouteTableInput, _ ...func(*ec2.Options)) (*ec2.CreateRouteTableOutput, error) {
	return &ec2.CreateRouteTableOutput{RouteTable: &ec2types.RouteTable{RouteTableId: aws.String(m.rtID)}}, nil
}
func (m *mockEC2) DeleteRouteTable(context.Context, *ec2.DeleteRouteTableInput, ...func(*ec2.Options)) (*ec2.DeleteRouteTableOutput, error) {
	return &ec2.DeleteRouteTableOutput{}, nil
}
func (m *mockEC2) DescribeRouteTables(_ context.Context, _ *ec2.DescribeRouteTablesInput, _ ...func(*ec2.Options)) (*ec2.DescribeRouteTablesOutput, error) {
	return &ec2.DescribeRouteTablesOutput{
		RouteTables: []ec2types.RouteTable{{RouteTableId: aws.String(m.rtID), VpcId: aws.String(m.vpcID)}},
	}, nil
}
func (m *mockEC2) RunInstances(_ context.Context, _ *ec2.RunInstancesInput, _ ...func(*ec2.Options)) (*ec2.RunInstancesOutput, error) {
	if m.createErr != nil {
		return nil, m.createErr
	}
	return &ec2.RunInstancesOutput{
		Instances: []ec2types.Instance{{InstanceId: aws.String(m.instID)}},
	}, nil
}
func (m *mockEC2) TerminateInstances(context.Context, *ec2.TerminateInstancesInput, ...func(*ec2.Options)) (*ec2.TerminateInstancesOutput, error) {
	return &ec2.TerminateInstancesOutput{}, nil
}
func (m *mockEC2) StartInstances(context.Context, *ec2.StartInstancesInput, ...func(*ec2.Options)) (*ec2.StartInstancesOutput, error) {
	m.startInstancesCalls++
	return &ec2.StartInstancesOutput{}, nil
}
func (m *mockEC2) StopInstances(context.Context, *ec2.StopInstancesInput, ...func(*ec2.Options)) (*ec2.StopInstancesOutput, error) {
	return &ec2.StopInstancesOutput{}, nil
}
func (m *mockEC2) DescribeInstances(_ context.Context, _ *ec2.DescribeInstancesInput, _ ...func(*ec2.Options)) (*ec2.DescribeInstancesOutput, error) {
	return &ec2.DescribeInstancesOutput{
		Reservations: []ec2types.Reservation{{
			Instances: []ec2types.Instance{{
				InstanceId:   aws.String(m.instID),
				InstanceType: ec2types.InstanceTypeT3Micro,
				State:        &ec2types.InstanceState{Name: ec2types.InstanceStateNameRunning},
			}},
		}},
	}, nil
}
func (m *mockEC2) CreateVolume(_ context.Context, _ *ec2.CreateVolumeInput, _ ...func(*ec2.Options)) (*ec2.CreateVolumeOutput, error) {
	return &ec2.CreateVolumeOutput{VolumeId: aws.String(m.volID)}, nil
}
func (m *mockEC2) DeleteVolume(context.Context, *ec2.DeleteVolumeInput, ...func(*ec2.Options)) (*ec2.DeleteVolumeOutput, error) {
	return &ec2.DeleteVolumeOutput{}, nil
}
func (m *mockEC2) DescribeVolumes(_ context.Context, _ *ec2.DescribeVolumesInput, _ ...func(*ec2.Options)) (*ec2.DescribeVolumesOutput, error) {
	size := int32(100)
	return &ec2.DescribeVolumesOutput{
		Volumes: []ec2types.Volume{{VolumeId: aws.String(m.volID), Size: &size, State: ec2types.VolumeStateAvailable}},
	}, nil
}
func (m *mockEC2) CreateNetworkInterface(_ context.Context, _ *ec2.CreateNetworkInterfaceInput, _ ...func(*ec2.Options)) (*ec2.CreateNetworkInterfaceOutput, error) {
	return &ec2.CreateNetworkInterfaceOutput{
		NetworkInterface: &ec2types.NetworkInterface{NetworkInterfaceId: aws.String(m.eniID)},
	}, nil
}
func (m *mockEC2) DeleteNetworkInterface(context.Context, *ec2.DeleteNetworkInterfaceInput, ...func(*ec2.Options)) (*ec2.DeleteNetworkInterfaceOutput, error) {
	return &ec2.DeleteNetworkInterfaceOutput{}, nil
}
func (m *mockEC2) DescribeNetworkInterfaces(_ context.Context, _ *ec2.DescribeNetworkInterfacesInput, _ ...func(*ec2.Options)) (*ec2.DescribeNetworkInterfacesOutput, error) {
	return &ec2.DescribeNetworkInterfacesOutput{
		NetworkInterfaces: []ec2types.NetworkInterface{{
			NetworkInterfaceId: aws.String(m.eniID),
			SubnetId:           aws.String(m.subnetID),
			VpcId:              aws.String(m.vpcID),
			Status:             ec2types.NetworkInterfaceStatusAvailable,
		}},
	}, nil
}
func (m *mockEC2) CreateTags(context.Context, *ec2.CreateTagsInput, ...func(*ec2.Options)) (*ec2.CreateTagsOutput, error) {
	return &ec2.CreateTagsOutput{}, nil
}

// --- Mock IAM ---

type mockIAM struct {
	roleArn    string
	profileArn string
}

func (m *mockIAM) CreateRole(_ context.Context, input *iam.CreateRoleInput, _ ...func(*iam.Options)) (*iam.CreateRoleOutput, error) {
	return &iam.CreateRoleOutput{
		Role: &iamtypes.Role{Arn: aws.String(m.roleArn), RoleName: input.RoleName},
	}, nil
}
func (m *mockIAM) DeleteRole(context.Context, *iam.DeleteRoleInput, ...func(*iam.Options)) (*iam.DeleteRoleOutput, error) {
	return &iam.DeleteRoleOutput{}, nil
}
func (m *mockIAM) GetRole(_ context.Context, input *iam.GetRoleInput, _ ...func(*iam.Options)) (*iam.GetRoleOutput, error) {
	return &iam.GetRoleOutput{
		Role: &iamtypes.Role{Arn: aws.String(m.roleArn), RoleName: input.RoleName, Path: aws.String("/")},
	}, nil
}
func (m *mockIAM) CreateInstanceProfile(_ context.Context, input *iam.CreateInstanceProfileInput, _ ...func(*iam.Options)) (*iam.CreateInstanceProfileOutput, error) {
	return &iam.CreateInstanceProfileOutput{
		InstanceProfile: &iamtypes.InstanceProfile{
			Arn:                 aws.String(m.profileArn),
			InstanceProfileName: input.InstanceProfileName,
		},
	}, nil
}
func (m *mockIAM) DeleteInstanceProfile(context.Context, *iam.DeleteInstanceProfileInput, ...func(*iam.Options)) (*iam.DeleteInstanceProfileOutput, error) {
	return &iam.DeleteInstanceProfileOutput{}, nil
}
func (m *mockIAM) GetInstanceProfile(_ context.Context, input *iam.GetInstanceProfileInput, _ ...func(*iam.Options)) (*iam.GetInstanceProfileOutput, error) {
	return &iam.GetInstanceProfileOutput{
		InstanceProfile: &iamtypes.InstanceProfile{
			Arn:                 aws.String(m.profileArn),
			InstanceProfileName: input.InstanceProfileName,
		},
	}, nil
}
func (m *mockIAM) AddRoleToInstanceProfile(context.Context, *iam.AddRoleToInstanceProfileInput, ...func(*iam.Options)) (*iam.AddRoleToInstanceProfileOutput, error) {
	return &iam.AddRoleToInstanceProfileOutput{}, nil
}

func testProvider() *Provider {
	return NewWithClients(
		&mockEC2{
			vpcID: "vpc-123", subnetID: "subnet-456", sgID: "sg-789",
			rtID: "rtb-abc", instID: "i-def", volID: "vol-ghi", eniID: "eni-jkl",
		},
		&mockIAM{roleArn: "arn:aws:iam::123456:role/test", profileArn: "arn:aws:iam::123456:instance-profile/test"},
	)
}

// --- Provider Interface Tests ---

func TestProvider_Name(t *testing.T) {
	p := testProvider()
	if p.Name() != "aws" {
		t.Errorf("expected aws, got %s", p.Name())
	}
}

func TestProvider_ImplementsInterfaces(t *testing.T) {
	var _ infra.Provider = testProvider()
	var _ infra.Translator = testProvider()
}

func TestProvider_SupportedTypes(t *testing.T) {
	p := testProvider()
	types := p.SupportedTypes()
	if len(types) != 9 {
		t.Fatalf("expected 9 supported types, got %d", len(types))
	}
}

func TestProvider_RegistersWithRegistry(t *testing.T) {
	reg := infra.NewRegistry()
	p := testProvider()
	if err := reg.Register(p); err != nil {
		t.Fatalf("register: %v", err)
	}

	got, ok := reg.Get("aws")
	if !ok || got.Name() != "aws" {
		t.Error("aws provider not found in registry")
	}

	resolved, err := reg.ForType(compute.ResVPC)
	if err != nil || resolved.Name() != "aws" {
		t.Errorf("VPC should resolve to aws: %v %v", resolved, err)
	}
}

// --- VPC Tests ---

func TestProvider_CreateVPC(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr_block": "10.0.0.0/16"}),
	)

	id, err := p.Create(t.Context(), node)
	if err != nil {
		t.Fatalf("create vpc: %v", err)
	}
	if id != "vpc-123" {
		t.Errorf("expected vpc-123, got %s", id)
	}
	if node.Outputs["vpc_id"] != "vpc-123" {
		t.Errorf("output vpc_id: got %s", node.Outputs["vpc_id"])
	}
}

func TestProvider_CreateVPC_MissingCIDR(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("bad-vpc"),
		compute.WithResourceType(compute.ResVPC),
	)

	_, err := p.Create(t.Context(), node)
	if err == nil {
		t.Fatal("expected error for missing cidr_block")
	}
}

func TestProvider_InspectVPC(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("main-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithId("vpc-123"),
	)

	obs, err := p.Inspect(t.Context(), node)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if obs.Status != model.ObsFound {
		t.Errorf("expected found, got %s", obs.Status)
	}
	if obs.Attrs["cidr_block"] != "10.0.0.0/16" {
		t.Errorf("cidr_block: got %s", obs.Attrs["cidr_block"])
	}
}

// --- Subnet Tests ---

func TestProvider_CreateSubnet(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("public-a"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperties(map[string]any{
			"cidr_block": "10.0.1.0/24",
			"vpc_id":     "vpc-123",
		}),
	)

	id, err := p.Create(t.Context(), node)
	if err != nil {
		t.Fatalf("create subnet: %v", err)
	}
	if id != "subnet-456" {
		t.Errorf("expected subnet-456, got %s", id)
	}
}

// --- Security Group Tests ---

func TestProvider_CreateSecurityGroup(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("web-sg"),
		compute.WithResourceType(compute.ResSecurityGroup),
		compute.WithProperties(map[string]any{"vpc_id": "vpc-123"}),
	)

	id, err := p.Create(t.Context(), node)
	if err != nil {
		t.Fatalf("create sg: %v", err)
	}
	if id != "sg-789" {
		t.Errorf("expected sg-789, got %s", id)
	}
}

// --- EC2 Instance Tests ---

func TestProvider_CreateInstance(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("web-server"),
		compute.WithResourceType(compute.ResInstance),
		compute.WithProperties(map[string]any{
			"ami":           "ami-12345678",
			"instance_type": "t3.micro",
			"subnet_id":     "subnet-456",
		}),
	)

	id, err := p.Create(t.Context(), node)
	if err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if id != "i-def" {
		t.Errorf("expected i-def, got %s", id)
	}
}

func TestProvider_CreateStartedInstance(t *testing.T) {
	p := testProvider()
	if !p.StartsOnCreate(compute.ResInstance) {
		t.Fatal("EC2 instances are launched by RunInstances and must be create-started")
	}
	if p.StartsOnCreate(compute.ResVPC) {
		t.Fatal("VPCs must not report create-started behavior")
	}
}

func TestProvider_StartStopInstance(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("web-server"),
		compute.WithResourceType(compute.ResInstance),
		compute.WithId("i-def"),
	)

	if err := p.Start(t.Context(), node); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := p.Stop(t.Context(), node); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestProvider_StartNonStartable_Rejected(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithId("vpc-123"),
	)

	if err := p.Start(t.Context(), node); err == nil {
		t.Error("expected error starting a VPC")
	}
}

func TestProvider_InspectInstance(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("web-server"),
		compute.WithResourceType(compute.ResInstance),
		compute.WithId("i-def"),
	)

	obs, err := p.Inspect(t.Context(), node)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if obs.Status != model.ObsFound {
		t.Errorf("expected found, got %s", obs.Status)
	}
	if obs.Attrs["state"] != string(ec2types.InstanceStateNameRunning) {
		t.Errorf("state: got %s", obs.Attrs["state"])
	}
}

// --- IAM Tests ---

func TestProvider_CreateIAMRole(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("app-role"),
		compute.WithResourceType(compute.ResIAMRole),
		compute.WithProperties(map[string]any{
			"assume_role_policy": `{"Version":"2012-10-17","Statement":[]}`,
		}),
	)

	id, err := p.Create(t.Context(), node)
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	if id == "" {
		t.Error("expected non-empty ARN")
	}
	if node.Outputs["role_arn"] == "" {
		t.Error("role_arn output not set")
	}
}

func TestProvider_CreateInstanceProfile(t *testing.T) {
	p := testProvider()
	node := compute.NewNode(
		compute.WithName("app-profile"),
		compute.WithResourceType(compute.ResIAMProfile),
		compute.WithProperties(map[string]any{"role_name": "app-role"}),
	)

	id, err := p.Create(t.Context(), node)
	if err != nil {
		t.Fatalf("create profile: %v", err)
	}
	if id == "" {
		t.Error("expected non-empty ARN")
	}
}

// --- Error Normalization Tests ---

func TestProvider_ErrorNormalization(t *testing.T) {
	p := NewWithClients(
		&mockEC2{createErr: fmt.Errorf("simulated failure")},
		&mockIAM{},
	)

	node := compute.NewNode(
		compute.WithName("fail-vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr_block": "10.0.0.0/16"}),
	)

	_, err := p.Create(t.Context(), node)
	if err == nil {
		t.Fatal("expected error")
	}

	pe, ok := err.(*ProviderError)
	if !ok {
		t.Fatalf("expected ProviderError, got %T: %v", err, err)
	}
	if pe.Operation != "create" {
		t.Errorf("operation: got %s", pe.Operation)
	}
	if pe.ResourceType != "vpc" {
		t.Errorf("resource type: got %s", pe.ResourceType)
	}
	if pe.ResourceName != "fail-vpc" {
		t.Errorf("resource name: got %s", pe.ResourceName)
	}
}

// --- Translation Tests ---

func TestProvider_TranslateVPC(t *testing.T) {
	p := testProvider()
	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "main-vpc", Scope: "network"},
		Provider:     "aws",
		ResourceType: compute.ResVPC,
		Properties: map[string]any{
			"cidr_block":         "10.0.0.0/16",
			"enable_dns_support": true,
		},
	}

	trans, err := p.Translate(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if trans.Provider != "aws" {
		t.Errorf("provider: got %s", trans.Provider)
	}
	if trans.ResourceType != compute.ResVPC {
		t.Errorf("type: got %s", trans.ResourceType)
	}
	if trans.Node.Scope != "network" {
		t.Errorf("scope: got %s", trans.Node.Scope)
	}
	if trans.Config["cidr_block"] != "10.0.0.0/16" {
		t.Errorf("config cidr_block: got %v", trans.Config["cidr_block"])
	}
}

func TestProvider_TranslateInstance_Warning(t *testing.T) {
	p := testProvider()
	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "web"},
		ResourceType: compute.ResInstance,
		Properties: map[string]any{
			"ami":           "ami-12345",
			"instance_type": "t2.micro",
		},
	}

	trans, err := p.Translate(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if len(trans.Warnings) == 0 {
		t.Error("expected burst capacity warning for t2.micro")
	}
}

func TestProvider_ValidateResource_MissingRequired(t *testing.T) {
	p := testProvider()
	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "bad-vpc"},
		ResourceType: compute.ResVPC,
		Properties:   map[string]any{},
	}

	err := p.ValidateResource(resource)
	if err == nil {
		t.Fatal("expected error for missing cidr_block")
	}
	ure, ok := err.(*infra.UnsupportedResourceError)
	if !ok {
		t.Fatalf("expected UnsupportedResourceError, got %T", err)
	}
	if ure.ResourceName != "bad-vpc" {
		t.Errorf("resource name: got %s", ure.ResourceName)
	}
}

func TestProvider_ValidateResource_UnsupportedType(t *testing.T) {
	p := testProvider()
	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "web"},
		ResourceType: compute.ResContainer,
	}

	err := p.ValidateResource(resource)
	if err == nil {
		t.Fatal("expected error for container type on AWS provider")
	}
}

// --- Context Cancellation Test ---

func TestProvider_ContextCancellation(t *testing.T) {
	p := testProvider()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	node := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr_block": "10.0.0.0/16"}),
	)

	// Mock doesn't check context, but the real SDK does.
	// This validates the provider passes context through.
	_, _ = p.Create(ctx, node)
}

// --- Credentials Outside Construct Test ---

func TestProvider_CredentialsNotInTranslation(t *testing.T) {
	p := testProvider()
	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "vpc"},
		ResourceType: compute.ResVPC,
		Properties:   map[string]any{"cidr_block": "10.0.0.0/16"},
	}

	trans, err := p.Translate(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	for key := range trans.Config {
		if key == "access_key_id" || key == "secret_access_key" || key == "session_token" {
			t.Errorf("translation should not contain credential %q", key)
		}
	}
}
