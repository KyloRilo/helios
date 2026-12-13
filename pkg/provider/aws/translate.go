package aws

import (
	"fmt"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

var requiredProperties = map[compute.ResourceType][]string{
	compute.ResVPC:           {"cidr_block"},
	compute.ResSubnet:        {"cidr_block", "vpc_id"},
	compute.ResSecurityGroup: {"vpc_id"},
	compute.ResRouteTable:    {"vpc_id"},
	compute.ResInstance:      {"ami", "instance_type"},
	compute.ResEBSVolume:     {"availability_zone"},
	compute.ResNetInterface:  {"subnet_id"},
	compute.ResIAMRole:       {"assume_role_policy"},
	compute.ResIAMProfile:    {},
}

func (p *Provider) Translate(resource model.DesiredResource) (*infra.ResourceTranslation, error) {
	if err := p.ValidateResource(resource); err != nil {
		return nil, err
	}

	resource = resource.Clone()
	rt := resource.EffectiveType()
	node := &compute.Node{
		Name:         resource.ID.Name,
		ResourceType: rt,
		Scope:        resource.ID.Scope,
		Labels:       resource.Service.Labels,
		Properties:   resource.Properties,
		DependsOn:    resource.DependsOn,
	}

	var warnings []string

	if rt == compute.ResInstance {
		if iType, ok := propertyType[string](resource.Properties, "instance_type"); ok {
			if iType == "t2.micro" || iType == "t3.micro" {
				warnings = append(warnings, fmt.Sprintf("instance type %s has limited burst capacity", iType))
			}
		}
	}

	return &infra.ResourceTranslation{
		Source:       resource.ID,
		Provider:     "aws",
		ResourceType: rt,
		Node:         node,
		Config:       resource.Properties,
		Warnings:     warnings,
	}, nil
}

func (p *Provider) ValidateResource(resource model.DesiredResource) error {
	rt := resource.EffectiveType()

	if !p.Supports(rt) {
		return &infra.UnsupportedResourceError{
			Provider:     "aws",
			ResourceType: rt,
			ResourceName: resource.ID.Name,
		}
	}

	required, ok := requiredProperties[rt]
	if !ok {
		return nil
	}

	for _, prop := range required {
		if resource.Properties == nil {
			return &infra.UnsupportedResourceError{
				Provider:     "aws",
				ResourceType: rt,
				ResourceName: resource.ID.Name,
				Reason:       fmt.Sprintf("missing required property %q", prop),
			}
		}
		if _, exists := resource.Properties[prop]; !exists {
			return &infra.UnsupportedResourceError{
				Provider:     "aws",
				ResourceType: rt,
				ResourceName: resource.ID.Name,
				Reason:       fmt.Sprintf("missing required property %q", prop),
			}
		}
	}

	return nil
}
