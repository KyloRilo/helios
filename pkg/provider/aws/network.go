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

// --- VPC ---

func (p *Provider) createVPC(ctx context.Context, node *compute.Node) (string, error) {
	cidr, err := requiredString(node.Properties, "cidr_block", node.Name)
	if err != nil {
		return "", err
	}

	input := &ec2.CreateVpcInput{
		CidrBlock: aws.String(cidr),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeVpc,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	}

	out, err := p.ec2.CreateVpc(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "vpc", node.Name, err)
	}

	vpcID := aws.ToString(out.Vpc.VpcId)

	if enableDNS := optionalBool(node.Properties, "enable_dns_support"); enableDNS != nil && *enableDNS {
		p.ec2.ModifyVpcAttribute(ctx, &ec2.ModifyVpcAttributeInput{
			VpcId:            aws.String(vpcID),
			EnableDnsSupport: &ec2types.AttributeBooleanValue{Value: enableDNS},
		})
	}
	if enableHostnames := optionalBool(node.Properties, "enable_dns_hostnames"); enableHostnames != nil && *enableHostnames {
		p.ec2.ModifyVpcAttribute(ctx, &ec2.ModifyVpcAttributeInput{
			VpcId:              aws.String(vpcID),
			EnableDnsHostnames: &ec2types.AttributeBooleanValue{Value: enableHostnames},
		})
	}

	node.SetOutput("vpc_id", vpcID)
	return vpcID, nil
}

func (p *Provider) deleteVPC(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.DeleteVpc(ctx, &ec2.DeleteVpcInput{
		VpcId: aws.String(node.Id),
	})
	return wrapAWSError("delete", "vpc", node.Name, err)
}

func (p *Provider) inspectVPC(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{
		VpcIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}
	if len(out.Vpcs) == 0 {
		r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
		return &r, nil
	}

	vpc := out.Vpcs[0]
	r := foundResource(node.Name, aws.ToString(vpc.VpcId))
	r.Attrs["cidr_block"] = aws.ToString(vpc.CidrBlock)
	r.Attrs["state"] = string(vpc.State)
	return &r, nil
}

// --- Subnet ---

func (p *Provider) createSubnet(ctx context.Context, node *compute.Node) (string, error) {
	cidr, err := requiredString(node.Properties, "cidr_block", node.Name)
	if err != nil {
		return "", err
	}
	vpcID, err := requiredString(node.Properties, "vpc_id", node.Name)
	if err != nil {
		return "", err
	}

	input := &ec2.CreateSubnetInput{
		CidrBlock: aws.String(cidr),
		VpcId:     aws.String(vpcID),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeSubnet,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	}

	if az := optionalString(node.Properties, "availability_zone"); az != "" {
		input.AvailabilityZone = aws.String(az)
	}

	out, err := p.ec2.CreateSubnet(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "subnet", node.Name, err)
	}

	subnetID := aws.ToString(out.Subnet.SubnetId)
	node.SetOutput("subnet_id", subnetID)
	return subnetID, nil
}

func (p *Provider) deleteSubnet(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.DeleteSubnet(ctx, &ec2.DeleteSubnetInput{
		SubnetId: aws.String(node.Id),
	})
	return wrapAWSError("delete", "subnet", node.Name, err)
}

func (p *Provider) inspectSubnet(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{
		SubnetIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}
	if len(out.Subnets) == 0 {
		r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
		return &r, nil
	}

	subnet := out.Subnets[0]
	r := foundResource(node.Name, aws.ToString(subnet.SubnetId))
	r.Attrs["cidr_block"] = aws.ToString(subnet.CidrBlock)
	r.Attrs["vpc_id"] = aws.ToString(subnet.VpcId)
	r.Attrs["availability_zone"] = aws.ToString(subnet.AvailabilityZone)
	r.Attrs["state"] = string(subnet.State)
	return &r, nil
}

// --- Security Group ---

func (p *Provider) createSecurityGroup(ctx context.Context, node *compute.Node) (string, error) {
	vpcID, err := requiredString(node.Properties, "vpc_id", node.Name)
	if err != nil {
		return "", err
	}
	description := optionalString(node.Properties, "description")
	if description == "" {
		description = fmt.Sprintf("Helios-managed security group: %s", node.Name)
	}

	input := &ec2.CreateSecurityGroupInput{
		GroupName:   aws.String(node.Name),
		Description: aws.String(description),
		VpcId:       aws.String(vpcID),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeSecurityGroup,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	}

	out, err := p.ec2.CreateSecurityGroup(ctx, input)
	if err != nil {
		return "", wrapAWSError("create", "security_group", node.Name, err)
	}

	sgID := aws.ToString(out.GroupId)
	node.SetOutput("group_id", sgID)

	if err := p.applyIngressRules(ctx, sgID, ingressRules(node.Properties), node.Name); err != nil {
		return sgID, err
	}

	return sgID, nil
}

func ingressRules(properties map[string]any) []string {
	value, ok := properties["ingress_rules"]
	if !ok {
		return nil
	}
	switch rules := value.(type) {
	case []string:
		return rules
	case []any:
		result := make([]string, 0, len(rules))
		for _, item := range rules {
			switch rule := item.(type) {
			case string:
				result = append(result, rule)
			case map[string]any:
				protocol, _ := rule["protocol"].(string)
				fromPort := fmt.Sprint(rule["from_port"])
				toPort := fmt.Sprint(rule["to_port"])
				cidr, _ := rule["cidr"].(string)
				if protocol != "" && fromPort != "" && toPort != "" && cidr != "" {
					result = append(result, fmt.Sprintf("%s %s %s %s", protocol, fromPort, toPort, cidr))
				}
			}
		}
		return result
	default:
		return nil
	}
}

func (p *Provider) applyIngressRules(ctx context.Context, sgID string, rules []string, name string) error {
	// ingress_rules are in format "protocol fromPort toPort cidr".
	var perms []ec2types.IpPermission
	for _, rule := range rules {
		perm, err := parseIngressRule(rule)
		if err != nil {
			return fmt.Errorf("security group %s ingress rule %q: %w", name, rule, err)
		}
		perms = append(perms, perm)
	}

	if len(perms) > 0 {
		_, err := p.ec2.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
			GroupId:       aws.String(sgID),
			IpPermissions: perms,
		})
		if err != nil {
			return wrapAWSError("authorize_ingress", "security_group", name, err)
		}
	}
	return nil
}

func (p *Provider) deleteSecurityGroup(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.DeleteSecurityGroup(ctx, &ec2.DeleteSecurityGroupInput{
		GroupId: aws.String(node.Id),
	})
	return wrapAWSError("delete", "security_group", node.Name, err)
}

func (p *Provider) inspectSecurityGroup(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{
		GroupIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}
	if len(out.SecurityGroups) == 0 {
		r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
		return &r, nil
	}

	sg := out.SecurityGroups[0]
	r := foundResource(node.Name, aws.ToString(sg.GroupId))
	r.Attrs["group_name"] = aws.ToString(sg.GroupName)
	r.Attrs["vpc_id"] = aws.ToString(sg.VpcId)
	r.Attrs["description"] = aws.ToString(sg.Description)
	return &r, nil
}

// --- Route Table ---

func (p *Provider) createRouteTable(ctx context.Context, node *compute.Node) (string, error) {
	vpcID, err := requiredString(node.Properties, "vpc_id", node.Name)
	if err != nil {
		return "", err
	}

	out, err := p.ec2.CreateRouteTable(ctx, &ec2.CreateRouteTableInput{
		VpcId: aws.String(vpcID),
		TagSpecifications: []ec2types.TagSpecification{{
			ResourceType: ec2types.ResourceTypeRouteTable,
			Tags:         toEC2Tags(heliosTags(node)),
		}},
	})
	if err != nil {
		return "", wrapAWSError("create", "route_table", node.Name, err)
	}

	rtID := aws.ToString(out.RouteTable.RouteTableId)
	node.SetOutput("route_table_id", rtID)
	return rtID, nil
}

func (p *Provider) deleteRouteTable(ctx context.Context, node *compute.Node) error {
	_, err := p.ec2.DeleteRouteTable(ctx, &ec2.DeleteRouteTableInput{
		RouteTableId: aws.String(node.Id),
	})
	return wrapAWSError("delete", "route_table", node.Name, err)
}

func (p *Provider) inspectRouteTable(ctx context.Context, node *compute.Node) (*model.ObservedResource, error) {
	out, err := p.ec2.DescribeRouteTables(ctx, &ec2.DescribeRouteTablesInput{
		RouteTableIds: []string{node.Id},
	})
	if err != nil {
		return observeError(node, "aws", err)
	}
	if len(out.RouteTables) == 0 {
		r := model.NewNotFoundResource("", node.Name, "aws", "inspect")
		return &r, nil
	}

	rt := out.RouteTables[0]
	r := foundResource(node.Name, aws.ToString(rt.RouteTableId))
	r.Attrs["vpc_id"] = aws.ToString(rt.VpcId)
	return &r, nil
}

// --- Helpers ---

func toEC2Tags(tags map[string]string) []ec2types.Tag {
	result := make([]ec2types.Tag, 0, len(tags))
	for k, v := range tags {
		result = append(result, ec2types.Tag{
			Key:   aws.String(k),
			Value: aws.String(v),
		})
	}
	return result
}

func parseIngressRule(rule string) (ec2types.IpPermission, error) {
	var protocol, cidr string
	var fromPort, toPort int32

	_, err := fmt.Sscanf(rule, "%s %d %d %s", &protocol, &fromPort, &toPort, &cidr)
	if err != nil {
		return ec2types.IpPermission{}, fmt.Errorf("expected format 'protocol fromPort toPort cidr': %w", err)
	}
	if fromPort < 0 || toPort < 0 || fromPort > 65535 || toPort > 65535 {
		return ec2types.IpPermission{}, fmt.Errorf("port range %d-%d is outside 0-65535", fromPort, toPort)
	}
	if fromPort > toPort {
		return ec2types.IpPermission{}, fmt.Errorf("port range %d-%d is reversed", fromPort, toPort)
	}

	return ec2types.IpPermission{
		IpProtocol: aws.String(protocol),
		FromPort:   aws.Int32(fromPort),
		ToPort:     aws.Int32(toPort),
		IpRanges:   []ec2types.IpRange{{CidrIp: aws.String(cidr)}},
	}, nil
}

func observeError(node *compute.Node, provider string, err error) (*model.ObservedResource, error) {
	r := model.NewUnknownResource("", node.Name, provider, "inspect", err.Error())
	return &r, nil
}

func foundResource(name, providerID string) model.ObservedResource {
	r := model.NewFoundResource("", name, "aws", providerID, "inspect")
	r.Attrs = make(map[string]string)
	return r
}
