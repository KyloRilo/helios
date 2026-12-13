package aws

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

func (p *Provider) createInstance(ctx context.Context, node *compute.Node) (string, error) {
	imageID, err := requiredString(node.Properties, "ami", node.Name)
	if err != nil {
		return "", err
	}
	instanceType, err := requiredString(node.Properties, "instance_type", node.Name)
	if err != nil {
		return "", err
	}

	input := &ec2.RunInstancesInput{
		ImageId:      aws.String(imageID),
		InstanceType: ec2types.InstanceType(instanceType),
		MinCount:     aws.Int32(1),
		MaxCount:     aws.Int32(1),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeInstance,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	}

	if subnetID := optionalString(node.Properties, "subnet_id"); subnetID != "" {
		input.SubnetId = aws.String(subnetID)
	}
	if sgIDs := optionalStringSlice(node.Properties, "security_group_ids"); len(sgIDs) > 0 {
		input.SecurityGroupIds = sgIDs
	}
	if keyName := optionalString(node.Properties, "key_name"); keyName != "" {
		input.KeyName = aws.String(keyName)
	}
	if profileArn := optionalString(node.Properties, "iam_instance_profile_arn"); profileArn != "" {
		input.IamInstanceProfile = &ec2types.IamInstanceProfileSpecification{
			Arn: aws.String(profileArn),
		}
	}
	if userData := optionalString(node.Properties, "user_data"); userData != "" {
		input.UserData = aws.String(userData)
	}

	out, err := p.ec2.RunInstances(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "ec2_instance", node.Name, err)
	}

	if len(out.Instances) == 0 {
		return "", fmt.Errorf("RunInstances returned no instances for %s", node.Name)
	}

	instanceID := aws.ToString(out.Instances[0].InstanceId)
	node.SetOutput("instance_id", instanceID)
	return instanceID, nil
}

func (p *Provider) startInstance(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.StartInstances(ctx, &ec2.StartInstancesInput{
		InstanceIds: []string{node.Id},
	})
	return wrapAWSError("start", "ec2_instance", node.Name, err)
}

func (p *Provider) stopInstance(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.StopInstances(ctx, &ec2.StopInstancesInput{
		InstanceIds: []string{node.Id},
	})
	return wrapAWSError("stop", "ec2_instance", node.Name, err)
}

func (p *Provider) terminateInstance(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.TerminateInstances(ctx, &ec2.TerminateInstancesInput{
		InstanceIds: []string{node.Id},
	})
	return wrapAWSError("terminate", "ec2_instance", node.Name, err)
}

func (p *Provider) inspectInstance(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
		InstanceIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}

	for _, res := range out.Reservations {
		for _, inst := range res.Instances {
			r := foundResource(node.Name, aws.ToString(inst.InstanceId))
			r.Attrs["instance_type"] = string(inst.InstanceType)
			r.Attrs["state"] = string(inst.State.Name)
			if inst.PublicIpAddress != nil {
				r.Attrs["public_ip"] = aws.ToString(inst.PublicIpAddress)
			}
			if inst.PrivateIpAddress != nil {
				r.Attrs["private_ip"] = aws.ToString(inst.PrivateIpAddress)
			}
			return &r, nil
		}
	}

	r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
	return &r, nil
}
