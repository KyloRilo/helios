package model

import (
	"encoding/json"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestClusterID_Deterministic(t *testing.T) {
	id1 := ClusterID("production")
	id2 := ClusterID("production")
	if id1 != id2 {
		t.Errorf("same name produced different IDs: %s vs %s", id1, id2)
	}
}

func TestClusterID_DifferentNames(t *testing.T) {
	id1 := ClusterID("production")
	id2 := ClusterID("staging")
	if id1 == id2 {
		t.Errorf("different names produced same ID: %s", id1)
	}
}

func TestClusterID_Format(t *testing.T) {
	id := ClusterID("test")
	if len(id) != 36 {
		t.Errorf("expected UUID format (36 chars) but got %d chars: %s", len(id), id)
	}
}

func TestConfigRevision_Deterministic(t *testing.T) {
	c := HCluster{
		Name: "test",
		Services: []HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "web", Image: "nginx:latest", DependsOn: []string{"db"}},
		},
	}
	rev1 := ConfigRevision(c)
	rev2 := ConfigRevision(c)
	if rev1 != rev2 {
		t.Errorf("same config produced different revisions:\n  %s\n  %s", rev1, rev2)
	}
}

func TestConfigRevision_ServiceOrderIrrelevant(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{
			{Name: "db", Image: "postgres:16"},
			{Name: "web", Image: "nginx:latest"},
		},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{
			{Name: "web", Image: "nginx:latest"},
			{Name: "db", Image: "postgres:16"},
		},
	}
	if ConfigRevision(c1) != ConfigRevision(c2) {
		t.Error("reordered services produced different revisions")
	}
}

func TestConfigRevision_MapOrderIrrelevant(t *testing.T) {
	mkCluster := func(env map[string]string) HCluster {
		return HCluster{
			Name: "test",
			Services: []HService{
				{Name: "app", Image: "myapp", Environment: env},
			},
		}
	}

	// Go maps have nondeterministic iteration; build two maps with same content.
	env1 := map[string]string{"A": "1", "B": "2", "C": "3"}
	env2 := map[string]string{"C": "3", "A": "1", "B": "2"}

	rev1 := ConfigRevision(mkCluster(env1))
	rev2 := ConfigRevision(mkCluster(env2))
	if rev1 != rev2 {
		t.Error("same environment in different map order produced different revisions")
	}
}

func TestConfigRevision_ChangedImageDiffers(t *testing.T) {
	c1 := HCluster{
		Name:     "test",
		Services: []HService{{Name: "web", Image: "nginx:1.25"}},
	}
	c2 := HCluster{
		Name:     "test",
		Services: []HService{{Name: "web", Image: "nginx:1.26"}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different images produced same revision")
	}
}

func TestConfigRevision_ChangedEnvDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "app", Image: "myapp",
			Environment: map[string]string{"DB_HOST": "db-1"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "app", Image: "myapp",
			Environment: map[string]string{"DB_HOST": "db-2"},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different environment produced same revision")
	}
}

func TestConfigRevision_ChangedPortsDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Ports: map[string]string{"8080": "80"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Ports: map[string]string{"9090": "80"},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different ports produced same revision")
	}
}

func TestConfigRevision_ChangedHealthcheckDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Healthchecks: []Healthcheck{{Name: "hc", Interval: "10s"}},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Healthchecks: []Healthcheck{{Name: "hc", Interval: "30s"}},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different healthcheck interval produced same revision")
	}
}

func TestConfigRevision_ChangedResourcesDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Resources: &Resources{CPULimit: "0.5"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Resources: &Resources{CPULimit: "1.0"},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different resources produced same revision")
	}
}

func TestConfigRevision_ChangedBuildDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name:  "app",
			Build: &Build{Context: ".", Dockerfile: "Dockerfile", Target: "dev"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name:  "app",
			Build: &Build{Context: ".", Dockerfile: "Dockerfile", Target: "prod"},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different build target produced same revision")
	}
}

func TestConfigRevision_AddedServiceDiffers(t *testing.T) {
	c1 := HCluster{
		Name:     "test",
		Services: []HService{{Name: "web", Image: "nginx"}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{
			{Name: "web", Image: "nginx"},
			{Name: "db", Image: "postgres"},
		},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("added service produced same revision")
	}
}

func TestConfigRevision_ChangedClusterNameDiffers(t *testing.T) {
	c1 := HCluster{
		Name:     "prod",
		Services: []HService{{Name: "web", Image: "nginx"}},
	}
	c2 := HCluster{
		Name:     "staging",
		Services: []HService{{Name: "web", Image: "nginx"}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different cluster names produced same revision")
	}
}

func TestConfigRevision_Prefix(t *testing.T) {
	rev := ConfigRevision(HCluster{
		Name:     "test",
		Services: []HService{{Name: "web", Image: "nginx"}},
	})
	if len(rev) < 7 || rev[:7] != "sha256:" {
		t.Errorf("expected sha256: prefix, got %s", rev)
	}
}

func TestConfigRevision_DependsOnOrderIrrelevant(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			DependsOn: []string{"db", "cache"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			DependsOn: []string{"cache", "db"},
		}},
	}
	if ConfigRevision(c1) != ConfigRevision(c2) {
		t.Error("reordered depends_on produced different revisions")
	}
}

func TestConfigRevision_HealthcheckOrderIrrelevant(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Healthchecks: []Healthcheck{
				{Name: "hc-a", Interval: "10s"},
				{Name: "hc-b", Interval: "30s"},
			},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Healthchecks: []Healthcheck{
				{Name: "hc-b", Interval: "30s"},
				{Name: "hc-a", Interval: "10s"},
			},
		}},
	}
	if ConfigRevision(c1) != ConfigRevision(c2) {
		t.Error("reordered healthchecks produced different revisions")
	}
}

func TestConfigRevision_FormattingOnlyNoChange(t *testing.T) {
	hcl1 := `cluster "test" {
  service "web" {
    image = "nginx:latest"
    environment = {
      "A" = "1"
      "B" = "2"
    }
  }
}`
	hcl2 := `cluster "test" {
    service "web" {
        image       = "nginx:latest"
        environment = {
            "B" = "2"
            "A" = "1"
        }
    }
}`
	m1, err := ParseManifest(hcl1)
	if err != nil {
		t.Fatalf("parse hcl1: %v", err)
	}
	m2, err := ParseManifest(hcl2)
	if err != nil {
		t.Fatalf("parse hcl2: %v", err)
	}
	if ConfigRevision(m1.Clusters[0]) != ConfigRevision(m2.Clusters[0]) {
		t.Error("formatting-only HCL change produced different revision")
	}
}

func TestConfigRevision_ChangedVolumesDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "app", Image: "myapp",
			Volumes: map[string]string{"/data": "/data"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "app", Image: "myapp",
			Volumes: map[string]string{"/data": "/mnt/data"},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different volumes produced same revision")
	}
}

func TestConfigRevision_ChangedLabelsDiffers(t *testing.T) {
	c1 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "app", Image: "myapp",
			Labels: map[string]string{"tier": "frontend"},
		}},
	}
	c2 := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "app", Image: "myapp",
			Labels: map[string]string{"tier": "backend"},
		}},
	}
	if ConfigRevision(c1) == ConfigRevision(c2) {
		t.Error("different labels produced same revision")
	}
}

func TestResourceRevision_Deterministic(t *testing.T) {
	n := compute.NewNode(
		compute.WithName("web"),
		compute.WithImage("nginx:latest"),
		compute.WithPorts(compute.Ports{"8080": "80"}),
	)
	rev1 := ResourceRevision(n)
	rev2 := ResourceRevision(n)
	if rev1 != rev2 {
		t.Errorf("same node produced different revisions: %s vs %s", rev1, rev2)
	}
}

func TestResourceRevision_DifferentImageDiffers(t *testing.T) {
	n1 := compute.NewNode(compute.WithName("web"), compute.WithImage("nginx:1.25"))
	n2 := compute.NewNode(compute.WithName("web"), compute.WithImage("nginx:1.26"))
	if ResourceRevision(n1) == ResourceRevision(n2) {
		t.Error("different images should produce different revisions")
	}
}

func TestResourceRevision_IgnoresRuntimeState(t *testing.T) {
	n1 := compute.NewNode(compute.WithName("web"), compute.WithImage("nginx"))
	n2 := compute.NewNode(compute.WithName("web"), compute.WithImage("nginx"), compute.WithId("abc123"))
	n2.SetOutput("container_id", "xyz")

	if ResourceRevision(n1) != ResourceRevision(n2) {
		t.Error("runtime state (Id, Outputs) should not affect revision")
	}
}

func TestResourceRevision_IncludesResourceType(t *testing.T) {
	n1 := compute.NewNode(compute.WithName("net"), compute.WithResourceType(compute.ResNetwork))
	n2 := compute.NewNode(compute.WithName("net"), compute.WithResourceType(compute.ResVPC))
	if ResourceRevision(n1) == ResourceRevision(n2) {
		t.Error("different resource types should produce different revisions")
	}
}

func TestResourceRevision_IncludesProperties(t *testing.T) {
	n1 := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr": "10.0.0.0/16"}),
	)
	n2 := compute.NewNode(
		compute.WithName("vpc"),
		compute.WithResourceType(compute.ResVPC),
		compute.WithProperties(map[string]any{"cidr": "172.16.0.0/16"}),
	)
	if ResourceRevision(n1) == ResourceRevision(n2) {
		t.Error("different properties should produce different revisions")
	}
}

func TestResourceRevision_IncludesScope(t *testing.T) {
	n1 := compute.NewNode(compute.WithName("web"), compute.WithScope("prod/compute"))
	n2 := compute.NewNode(compute.WithName("web"), compute.WithScope("staging/compute"))
	if ResourceRevision(n1) == ResourceRevision(n2) {
		t.Error("different scopes should produce different revisions")
	}
}

func TestResourceRevision_Prefix(t *testing.T) {
	n := compute.NewNode(compute.WithName("web"), compute.WithImage("nginx"))
	rev := ResourceRevision(n)
	if len(rev) < 7 || rev[:7] != "sha256:" {
		t.Errorf("expected sha256: prefix, got %s", rev)
	}
}

func TestResourceRevision_MapOrderIrrelevant(t *testing.T) {
	n1 := compute.NewNode(
		compute.WithName("web"),
		compute.WithEnv(map[string]string{"A": "1", "B": "2", "C": "3"}),
	)
	n2 := compute.NewNode(
		compute.WithName("web"),
		compute.WithEnv(map[string]string{"C": "3", "A": "1", "B": "2"}),
	)
	if ResourceRevision(n1) != ResourceRevision(n2) {
		t.Error("map order should not affect resource revision")
	}
}

func TestResourceRevision_IncludesHealthcheckResourcesBuildContextAndTags(t *testing.T) {
	base := compute.NewNode(compute.WithName("app"), compute.WithImage("myapp"))

	withHealthcheck := compute.NewNode(compute.WithName("app"), compute.WithImage("myapp"),
		compute.WithHealthcheck(&compute.Healthcheck{Test: "curl localhost", Interval: "10s"}))
	withResources := compute.NewNode(compute.WithName("app"), compute.WithImage("myapp"),
		compute.WithResources(&compute.Resources{CPULimit: "1.0"}))
	withContext := compute.NewNode(compute.WithName("app"),
		compute.WithContext(&compute.Context{Path: ".", File: "Dockerfile", Target: "prod"}))
	withTags := compute.NewNode(compute.WithName("app"), compute.WithImage("myapp"),
		compute.WithTags([]string{"blue"}))

	cases := map[string]*compute.Node{
		"healthcheck": withHealthcheck,
		"resources":   withResources,
		"context":     withContext,
		"tags":        withTags,
	}
	for name, node := range cases {
		if ResourceRevision(base) == ResourceRevision(node) {
			t.Errorf("%s should change the resource revision", name)
		}
	}
}

func TestResourceRevision_PropertyTypesAreDistinct(t *testing.T) {
	boolNode := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("enabled", true))
	stringNode := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("enabled", "true"))
	sliceNode := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("enabled", []string{"true"}))

	if ResourceRevision(boolNode) == ResourceRevision(stringNode) {
		t.Error("boolean true and string \"true\" must hash differently")
	}
	if ResourceRevision(boolNode) == ResourceRevision(sliceNode) {
		t.Error("boolean and slice values must hash differently")
	}
}

func TestResourceRevision_JSONRoundTripStable(t *testing.T) {
	original := compute.NewNode(
		compute.WithName("subnet"),
		compute.WithScope("prod/network"),
		compute.WithResourceType(compute.ResSubnet),
		compute.WithProperties(map[string]any{
			"cidr_block": "10.0.1.0/24",
			"public":     true,
			"zones":      []string{"a", "b"},
			"tags":       map[string]any{"env": "prod", "tier": float64(2)},
			"vpc_id":     map[string]any{"_ref": true, "resource": "vpc", "output": "id"},
		}),
	)

	before := ResourceRevision(original)
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var restored compute.Node
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	after := ResourceRevision(&restored)
	if before != after {
		t.Fatalf("revision changed after JSON round-trip:\n%s\n%s", before, after)
	}
}

func TestResourceRevisionForDesired_CompleteAndDeterministic(t *testing.T) {
	r := DesiredResource{
		ID:       ResourceID{Cluster: "prod", Scope: "app", Name: "api"},
		Provider: "docker",
		Service: ServiceSpec{
			Image:       "myapp:v1",
			Command:     "serve",
			Entrypoint:  "/entrypoint",
			Environment: map[string]string{"A": "1", "B": "2"},
			Ports:       map[string]string{"8080": "80"},
			Volumes:     map[string]string{"/data": "/data"},
			Labels:      map[string]string{"tier": "backend"},
			Networks:    []string{"helios-prod"},
			Build: &BuildSpec{
				Context:    ".",
				Dockerfile: "Dockerfile",
				Args:       map[string]string{"GO": "1.26"},
				Target:     "runtime",
			},
			Healthchecks: []HealthcheckSpec{{Test: "curl localhost", Interval: "10s"}},
			Resources:    &ResourcesSpec{CPULimit: "1.0", MemoryLimit: "512m"},
		},
		Properties: map[string]any{
			"bool":   true,
			"string": "true",
			"list":   []any{"a", float64(1)},
		},
		DependsOn: []string{"db"},
	}

	rev1 := ResourceRevisionForDesired(r)
	rev2 := ResourceRevisionForDesired(r)
	if rev1 != rev2 {
		t.Fatalf("same desired resource produced different revisions: %s vs %s", rev1, rev2)
	}
	if len(rev1) < 7 || rev1[:7] != "sha256:" {
		t.Fatalf("expected sha256 prefix, got %s", rev1)
	}

	clone := r.Clone()
	clone.Service.Environment["A"] = "changed"
	if ResourceRevisionForDesired(r) == ResourceRevisionForDesired(clone) {
		t.Fatal("changing service environment should change revision")
	}
}

// preHELIOS301DefaultConfigRevision and preHELIOS301DefaultResourceRevision
// were produced by the base revision implementation at commit fd70143 for
// preHELIOS301UpgradeCluster and preHELIOS301UpgradeResource. They pin the
// legacy hashes so unchanged ""/"docker" state cannot silently churn on
// upgrade.
const (
	preHELIOS301DefaultConfigRevision   = "sha256:41e952333cbb4ffab2976dcaf6605983c1dce9827e3ace8904036bab36b60a12"
	preHELIOS301DefaultResourceRevision = "sha256:24117d9ee4e193bce71dd7a13797a45f8c5971cdbda0651d0afcacf11ff25c70"
)

func preHELIOS301UpgradeCluster() HCluster {
	return HCluster{
		Name: "prod",
		Services: []HService{
			{
				Name:        "web",
				Image:       "nginx:1.27",
				Provider:    "",
				Environment: map[string]string{"B": "2", "A": "1"},
				Ports:       map[string]string{"8080": "80"},
				DependsOn:   []string{"db"},
			},
			{
				Name:     "db",
				Image:    "postgres:16",
				Provider: "docker",
			},
		},
	}
}

func preHELIOS301UpgradeResource() DesiredResource {
	return DesiredResource{
		ID:       ResourceID{Cluster: "prod", Scope: "app", Name: "api"},
		Provider: "docker",
		Service: ServiceSpec{
			Image:        "myapp:v1",
			Command:      "serve",
			Entrypoint:   "/entrypoint",
			WorkingDir:   "/app",
			User:         "app",
			Hostname:     "api",
			Restart:      "always",
			Replicas:     2,
			EnvFile:      ".env",
			Ports:        map[string]string{"8080": "80"},
			Volumes:      map[string]string{"/data": "/data"},
			Environment:  map[string]string{"A": "1", "B": "2"},
			Labels:       map[string]string{"tier": "backend"},
			Expose:       []string{"8080"},
			Networks:     []string{"helios-prod"},
			Healthchecks: []HealthcheckSpec{{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"}},
			Resources:    &ResourcesSpec{CPULimit: "1.0", MemoryLimit: "512m"},
		},
		Properties: map[string]any{"tier": "backend", "replicas": float64(2)},
		DependsOn:  []string{"db"},
	}
}

func TestHashProvider_LegacyDefaultCompatibility(t *testing.T) {
	tests := []struct {
		provider string
		want     string
	}{
		{provider: "", want: ""},
		{provider: "docker", want: ""},
		{provider: "aws", want: "aws"},
		{provider: "gcp", want: "gcp"},
	}

	for _, tt := range tests {
		t.Run(tt.provider, func(t *testing.T) {
			if got := hashProvider(tt.provider); got != tt.want {
				t.Fatalf("hashProvider(%q) = %q, want %q", tt.provider, got, tt.want)
			}
		})
	}
}

func TestConfigRevision_PreHELIOS301DefaultProviderCompatibility(t *testing.T) {
	cluster := preHELIOS301UpgradeCluster()
	explicit := cluster
	explicit.Services = append([]HService(nil), cluster.Services...)
	explicit.Services[0].Provider = "docker"

	if got := ConfigRevision(cluster); got != preHELIOS301DefaultConfigRevision {
		t.Fatalf("empty-provider ConfigRevision changed across upgrade:\n got %s\nwant %s", got, preHELIOS301DefaultConfigRevision)
	}
	if got := ConfigRevision(explicit); got != preHELIOS301DefaultConfigRevision {
		t.Fatalf("explicit-docker ConfigRevision changed across upgrade:\n got %s\nwant %s", got, preHELIOS301DefaultConfigRevision)
	}
}

func TestConfigRevision_NonDefaultProviderOneTimeRevisionChange(t *testing.T) {
	cluster := preHELIOS301UpgradeCluster()
	cluster.Services[0].Provider = "aws"

	// The base revision ignored provider entirely, so this fixture's pre-change
	// hash was preHELIOS301DefaultConfigRevision. A one-time change is expected
	// for non-default providers because their identity was previously omitted.
	if got := ConfigRevision(cluster); got == preHELIOS301DefaultConfigRevision {
		t.Fatal("non-default provider must add identity to the config revision")
	}

	other := cluster
	other.Services = append([]HService(nil), cluster.Services...)
	other.Services[0].Provider = "gcp"
	if ConfigRevision(cluster) == ConfigRevision(other) {
		t.Fatal("different non-default providers must produce different config revisions")
	}
}

func TestResourceRevisionForDesired_PreHELIOS301DefaultProviderCompatibility(t *testing.T) {
	resource := preHELIOS301UpgradeResource()
	empty := resource.Clone()
	empty.Provider = ""

	if got := ResourceRevisionForDesired(resource); got != preHELIOS301DefaultResourceRevision {
		t.Fatalf("explicit-docker resource revision changed across upgrade:\n got %s\nwant %s", got, preHELIOS301DefaultResourceRevision)
	}
	if got := ResourceRevisionForDesired(empty); got != preHELIOS301DefaultResourceRevision {
		t.Fatalf("empty-provider resource revision changed across upgrade:\n got %s\nwant %s", got, preHELIOS301DefaultResourceRevision)
	}
	if got := ResourceRevision(resource.CanonicalNode()); got != preHELIOS301DefaultResourceRevision {
		t.Fatalf("ResourceRevision must retain the legacy canonical node hash:\n got %s\nwant %s", got, preHELIOS301DefaultResourceRevision)
	}
}

func TestResourceRevisionForDesired_NonDefaultProviderOneTimeRevisionChange(t *testing.T) {
	resource := preHELIOS301UpgradeResource()
	resource.Provider = "aws"

	// Pre-PR-157 desired revisions ignored provider, so non-default state that
	// persisted the legacy hash plans one update when provider identity first
	// appears in the revision. This is intentional and limited to non-default
	// providers; default-provider state retains its legacy hash above.
	if got := ResourceRevisionForDesired(resource); got == preHELIOS301DefaultResourceRevision {
		t.Fatal("non-default provider must add identity to the desired resource revision")
	}

	other := resource.Clone()
	other.Provider = "gcp"
	if ResourceRevisionForDesired(resource) == ResourceRevisionForDesired(other) {
		t.Fatal("different non-default providers must produce different resource revisions")
	}
}

func TestConfigRevision_ProviderOnlyChangeDiffers(t *testing.T) {
	base := HCluster{
		Name:     "prod",
		Services: []HService{{Name: "web", Image: "nginx:1.27", Provider: "docker"}},
	}
	changed := base
	changed.Services = append([]HService(nil), base.Services...)
	changed.Services[0].Provider = "aws"

	if ConfigRevision(base) == ConfigRevision(changed) {
		t.Fatal("provider-only change must change the config revision")
	}
}

func TestConfigRevision_DefaultProviderEquivalentToDocker(t *testing.T) {
	base := HCluster{
		Name:     "prod",
		Services: []HService{{Name: "web", Image: "nginx:1.27"}},
	}
	explicit := base
	explicit.Services = append([]HService(nil), base.Services...)
	explicit.Services[0].Provider = "docker"

	if ConfigRevision(base) != ConfigRevision(explicit) {
		t.Fatal("empty provider and explicit docker must produce the same config revision")
	}
}

func TestConfigRevision_ExplicitProviderDeterministic(t *testing.T) {
	cluster := HCluster{
		Name:     "prod",
		Services: []HService{{Name: "web", Image: "nginx:1.27", Provider: "aws"}},
	}
	if ConfigRevision(cluster) != ConfigRevision(cluster) {
		t.Fatal("same explicit provider must produce a deterministic config revision")
	}
}

func TestResourceRevisionForDesired_ProviderOnlyChangeDiffers(t *testing.T) {
	resource := DesiredResource{
		ID:       ResourceID{Cluster: "prod", Scope: "app", Name: "api"},
		Provider: "docker",
		Service: ServiceSpec{
			Image:       "myapp:v1",
			Environment: map[string]string{"A": "1"},
		},
	}
	changed := resource.Clone()
	changed.Provider = "aws"

	if ResourceRevisionForDesired(resource) == ResourceRevisionForDesired(changed) {
		t.Fatal("provider-only change must change the desired resource revision")
	}
}

func TestResourceRevisionForDesired_DefaultProviderEquivalentToDocker(t *testing.T) {
	resource := DesiredResource{
		ID:      ResourceID{Cluster: "prod", Name: "api"},
		Service: ServiceSpec{Image: "nginx:1.27"},
	}
	explicit := resource.Clone()
	explicit.Provider = "docker"

	if ResourceRevisionForDesired(resource) != ResourceRevisionForDesired(explicit) {
		t.Fatal("empty provider and explicit docker must produce the same desired resource revision")
	}
	if resource.Provider != "" {
		t.Fatalf("revision calculation mutated empty provider to %q", resource.Provider)
	}
	if explicit.Provider != "docker" {
		t.Fatalf("revision calculation mutated explicit provider to %q", explicit.Provider)
	}
}

func TestResourceRevisionForDesired_SameProviderAndInputsStable(t *testing.T) {
	resource := DesiredResource{
		ID:       ResourceID{Cluster: "prod", Name: "api"},
		Provider: "aws",
		Service: ServiceSpec{
			Image:       "myapp:v1",
			Environment: map[string]string{"A": "1"},
			Ports:       map[string]string{"8080": "80"},
		},
		Properties: map[string]any{"tier": "backend"},
	}
	original := resource.Clone()

	if ResourceRevisionForDesired(resource) != ResourceRevisionForDesired(original) {
		t.Fatal("same provider and inputs must produce the same desired resource revision")
	}
	if resource.Provider != original.Provider {
		t.Fatalf("revision calculation mutated provider: got %q, want %q", resource.Provider, original.Provider)
	}
}

func TestResourceRevision_NodeShapeUnchangedByProviderWork(t *testing.T) {
	node := compute.NewNode(
		compute.WithName("api"),
		compute.WithImage("nginx:1.27"),
		compute.WithEnv(map[string]string{"A": "1"}),
	)
	before := ResourceRevision(node)
	after := ResourceRevision(node)

	if before != after {
		t.Fatal("resource revision must remain deterministic for equivalent compute nodes")
	}
}

func TestResourceRevision_PropertyNumericTypesCanonicalize(t *testing.T) {
	intNode := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("replicas", int(2)))
	int64Node := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("replicas", int64(2)))
	floatNode := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("replicas", float64(2)))
	stringNode := compute.NewNode(compute.WithName("vpc"), compute.WithProperty("replicas", "2"))

	if ResourceRevision(intNode) != ResourceRevision(int64Node) {
		t.Error("int and int64 numeric values should canonicalize equally")
	}
	if ResourceRevision(intNode) != ResourceRevision(floatNode) {
		t.Error("integral numeric values should canonicalize equally")
	}
	if ResourceRevision(intNode) == ResourceRevision(stringNode) {
		t.Error("number 2 and string \"2\" must hash differently")
	}
}

func TestConfigRevision_AllHealthchecksDeterministic(t *testing.T) {
	cluster := HCluster{
		Name: "test",
		Services: []HService{{
			Name: "web", Image: "nginx",
			Healthchecks: []Healthcheck{
				{Name: "cmd", Test: "curl -f localhost", Interval: "5s", Retries: 3},
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
				{Name: "tcp", TCP: "localhost:9090", Timeout: "2s"},
			},
		}},
	}
	original := ConfigRevision(cluster)

	reordered := cluster
	reordered.Services = append([]HService(nil), cluster.Services...)
	reordered.Services[0].Healthchecks = append([]Healthcheck(nil), cluster.Services[0].Healthchecks...)
	reordered.Services[0].Healthchecks[0], reordered.Services[0].Healthchecks[2] = reordered.Services[0].Healthchecks[2], reordered.Services[0].Healthchecks[0]
	if ConfigRevision(reordered) != original {
		t.Fatal("healthcheck declaration order must not change the config revision")
	}

	secondChanged := cluster
	secondChanged.Services = append([]HService(nil), cluster.Services...)
	secondChanged.Services[0].Healthchecks = append([]Healthcheck(nil), cluster.Services[0].Healthchecks...)
	secondChanged.Services[0].Healthchecks[1].HTTP = "http://localhost:9090/health"
	if ConfigRevision(secondChanged) == original {
		t.Fatal("changing the second healthcheck must change the config revision")
	}

	thirdChanged := cluster
	thirdChanged.Services = append([]HService(nil), cluster.Services...)
	thirdChanged.Services[0].Healthchecks = append([]Healthcheck(nil), cluster.Services[0].Healthchecks...)
	thirdChanged.Services[0].Healthchecks[2].TCP = "localhost:9091"
	if ConfigRevision(thirdChanged) == original {
		t.Fatal("changing the third healthcheck must change the config revision")
	}

	if cluster.Services[0].Healthchecks[0].Name != "cmd" ||
		cluster.Services[0].Healthchecks[1].Name != "http" ||
		cluster.Services[0].Healthchecks[2].Name != "tcp" {
		t.Fatalf("config revision mutated healthcheck order: %#v", cluster.Services[0].Healthchecks)
	}
}

func TestResourceRevision_IncludesEveryHealthcheck(t *testing.T) {
	base := compute.NewNode(
		compute.WithName("app"),
		compute.WithHealthchecks([]compute.Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
		}),
	)
	withSecond := compute.NewNode(
		compute.WithName("app"),
		compute.WithHealthchecks([]compute.Healthcheck{
			{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
			{Name: "cmd", Test: "curl -f localhost", Interval: "5s", Retries: 3},
		}),
	)
	reordered := compute.NewNode(
		compute.WithName("app"),
		compute.WithHealthchecks([]compute.Healthcheck{
			{Name: "cmd", Test: "curl -f localhost", Interval: "5s", Retries: 3},
			{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
		}),
	)

	if ResourceRevision(base) == ResourceRevision(withSecond) {
		t.Fatal("adding a second healthcheck must change the resource revision")
	}
	if ResourceRevision(withSecond) != ResourceRevision(reordered) {
		t.Fatal("healthcheck declaration order must not change the resource revision")
	}
}

func TestResourceRevisionForDesired_IncludesAllHealthchecks(t *testing.T) {
	resource := DesiredResource{
		ID:       ResourceID{Cluster: "prod", Name: "api"},
		Provider: "docker",
		Service: ServiceSpec{
			Image: "nginx:alpine",
			Healthchecks: []HealthcheckSpec{
				{Name: "cmd", Test: "curl -f localhost", Interval: "5s", Retries: 3},
				{Name: "http", HTTP: "http://localhost:8080/health", Interval: "10s"},
				{Name: "tcp", TCP: "localhost:9090", Timeout: "2s"},
			},
		},
	}
	original := resource.Clone()

	node := resource.CanonicalNode()
	if len(node.Healthchecks) != 3 {
		t.Fatalf("canonical node must retain every healthcheck: %#v", node.Healthchecks)
	}
	if node.Healthcheck == nil || node.Healthcheck.Name != "cmd" {
		t.Fatalf("legacy healthcheck should retain the Test check: %#v", node.Healthcheck)
	}

	secondChanged := resource.Clone()
	secondChanged.Service.Healthchecks[1].HTTP = "http://localhost:9090/health"
	if ResourceRevisionForDesired(resource) == ResourceRevisionForDesired(secondChanged) {
		t.Fatal("changing the second healthcheck must change the resource revision")
	}

	thirdChanged := resource.Clone()
	thirdChanged.Service.Healthchecks[2].TCP = "localhost:9091"
	if ResourceRevisionForDesired(resource) == ResourceRevisionForDesired(thirdChanged) {
		t.Fatal("changing the third healthcheck must change the resource revision")
	}

	reordered := resource.Clone()
	reordered.Service.Healthchecks[0], reordered.Service.Healthchecks[2] = reordered.Service.Healthchecks[2], reordered.Service.Healthchecks[0]
	if ResourceRevisionForDesired(resource) != ResourceRevisionForDesired(reordered) {
		t.Fatal("healthcheck declaration order must not change the resource revision")
	}

	if ResourceRevisionForDesired(resource) != ResourceRevisionForDesired(original) {
		t.Fatal("revision calculation must not mutate the source resource")
	}
	if resource.Service.Healthchecks[0].Name != "cmd" || resource.Service.Healthchecks[1].Name != "http" || resource.Service.Healthchecks[2].Name != "tcp" {
		t.Fatalf("revision calculation mutated healthcheck order: %#v", resource.Service.Healthchecks)
	}
}

func helios305RevisionCluster() HCluster {
	return helios305NamedCluster()
}

func helios305SetEnvRef(cluster *HCluster, ref SecretRef) {
	cluster.Services[0].SecretEnvRefs["DB_PASSWORD"] = ref
	cluster.Services[0].Environment["DB_PASSWORD"] = ref.ReferenceName()
	aggregate := cluster.SecretRefs["api"]
	aggregate.Environment = map[string]SecretRef{"DB_PASSWORD": ref}
	cluster.SecretRefs["api"] = aggregate
}

func helios305SetBuildRef(cluster *HCluster, ref SecretRef) {
	cluster.Services[0].Build.SecretBuildArgRefs["BUILD_TOKEN"] = ref
	cluster.Services[0].Build.Args["BUILD_TOKEN"] = ref.ReferenceName()
	aggregate := cluster.SecretRefs["api"]
	aggregate.BuildArgs = map[string]SecretRef{"BUILD_TOKEN": ref}
	cluster.SecretRefs["api"] = aggregate
}

func TestConfigRevision_BindsStructuredRefComponents(t *testing.T) {
	base := helios305RevisionCluster()
	baseline := ConfigRevision(base)
	cases := []struct {
		name   string
		mutate func(*HCluster)
	}{
		{"env namespace", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "other", Name: "db", Field: "password"})
		}},
		{"env name", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "other", Field: "password"})
		}},
		{"env field", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "db", Field: "token"})
		}},
		{"env instance", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "alpha", Field: "password"})
		}},
		{"env index mode", func(c *HCluster) {
			helios305SetEnvRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "password", InstanceIsIndex: true})
		}},
		{"build namespace", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "other", Name: "db", Field: "token"})
		}},
		{"build name", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "other", Field: "token"})
		}},
		{"build field", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "db", Field: "password"})
		}},
		{"build instance", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "alpha", Field: "token"})
		}},
		{"build index mode", func(c *HCluster) {
			helios305SetBuildRef(c, SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "token", InstanceIsIndex: true})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cluster := helios305RevisionCluster()
			tc.mutate(&cluster)
			if ConfigRevision(cluster) == baseline {
				t.Fatal("config revision did not bind structured reference component")
			}
		})
	}
}

func TestResourceRevisionForDesired_BindsStructuredRefComponents(t *testing.T) {
	base := NewDesiredState(helios305RevisionCluster()).Resources[0]
	baseline := ResourceRevisionForDesired(base)
	cases := []struct {
		name   string
		mutate func(*DesiredResource)
	}{
		{"env namespace with identical rendering", func(r *DesiredResource) {
			r.Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "other", Name: "db", Field: "password"}
		}},
		{"env instance with identical rendering", func(r *DesiredResource) {
			r.Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "password"}
			r.Service.Environment["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "0", Field: "password"}.ReferenceName()
		}},
		{"build namespace with identical rendering", func(r *DesiredResource) {
			r.Service.Build.SecretArgRefs["BUILD_TOKEN"] = SecretRef{Namespace: "other", Name: "db", Field: "token"}
		}},
		{"env index mode with identical rendering", func(r *DesiredResource) {
			r.Service.SecretEnvRefs["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "default", Field: "password", InstanceIsIndex: true}
			r.Service.Environment["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "db", Instance: "default", Field: "password", InstanceIsIndex: true}.ReferenceName()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource := base.Clone()
			tc.mutate(&resource)
			if ResourceRevisionForDesired(resource) == baseline {
				t.Fatal("resource revision did not bind structured reference component")
			}
		})
	}
}

func TestSecretRevision_ValueOnlyChangesStableAndSentinelFree(t *testing.T) {
	parse := func(t *testing.T, sentinel string) *HCluster {
		t.Helper()
		cluster, err := ParseClusterConfig(`
variable "credentials" {
  sensitive = true
  default   = "` + sentinel + `"
}
cluster "prod" {
  secret "db" {
    namespace = "apps"
    value     = var.credentials
  }
  service "api" {
    build {
      context    = "."
      dockerfile = "Dockerfile"
      args = {
        BUILD_TOKEN = secret.db.value
      }
    }
    environment = {
      DB_PASSWORD = secret.db.value
    }
  }
}
`)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		return cluster
	}

	first := parse(t, "HELIOS305-ENV-7f3a91")
	second := parse(t, "HELIOS305-BUILD-9c4e28")
	firstDesired := NewDesiredState(*first)
	secondDesired := NewDesiredState(*second)

	if ConfigRevision(*first) != ConfigRevision(*second) {
		t.Fatal("value-only change altered config revision")
	}
	if firstDesired.Revision != secondDesired.Revision {
		t.Fatal("value-only change altered desired revision")
	}
	if ResourceRevisionForDesired(firstDesired.Resources[0]) != ResourceRevisionForDesired(secondDesired.Resources[0]) {
		t.Fatal("value-only change altered resource revision")
	}
	for _, revision := range []string{
		ConfigRevision(*first),
		firstDesired.Revision,
		ResourceRevisionForDesired(firstDesired.Resources[0]),
	} {
		assertNoModelSentinel(t, revision, "HELIOS305-ENV-7f3a91", "HELIOS305-BUILD-9c4e28")
	}
}

func TestSecretRevision_DeterministicAcrossOrdering(t *testing.T) {
	build := func(reverse bool) HCluster {
		cluster := helios305RevisionCluster()
		worker := HService{
			Name:  "worker",
			Image: "example/worker:1",
			Environment: map[string]string{
				"TOKEN":    "secret.db.token",
				"PASSWORD": "secret.db.password",
			},
			SecretEnvRefs: map[string]SecretRef{
				"TOKEN":    {Namespace: "apps", Name: "db", Field: "token"},
				"PASSWORD": {Namespace: "apps", Name: "db", Field: "password"},
			},
		}
		cluster.Services = append(cluster.Services, worker)
		workerRefs := ServiceSecretRefs{Environment: worker.SecretEnvRefs}
		cluster.SecretRefs["worker"] = workerRefs
		if reverse {
			cluster.Services[0], cluster.Services[1] = cluster.Services[1], cluster.Services[0]
			cluster.Secrets[0].Fields[0], cluster.Secrets[0].Fields[1] = cluster.Secrets[0].Fields[1], cluster.Secrets[0].Fields[0]
			cluster.Secrets[0].References[0], cluster.Secrets[0].References[1] = cluster.Secrets[0].References[1], cluster.Secrets[0].References[0]
		}
		return cluster
	}

	first := build(false)
	second := build(true)
	if ConfigRevision(first) != ConfigRevision(second) {
		t.Fatal("map/service/declaration ordering changed config revision")
	}
	firstDesired := NewDesiredState(first)
	secondDesired := NewDesiredState(second)
	firstByKey := firstDesired.ResourceMap()
	secondByKey := secondDesired.ResourceMap()
	for key := range firstByKey {
		if ResourceRevisionForDesired(*firstByKey[key]) != ResourceRevisionForDesired(*secondByKey[key]) {
			t.Fatalf("ordering changed resource revision for %s", key)
		}
	}
}
