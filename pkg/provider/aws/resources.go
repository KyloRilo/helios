package aws

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
)

// --- EBS Volume ---

func (p *Provider) createVolume(ctx context.Context, node *compute.Node) (string, error) {
	az, err := requiredString(node.Properties, "availability_zone", node.Name)
	if err != nil {
		return "", err
	}

	input := &ec2.CreateVolumeInput{
		AvailabilityZone: aws.String(az),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeVolume,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	}

	if size := optionalInt32(node.Properties, "size"); size != nil {
		input.Size = size
	}
	if volType := optionalString(node.Properties, "volume_type"); volType != "" {
		input.VolumeType = ec2types.VolumeType(volType)
	}
	if iops := optionalInt32(node.Properties, "iops"); iops != nil {
		input.Iops = iops
	}

	out, err := p.ec2.CreateVolume(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "ebs_volume", node.Name, err)
	}

	volID := aws.ToString(out.VolumeId)
	node.SetOutput("volume_id", volID)
	return volID, nil
}

func (p *Provider) deleteVolume(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.DeleteVolume(ctx, &ec2.DeleteVolumeInput{
		VolumeId: aws.String(node.Id),
	})
	return wrapAWSError("delete", "ebs_volume", node.Name, err)
}

func (p *Provider) inspectVolume(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{
		VolumeIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}
	if len(out.Volumes) == 0 {
		r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
		return &r, nil
	}

	vol := out.Volumes[0]
	r := foundResource(node.Name, aws.ToString(vol.VolumeId))
	r.Attrs["state"] = string(vol.State)
	r.Attrs["availability_zone"] = aws.ToString(vol.AvailabilityZone)
	if vol.Size != nil {
		r.Attrs["size"] = fmt.Sprintf("%d", *vol.Size)
	}
	return &r, nil
}

// --- Network Interface ---

func (p *Provider) createNetworkInterface(ctx context.Context, node *compute.Node) (string, error) {
	subnetID, err := requiredString(node.Properties, "subnet_id", node.Name)
	if err != nil {
		return "", err
	}

	input := &ec2.CreateNetworkInterfaceInput{
		SubnetId: aws.String(subnetID),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeNetworkInterface,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	}

	if sgIDs := optionalStringSlice(node.Properties, "security_group_ids"); len(sgIDs) > 0 {
		input.Groups = sgIDs
	}
	if desc := optionalString(node.Properties, "description"); desc != "" {
		input.Description = aws.String(desc)
	}

	out, err := p.ec2.CreateNetworkInterface(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "network_interface", node.Name, err)
	}

	eniID := aws.ToString(out.NetworkInterface.NetworkInterfaceId)
	node.SetOutput("network_interface_id", eniID)
	return eniID, nil
}

func (p *Provider) deleteNetworkInterface(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.DeleteNetworkInterface(ctx, &ec2.DeleteNetworkInterfaceInput{
		NetworkInterfaceId: aws.String(node.Id),
	})
	return wrapAWSError("delete", "network_interface", node.Name, err)
}

func (p *Provider) inspectNetworkInterface(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeNetworkInterfaces(ctx, &ec2.DescribeNetworkInterfacesInput{
		NetworkInterfaceIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}
	if len(out.NetworkInterfaces) == 0 {
		r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
		return &r, nil
	}

	eni := out.NetworkInterfaces[0]
	r := foundResource(node.Name, aws.ToString(eni.NetworkInterfaceId))
	r.Attrs["subnet_id"] = aws.ToString(eni.SubnetId)
	r.Attrs["vpc_id"] = aws.ToString(eni.VpcId)
	r.Attrs["status"] = string(eni.Status)
	return &r, nil
}

// --- IAM Role ---

func (p *Provider) createIAMRole(ctx context.Context, node *compute.Node) (string, error) {
	policy, err := requiredString(node.Properties, "assume_role_policy", node.Name)
	if err != nil {
		return "", err
	}

	input := &iam.CreateRoleInput{
		RoleName:                 aws.String(node.Name),
		AssumeRolePolicyDocument: aws.String(policy),
	}

	if path := optionalString(node.Properties, "path"); path != "" {
		input.Path = aws.String(path)
	}
	if desc := optionalString(node.Properties, "description"); desc != "" {
		input.Description = aws.String(desc)
	}

	out, err := p.iam.CreateRole(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "iam_role", node.Name, err)
	}

	roleArn := aws.ToString(out.Role.Arn)
	node.SetOutput("role_arn", roleArn)
	node.SetOutput("role_name", aws.ToString(out.Role.RoleName))
	return roleArn, nil
}

func (p *Provider) deleteIAMRole(ctx context.Context, node *compute.Node) error {
	_, err := p.iam.DeleteRole(ctx, &iam.DeleteRoleInput{
		RoleName: aws.String(node.Name),
	})
	return wrapAWSError("delete", "iam_role", node.Name, err)
}

func (p *Provider) inspectIAMRole(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.iam.GetRole(ctx, &iam.GetRoleInput{
		RoleName: aws.String(node.Name),
	})
	if err != nil {
		return observeError(node, "aws", err)
	}

	r := foundResource(node.Name, aws.ToString(out.Role.Arn))
	r.Attrs["role_name"] = aws.ToString(out.Role.RoleName)
	r.Attrs["path"] = aws.ToString(out.Role.Path)
	return &r, nil
}

// --- IAM Instance Profile ---

func (p *Provider) createInstanceProfile(ctx context.Context, node *compute.Node) (string, error) {
	input := &iam.CreateInstanceProfileInput{
		InstanceProfileName: aws.String(node.Name),
	}
	if path := optionalString(node.Properties, "path"); path != "" {
		input.Path = aws.String(path)
	}

	out, err := p.iam.CreateInstanceProfile(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "iam_instance_profile", node.Name, err)
	}

	profileArn := aws.ToString(out.InstanceProfile.Arn)
	node.SetOutput("instance_profile_arn", profileArn)

	if roleName := optionalString(node.Properties, "role_name"); roleName != "" {
		_, err := p.iam.AddRoleToInstanceProfile(ctx, &iam.AddRoleToInstanceProfileInput{
			InstanceProfileName: aws.String(node.Name),
			RoleName:            aws.String(roleName),
		})
		if err != nil {
			return profileArn, wrapAWSError("add_role", "iam_instance_profile", node.Name, err)
		}
	}

	return profileArn, nil
}

func (p *Provider) deleteInstanceProfile(ctx context.Context, node *compute.Node) error {
	_, err := p.iam.DeleteInstanceProfile(ctx, &iam.DeleteInstanceProfileInput{
		InstanceProfileName: aws.String(node.Name),
	})
	return wrapAWSError("delete", "iam_instance_profile", node.Name, err)
}

func (p *Provider) inspectInstanceProfile(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.iam.GetInstanceProfile(ctx, &iam.GetInstanceProfileInput{
		InstanceProfileName: aws.String(node.Name),
	})
	if err != nil {
		return observeError(node, "aws", err)
	}

	r := foundResource(node.Name, aws.ToString(out.InstanceProfile.Arn))
	r.Attrs["instance_profile_name"] = aws.ToString(out.InstanceProfile.InstanceProfileName)
	if len(out.InstanceProfile.Roles) > 0 {
		r.Attrs["role_name"] = aws.ToString(out.InstanceProfile.Roles[0].RoleName)
	}
	return &r, nil
}
