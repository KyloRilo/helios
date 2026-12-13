package infra

import (
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

func graphDesiredState() *model.DesiredState {
	return &model.DesiredState{
		ClusterName: "prod",
		Revision:    "rev1",
		Resources: []model.DesiredResource{
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "web-vpc"},
				Provider:     "aws",
				ResourceType: compute.ResVPC,
			},
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "web-subnet"},
				Provider:     "aws",
				ResourceType: compute.ResSubnet,
				DependsOn:    []string{"web-vpc"},
			},
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "web-sg"},
				Provider:     "aws",
				ResourceType: compute.ResSecurityGroup,
				DependsOn:    []string{"web-vpc"},
			},
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "web"},
				Provider:     "aws",
				ResourceType: compute.ResInstance,
				DependsOn:    []string{"web-subnet", "web-sg"},
			},
			{
				ID:           model.ResourceID{Cluster: "prod", Name: "db"},
				Provider:     "docker",
				ResourceType: compute.ResContainer,
			},
		},
	}
}

func TestBuildInfraGraph_ResourceCount(t *testing.T) {
	ig := BuildInfraGraph(graphDesiredState())

	if len(ig.Resources) != 5 {
		t.Errorf("expected 5 resources, got %d", len(ig.Resources))
	}
	if ig.ClusterName != "prod" {
		t.Errorf("cluster name: got %s", ig.ClusterName)
	}
}

func TestBuildInfraGraph_Levels(t *testing.T) {
	ig := BuildInfraGraph(graphDesiredState())

	if len(ig.Levels) != 3 {
		t.Fatalf("expected 3 levels, got %d", len(ig.Levels))
	}

	// Level 0: db, web-vpc (no deps)
	level0 := ig.Levels[0]
	if len(level0) != 2 {
		t.Errorf("level 0: expected 2 resources, got %d: %v", len(level0), level0)
	}

	// Level 1: web-sg, web-subnet (depend on vpc)
	level1 := ig.Levels[1]
	if len(level1) != 2 {
		t.Errorf("level 1: expected 2 resources, got %d: %v", len(level1), level1)
	}

	// Level 2: web (depends on subnet + sg)
	level2 := ig.Levels[2]
	if len(level2) != 1 || level2[0] != "web" {
		t.Errorf("level 2: expected [web], got %v", level2)
	}
}

func TestInfraGraph_ByType(t *testing.T) {
	ig := BuildInfraGraph(graphDesiredState())

	byType := ig.ByType()

	if len(byType[compute.ResVPC]) != 1 {
		t.Errorf("expected 1 VPC, got %d", len(byType[compute.ResVPC]))
	}
	if len(byType[compute.ResContainer]) != 1 {
		t.Errorf("expected 1 container, got %d", len(byType[compute.ResContainer]))
	}
	if len(byType[compute.ResInstance]) != 1 {
		t.Errorf("expected 1 instance, got %d", len(byType[compute.ResInstance]))
	}
}

func TestInfraGraph_ByScope(t *testing.T) {
	state := &model.DesiredState{
		ClusterName: "prod",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "prod", Name: "vpc", Scope: "prod/network"}, ResourceType: compute.ResVPC},
			{ID: model.ResourceID{Cluster: "prod", Name: "web"}, ResourceType: compute.ResContainer},
		},
	}

	ig := BuildInfraGraph(state)
	byScope := ig.ByScope()

	if len(byScope["prod/network"]) != 1 {
		t.Errorf("expected 1 resource in prod/network scope")
	}
	if len(byScope["(root)"]) != 1 {
		t.Errorf("expected 1 resource in root scope")
	}
}

func TestInfraGraph_RenderText(t *testing.T) {
	ig := BuildInfraGraph(graphDesiredState())
	text := ig.RenderText()

	if !strings.Contains(text, "prod") {
		t.Error("text should contain cluster name")
	}
	if !strings.Contains(text, "5 resources") {
		t.Error("text should contain resource count")
	}
	if !strings.Contains(text, "3 levels") {
		t.Error("text should contain level count")
	}
	if !strings.Contains(text, "web-vpc") {
		t.Error("text should contain resource names")
	}
	if !strings.Contains(text, "[vpc]") {
		t.Error("text should contain resource types")
	}
	if !strings.Contains(text, "depends_on:") {
		t.Error("text should show dependencies")
	}
}

func TestInfraGraph_RenderDOT(t *testing.T) {
	ig := BuildInfraGraph(graphDesiredState())
	dot := ig.RenderDOT()

	if !strings.HasPrefix(dot, "digraph") {
		t.Error("DOT should start with digraph")
	}
	if !strings.Contains(dot, "web-vpc") {
		t.Error("DOT should contain resource names")
	}
	if !strings.Contains(dot, "->") {
		t.Error("DOT should contain edges")
	}
	if !strings.HasSuffix(strings.TrimSpace(dot), "}") {
		t.Error("DOT should end with }")
	}
}

func TestInfraGraph_EmptyState(t *testing.T) {
	state := &model.DesiredState{ClusterName: "empty"}
	ig := BuildInfraGraph(state)

	if len(ig.Resources) != 0 {
		t.Errorf("expected 0 resources, got %d", len(ig.Resources))
	}
	if len(ig.Levels) != 0 {
		t.Errorf("expected 0 levels, got %d", len(ig.Levels))
	}

	text := ig.RenderText()
	if !strings.Contains(text, "0 resources") {
		t.Error("empty graph text should say 0 resources")
	}
}

func TestInfraGraph_SingleResource(t *testing.T) {
	state := &model.DesiredState{
		ClusterName: "simple",
		Resources: []model.DesiredResource{
			{ID: model.ResourceID{Cluster: "simple", Name: "web"}, Provider: "docker", ResourceType: compute.ResContainer},
		},
	}
	ig := BuildInfraGraph(state)

	if len(ig.Levels) != 1 {
		t.Errorf("expected 1 level, got %d", len(ig.Levels))
	}
}
