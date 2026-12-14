package infra

import (
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

type translatingProvider struct {
	fakeProvider
	translateErr error
	validateErr  error
}

func (tp *translatingProvider) Translate(resource model.DesiredResource) (*ResourceTranslation, error) {
	if tp.translateErr != nil {
		return nil, tp.translateErr
	}
	rt := resource.EffectiveType()
	node := &compute.Node{
		Name:         resource.ID.Name,
		ResourceType: rt,
		Image:        resource.Service.Image,
		Cmd:          resource.Service.Command,
		Env:          resource.Service.Environment,
		Ports:        compute.Ports(resource.Service.Ports),
		Volumes:      resource.Service.Volumes,
		Labels:       resource.Service.Labels,
		Properties:   resource.Properties,
		Scope:        resource.ID.Scope,
	}

	var warnings []string
	if resource.Service.Replicas > 10 {
		warnings = append(warnings, "high replica count may impact performance")
	}

	return &ResourceTranslation{
		Source:       resource.ID,
		Provider:     tp.name,
		ResourceType: rt,
		Node:         node,
		Config:       resource.Properties,
		Warnings:     warnings,
	}, nil
}

func (tp *translatingProvider) ValidateResource(resource model.DesiredResource) error {
	if tp.validateErr != nil {
		return tp.validateErr
	}
	rt := resource.EffectiveType()
	if !tp.Supports(rt) {
		return &UnsupportedResourceError{
			Provider:     tp.name,
			ResourceType: rt,
			ResourceName: resource.ID.Name,
		}
	}
	return nil
}

func TestTranslateResource_Container(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	})

	resource := model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: "web"},
		Provider: "docker",
		Service: model.ServiceSpec{
			Image:   "nginx:latest",
			Command: "serve",
			Ports:   map[string]string{"8080": "80"},
		},
	}

	trans, err := rc.TranslateResource(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if trans.Provider != "docker" {
		t.Errorf("provider: got %s", trans.Provider)
	}
	if trans.ResourceType != compute.ResContainer {
		t.Errorf("type: got %s", trans.ResourceType)
	}
	if trans.Node.Image != "nginx:latest" {
		t.Errorf("node image: got %s", trans.Node.Image)
	}
	if trans.Node.Cmd != "serve" {
		t.Errorf("node cmd: got %s", trans.Node.Cmd)
	}
	if trans.Source.Name != "web" {
		t.Errorf("source name: got %s", trans.Source.Name)
	}
}

func TestTranslateResource_CloudResource(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "aws",
			types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet, compute.ResInstance},
		},
	})

	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "main-vpc", Scope: "network"},
		Provider:     "aws",
		ResourceType: compute.ResVPC,
		Properties: map[string]any{
			"cidr_block":           "10.0.0.0/16",
			"enable_dns_support":   true,
			"enable_dns_hostnames": true,
		},
	}

	trans, err := rc.TranslateResource(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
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

func TestTranslateResource_NonTranslatorProvider(t *testing.T) {
	rc := newTestRC(&fakeProvider{
		name:  "docker",
		types: []compute.ResourceType{compute.ResContainer},
	})

	resource := model.DesiredResource{
		ID:      model.ResourceID{Cluster: "prod", Name: "web"},
		Service: model.ServiceSpec{Image: "nginx"},
	}

	_, err := rc.TranslateResource(resource)
	if err == nil {
		t.Fatal("expected error for non-translator provider")
	}
}

func TestTranslateResource_UnregisteredType(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	})

	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "vpc"},
		ResourceType: compute.ResVPC,
	}

	_, err := rc.TranslateResource(resource)
	if err == nil {
		t.Fatal("expected error for unregistered resource type")
	}
}

func TestTranslateResource_TranslationWarnings(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	})

	resource := model.DesiredResource{
		ID:      model.ResourceID{Cluster: "prod", Name: "web"},
		Service: model.ServiceSpec{Image: "nginx", Replicas: 100},
	}

	trans, err := rc.TranslateResource(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if len(trans.Warnings) == 0 {
		t.Error("expected warnings for high replica count")
	}
}

func TestValidateResource_Supported(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	})

	resource := model.DesiredResource{
		ID:      model.ResourceID{Cluster: "prod", Name: "web"},
		Service: model.ServiceSpec{Image: "nginx"},
	}

	if err := rc.ValidateResource(resource); err != nil {
		t.Errorf("valid resource rejected: %v", err)
	}
}

func TestValidateResource_UnsupportedConfig(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
		validateErr: &UnsupportedResourceError{
			Provider:     "docker",
			ResourceType: compute.ResContainer,
			ResourceName: "web",
			Reason:       "GPU resources not supported",
		},
	})

	resource := model.DesiredResource{
		ID:      model.ResourceID{Cluster: "prod", Name: "web"},
		Service: model.ServiceSpec{Image: "nvidia/cuda"},
	}

	err := rc.ValidateResource(resource)
	if err == nil {
		t.Fatal("expected error for unsupported config")
	}
	ure, ok := err.(*UnsupportedResourceError)
	if !ok {
		t.Fatalf("expected UnsupportedResourceError, got %T", err)
	}
	if ure.Provider != "docker" {
		t.Errorf("provider: got %s", ure.Provider)
	}
}

func TestTranslateAll(t *testing.T) {
	docker := &translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	}
	aws := &translatingProvider{
		fakeProvider: fakeProvider{
			name:  "aws",
			types: []compute.ResourceType{compute.ResVPC},
		},
	}
	rc := newTestRC(docker, aws)

	desired := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{
				ID:      model.ResourceID{Cluster: "prod", Name: "web"},
				Service: model.ServiceSpec{Image: "nginx"},
			},
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "main-vpc"},
				ResourceType: compute.ResVPC,
				Properties:   map[string]any{"cidr_block": "10.0.0.0/16"},
			},
		},
	}

	translations, err := rc.TranslateAll(desired)
	if err != nil {
		t.Fatalf("translate all: %v", err)
	}
	if len(translations) != 2 {
		t.Fatalf("expected 2 translations, got %d", len(translations))
	}
	if translations[0].Provider != "docker" {
		t.Errorf("first translation provider: got %s", translations[0].Provider)
	}
	if translations[1].Provider != "aws" {
		t.Errorf("second translation provider: got %s", translations[1].Provider)
	}
}

func TestTranslateAll_StopsOnError(t *testing.T) {
	rc := newTestRC(&translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	})

	desired := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{
				ID:      model.ResourceID{Cluster: "prod", Name: "web"},
				Service: model.ServiceSpec{Image: "nginx"},
			},
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "vpc"},
				ResourceType: compute.ResVPC,
			},
		},
	}

	_, err := rc.TranslateAll(desired)
	if err == nil {
		t.Fatal("expected error — no VPC provider registered")
	}
}

func TestTranslateResource_DoesNotExecute(t *testing.T) {
	p := &translatingProvider{
		fakeProvider: fakeProvider{
			name:  "docker",
			types: []compute.ResourceType{compute.ResContainer},
		},
	}
	rc := newTestRC(p)

	resource := model.DesiredResource{
		ID:      model.ResourceID{Cluster: "prod", Name: "web"},
		Service: model.ServiceSpec{Image: "nginx"},
	}

	trans, err := rc.TranslateResource(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if trans.Node.Status != "" {
		t.Errorf("translated node should have zero-value status, got %s", trans.Node.Status)
	}
	if trans.Node.Id != "" {
		t.Error("translated node should have no provider ID — translation must not execute")
	}
}

func TestTranslateResource_IndependentOfCredentials(t *testing.T) {
	aws := &translatingProvider{
		fakeProvider: fakeProvider{
			name:  "aws",
			types: []compute.ResourceType{compute.ResVPC, compute.ResSubnet},
		},
	}
	rc := newTestRC(aws)

	resource := model.DesiredResource{
		ID:           model.ResourceID{Cluster: "prod", Name: "vpc"},
		ResourceType: compute.ResVPC,
		Properties:   map[string]any{"cidr_block": "10.0.0.0/16"},
	}

	trans, err := rc.TranslateResource(resource)
	if err != nil {
		t.Fatalf("translate: %v", err)
	}
	if trans.Node == nil {
		t.Fatal("translation should produce a node without requiring credentials")
	}
}
