package infra

import (
	"testing"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

func driftDesiredState(cluster string, resources ...model.DesiredResource) *model.DesiredState {
	return &model.DesiredState{
		ClusterName: cluster,
		Revision:    "rev1",
		Resources:   resources,
	}
}

func driftDesiredResource(name, provider, image string) model.DesiredResource {
	return model.DesiredResource{
		ID:       model.ResourceID{Cluster: "prod", Name: name},
		Provider: provider,
		Service:  model.ServiceSpec{Image: image},
	}
}

func driftObservedState(cluster string, resources ...model.ObservedResource) *model.ObservedState {
	return &model.ObservedState{
		ClusterName: cluster,
		Resources:   resources,
		ObservedAt:  time.Now().UTC(),
		Source:      "test",
	}
}

func foundResource(name, provider string, attrs map[string]string) model.ObservedResource {
	return model.ObservedResource{
		ID:         model.ResourceID{Cluster: "prod", Name: name},
		Provider:   provider,
		Status:     model.ObsFound,
		Health:     model.HealthHealthy,
		Attrs:      attrs,
		Declared:   true,
		ObservedAt: time.Now().UTC(),
	}
}

func TestDriftDetector_AllClean(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
		driftDesiredResource("api", "docker", "myapp:latest"),
	)
	observed := driftObservedState("prod",
		foundResource("web", "docker", map[string]string{"image": "nginx:1.25"}),
		foundResource("api", "docker", map[string]string{"image": "myapp:latest"}),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Errorf("expected no drift, got %v", report.DriftedResourceNames())
	}
	if report.HasMissing() {
		t.Errorf("expected no missing, got %v", report.Missing)
	}
	if len(report.Clean) != 2 {
		t.Errorf("expected 2 clean, got %d", len(report.Clean))
	}
}

func TestDriftDetector_ImageDrift(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	observed := driftObservedState("prod",
		foundResource("web", "docker", map[string]string{"image": "nginx:1.24"}),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if !report.HasDrift() {
		t.Fatal("expected drift")
	}
	if len(report.Drifted) != 1 {
		t.Fatalf("expected 1 drifted, got %d", len(report.Drifted))
	}

	d := report.Drifted[0]
	if d.ResourceName != "web" {
		t.Errorf("resource name: got %s", d.ResourceName)
	}
	if len(d.Fields) != 1 {
		t.Fatalf("expected 1 field, got %d", len(d.Fields))
	}
	if d.Fields[0].Field != "image" {
		t.Errorf("field: got %s", d.Fields[0].Field)
	}
	if d.Fields[0].Expected != "nginx:1.25" {
		t.Errorf("expected: got %s", d.Fields[0].Expected)
	}
	if d.Fields[0].Actual != "nginx:1.24" {
		t.Errorf("actual: got %s", d.Fields[0].Actual)
	}
}

func TestDriftDetector_MultipleFieldDrift(t *testing.T) {
	dr := driftDesiredResource("web", "docker", "nginx:1.25")
	dr.Service.Command = "/run.sh"
	dr.Service.Restart = "always"

	desired := driftDesiredState("prod", dr)
	observed := driftObservedState("prod",
		foundResource("web", "docker", map[string]string{
			"image":   "nginx:1.24",
			"command": "/start.sh",
			"restart": "unless-stopped",
		}),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if len(report.Drifted) != 1 {
		t.Fatalf("expected 1 drifted, got %d", len(report.Drifted))
	}
	if len(report.Drifted[0].Fields) != 3 {
		t.Errorf("expected 3 drifted fields, got %d", len(report.Drifted[0].Fields))
	}
}

func TestDriftDetector_MissingResource(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	observed := driftObservedState("prod") // empty

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Error("missing should not count as drift")
	}
	if !report.HasMissing() {
		t.Fatal("expected missing")
	}
	if len(report.Missing) != 1 || report.Missing[0] != "web" {
		t.Errorf("missing: got %v", report.Missing)
	}
}

func TestDriftDetector_NotFoundResource(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	observed := driftObservedState("prod",
		model.NewNotFoundResource("prod", "web", "docker", "test"),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Error("not_found should not count as drift")
	}
	if !report.HasMissing() {
		t.Fatal("expected missing")
	}
}

func TestDriftDetector_UnknownResource(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	observed := driftObservedState("prod",
		model.NewUnknownResource("prod", "web", "docker", "test", "timeout"),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Error("unknown should not count as drift")
	}
	if !report.HasUnknown() {
		t.Fatal("expected unknown")
	}
	if report.HasMissing() {
		t.Error("unknown should not count as missing")
	}
}

func TestDriftDetector_MixedResults(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("api", "docker", "myapp:v2"),
		driftDesiredResource("db", "docker", "postgres:15"),
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	observed := driftObservedState("prod",
		foundResource("web", "docker", map[string]string{"image": "nginx:1.24"}),
		foundResource("api", "docker", map[string]string{"image": "myapp:v2"}),
		model.NewUnknownResource("prod", "db", "docker", "test", "timeout"),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if len(report.Drifted) != 1 || report.Drifted[0].ResourceName != "web" {
		t.Errorf("drifted: got %v", report.DriftedResourceNames())
	}
	if len(report.Clean) != 1 || report.Clean[0] != "api" {
		t.Errorf("clean: got %v", report.Clean)
	}
	if len(report.Unknown) != 1 || report.Unknown[0] != "db" {
		t.Errorf("unknown: got %v", report.Unknown)
	}
}

func TestDriftDetector_CustomComparator(t *testing.T) {
	custom := &mockComparator{
		fields: []DriftField{{Field: "vpc_cidr", Expected: "10.0.0.0/16", Actual: "10.1.0.0/16"}},
	}
	detector := NewDriftDetector(WithComparator("aws", custom))

	desired := driftDesiredState("prod",
		driftDesiredResource("vpc", "aws", ""),
	)
	observed := driftObservedState("prod",
		foundResource("vpc", "aws", map[string]string{"vpc_cidr": "10.1.0.0/16"}),
	)

	report := detector.Detect(desired, observed)

	if !report.HasDrift() {
		t.Fatal("expected drift from custom comparator")
	}
	if report.Drifted[0].Fields[0].Field != "vpc_cidr" {
		t.Errorf("field: got %s", report.Drifted[0].Fields[0].Field)
	}
}

type mockComparator struct {
	fields []DriftField
}

func (m *mockComparator) Compare(_ *model.DesiredResource, _ *model.ObservedResource) []DriftField {
	return m.fields
}

func TestDriftDetector_NoAttrsIsClean(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	observed := driftObservedState("prod",
		foundResource("web", "docker", nil),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Error("nil attrs should be clean, not drift")
	}
	if len(report.Clean) != 1 {
		t.Errorf("expected 1 clean, got %d", len(report.Clean))
	}
}

func TestDriftDetector_DesiredFieldEmptyNotChecked(t *testing.T) {
	dr := driftDesiredResource("web", "docker", "")
	desired := driftDesiredState("prod", dr)
	observed := driftObservedState("prod",
		foundResource("web", "docker", map[string]string{"image": "nginx:1.25"}),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Error("empty desired field should not trigger drift")
	}
}

func TestDriftDetector_AttrKeyNotPresentNotDrift(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	// Provider reported attrs but didn't include "image" key
	observed := driftObservedState("prod",
		foundResource("web", "docker", map[string]string{"status": "running"}),
	)

	report := NewDriftDetector().Detect(desired, observed)

	if report.HasDrift() {
		t.Error("missing attr key should not trigger drift")
	}
}

func TestDriftDetector_HealthIncludedInReport(t *testing.T) {
	desired := driftDesiredState("prod",
		driftDesiredResource("web", "docker", "nginx:1.25"),
	)
	obs := foundResource("web", "docker", map[string]string{"image": "nginx:1.24"})
	obs.Health = model.HealthDegraded
	observed := driftObservedState("prod", obs)

	report := NewDriftDetector().Detect(desired, observed)

	if len(report.Drifted) != 1 {
		t.Fatal("expected drift")
	}
	if report.Drifted[0].Health != string(model.HealthDegraded) {
		t.Errorf("health: got %s", report.Drifted[0].Health)
	}
}

func TestDriftReport_Helpers(t *testing.T) {
	report := &DriftReport{
		ClusterName: "prod",
		Drifted: []ResourceDrift{
			{ResourceName: "web", Fields: []DriftField{{Field: "image"}}},
		},
		Missing: []string{"db"},
		Unknown: []string{"cache"},
		Clean:   []string{"api"},
	}

	if !report.HasDrift() {
		t.Error("HasDrift")
	}
	if !report.HasMissing() {
		t.Error("HasMissing")
	}
	if !report.HasUnknown() {
		t.Error("HasUnknown")
	}
	names := report.DriftedResourceNames()
	if len(names) != 1 || names[0] != "web" {
		t.Errorf("DriftedResourceNames: got %v", names)
	}
}
