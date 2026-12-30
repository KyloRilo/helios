package model

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/secret"
)

func TestReview_PropertyValidationCoversAllContainerShapes(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "slice of string maps", value: func(v string) any {
			return []map[string]string{{"value": v}}
		}},
		{name: "slice of string slices", value: func(v string) any {
			return []map[string][]string{{"value": {v}}}
		}},
		{name: "slice of string-map maps", value: func(v string) any {
			return []map[string]map[string]string{{"value": {"nested": v}}}
		}},
		{name: "map of string slices", value: func(v string) any {
			return map[string][]string{"value": {v}}
		}},
		{name: "map of string maps", value: func(v string) any {
			return map[string]map[string]string{"value": {"nested": v}}
		}},
		{name: "map of string-map slices", value: func(v string) any {
			return map[string][]map[string]string{"value": {{"nested": v}}}
		}},
	}
	values := []struct {
		name string
		make func(string) string
	}{
		{name: "raw", make: func(s string) string { return s }},
		{name: "marker", make: func(string) string { return secret.Marker }},
		{name: "malformed vault", make: func(string) string { return "vault:broken" }},
		{name: "named", make: func(string) string { return "secret.db.password" }},
	}
	for _, shape := range cases {
		for _, value := range values {
			t.Run(shape.name+"/"+value.name, func(t *testing.T) {
				propertyKey := "config"
				if value.name == "raw" {
					propertyKey = "credentials"
				}
				ds := &DesiredState{
					SchemaVersion: 2,
					ClusterName:   "prod",
					Revision:      "rev-review",
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{propertyKey: shape.value(value.make("HELIOS305-MAP-2d71f4"))},
					}},
				}
				data, err := ds.Marshal()
				if value.name == "raw" {
					if err != nil {
						t.Fatalf("ordinary literal property should be redacted, not rejected: %v", err)
					}
					if strings.Contains(string(data), "HELIOS305-MAP-2d71f4") {
						t.Fatalf("raw property value was not redacted: %s", data)
					}
					return
				}
				if err == nil {
					t.Fatalf("marshal accepted %s value in %s: %s", value.name, shape.name, data)
				}
			})
		}
	}
}

func TestReview_PropertyValuesRoundTripThroughUnmarshal(t *testing.T) {
	shapes := []struct {
		name  string
		value func(string) any
	}{
		{name: "slice of string maps", value: func(v string) any { return []map[string]string{{"value": v}} }},
		{name: "slice of string slices", value: func(v string) any { return []map[string][]string{{"value": {v}}} }},
		{name: "slice of string-map maps", value: func(v string) any { return []map[string]map[string]string{{"value": {"nested": v}}} }},
		{name: "map of string slices", value: func(v string) any { return map[string][]string{"value": {v}} }},
		{name: "map of string maps", value: func(v string) any { return map[string]map[string]string{"value": {"nested": v}} }},
		{name: "map of string-map slices", value: func(v string) any { return map[string][]map[string]string{"value": {{"nested": v}}} }},
	}
	targets := []struct {
		name  string
		value string
		valid bool
	}{
		{name: "raw", value: "HELIOS305-MAP-2d71f4", valid: true},
		{name: "marker", value: secret.Marker},
		{name: "malformed vault", value: "vault:broken"},
		{name: "named", value: "secret.db.password"},
	}
	for _, shape := range shapes {
		for _, target := range targets {
			t.Run(shape.name+"/"+target.name, func(t *testing.T) {
				propertyKey := "config"
				placeholder := "SAFE_VALUE"
				basePlaceholder := placeholder
				if target.valid {
					propertyKey = "credentials"
					basePlaceholder = secret.Marker
				}
				ds := &DesiredState{
					SchemaVersion: 2,
					ClusterName:   "prod",
					Revision:      "rev-review",
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{propertyKey: shape.value(placeholder)},
					}},
				}
				base, err := ds.Marshal()
				if err != nil {
					t.Fatalf("marshal safe base: %v", err)
				}
				oldJSON, _ := json.Marshal(basePlaceholder)
				newJSON, _ := json.Marshal(target.value)
				tampered := []byte(strings.ReplaceAll(string(base), string(oldJSON), string(newJSON)))
				restored, err := UnmarshalDesiredState(tampered)
				if target.valid {
					if err != nil {
						t.Fatalf("ordinary raw property should round-trip redacted: %v", err)
					}
					data, err := restored.Marshal()
					if err != nil {
						t.Fatalf("remarshal: %v", err)
					}
					if strings.Contains(string(data), target.value) {
						t.Fatalf("raw value survived persistence: %s", data)
					}
					return
				}
				if err == nil {
					t.Fatalf("unmarshal accepted %s value in %s", target.name, shape.name)
				}
			})
		}
	}
}

func TestReview_PropertyRedactionSurvivesUnmarshalRoundTrip(t *testing.T) {
	ds := &DesiredState{
		SchemaVersion: 1,
		ClusterName:   "prod",
		Revision:      "rev-review",
		Resources: []DesiredResource{{
			ID:       ResourceID{Cluster: "prod", Name: "app"},
			Provider: "docker",
			Service:  ServiceSpec{Image: "nginx"},
			Properties: map[string]any{
				"credentials": []map[string]string{{"password": "HELIOS305-MAP-2d71f4"}},
				"auth": map[string][]string{
					"tokens": {"HELIOS305-MAP-2d71f4"},
				},
			},
		}},
	}
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(data), "HELIOS305-MAP-2d71f4") {
		t.Fatalf("sensitive property value survived marshal: %s", data)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal encoded: %v", err)
	}
	round, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal decoded: %v", err)
	}
	if strings.Contains(string(round), "HELIOS305-MAP-2d71f4") {
		t.Fatalf("sensitive property value survived round trip: %s", round)
	}
}

func TestReview_DesiredToHServicesDeepCopiesBuildMetadata(t *testing.T) {
	ds := NewDesiredState(helios305NamedCluster())
	svcs := ds.ToHServices()
	if len(svcs) != 1 || svcs[0].Build == nil {
		t.Fatalf("build metadata missing: %#v", svcs)
	}

	svcs[0].Build.Args["BUILD_TOKEN"] = "changed"
	svcs[0].Build.SecretBuildArgRefs["BUILD_TOKEN"] = SecretRef{Namespace: "apps", Name: "other", Field: "token"}
	svcs[0].SecretBuildArgRefs["BUILD_TOKEN"] = SecretRef{Namespace: "apps", Name: "other", Field: "token"}

	if ds.Resources[0].Service.Build.Args["BUILD_TOKEN"] != "secret.db.token" {
		t.Fatal("ToHServices shared build args with desired state")
	}
	if ds.Resources[0].Service.Build.SecretArgRefs["BUILD_TOKEN"].Name != "db" {
		t.Fatal("ToHServices shared build refs with desired state")
	}
}

// The standalone sink validator has no declaration context and rejected
// every valid structured ref, so it was removed in favor of the shared
// persistence validator. The invalid-reference persistence cases below keep
// that boundary covered.

func TestReview_Schema2MarkerWithoutDeclarationsIsRejected(t *testing.T) {
	snapshot := &LeaderConfigSnapshot{
		SchemaVersion: leaderConfigSnapshotSchemaVersion,
		Cluster: HCluster{
			Name: "prod",
			Services: []HService{{
				Name:        "api",
				Image:       "nginx",
				Environment: map[string]string{"API_TOKEN": secret.Marker},
			}},
		},
		ClusterID: ClusterID("prod"),
		Revision:  "rev-placeholder",
	}
	snapshot.Revision = ConfigRevision(snapshot.Cluster)
	if err := snapshot.Validate("prod"); err == nil {
		t.Fatal("schema-2 snapshot with redaction marker and no declarations must be rejected")
	}
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("marshal accepted schema-2 marker without declarations")
	}
}

func TestReview_DesiredRevisionTamperRejected(t *testing.T) {
	ds := NewDesiredState(helios305NamedCluster())
	ds.Revision = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if err := ds.Validate(); err == nil {
		t.Fatal("Validate accepted tampered desired revision")
	}
	if _, err := ds.Marshal(); err == nil {
		t.Fatal("Marshal accepted tampered desired revision")
	}
	data, err := NewDesiredState(helios305NamedCluster()).Marshal()
	if err != nil {
		t.Fatalf("marshal valid: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["revision"] = ds.Revision
	tampered, _ := json.Marshal(raw)
	if _, err := UnmarshalDesiredState(tampered); err == nil {
		t.Fatal("UnmarshalDesiredState accepted tampered revision")
	}
}

func TestReview_Schema2NamedRefsRequireDeclarations(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Services: []HService{{
			Name:          "api",
			Image:         "nginx",
			Environment:   map[string]string{"PUBLIC": "secret.db.password"},
			SecretEnvRefs: map[string]SecretRef{"PUBLIC": {Namespace: "apps", Name: "db", Field: "password"}},
		}},
	}
	snapshot := NewLeaderConfigSnapshot(cluster)
	snapshot.Secrets = nil
	snapshot.SecretRefs = nil
	if err := snapshot.Validate("prod"); err == nil {
		t.Fatal("schema-2 named refs without declarations must be rejected")
	}
}

func TestReview_LeaderSnapshotRevisionTamperRejected(t *testing.T) {
	cluster := helios305NamedCluster()
	snapshot := NewLeaderConfigSnapshot(cluster)
	snapshot.Revision = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if err := snapshot.Validate("prod"); err == nil {
		t.Fatal("Validate accepted tampered leader revision")
	}
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("Marshal accepted tampered leader revision")
	}
	data, err := NewLeaderConfigSnapshot(cluster).Marshal()
	if err != nil {
		t.Fatalf("marshal valid: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["revision"] = snapshot.Revision
	tampered, _ := json.Marshal(raw)
	if _, err := UnmarshalLeaderConfigSnapshot(tampered); err == nil {
		t.Fatal("UnmarshalLeaderConfigSnapshot accepted tampered revision")
	}
}

func TestReview_ToHClusterAndHandoffPreserveEmptyAggregateRefs(t *testing.T) {
	cluster := helios305NamedCluster()
	cluster.SecretRefs = nil
	ds := NewDesiredState(cluster)
	ds.SecretRefs = nil

	rebuilt := ds.ToHCluster()
	if len(rebuilt.SecretRefs) != 1 || rebuilt.SecretRefs["api"].Environment["DB_PASSWORD"].Name != "db" {
		t.Fatalf("ToHCluster did not derive aggregate refs from resources: %#v", rebuilt.SecretRefs)
	}
	rebuilt.SecretRefs["api"].Environment["DB_PASSWORD"] = SecretRef{Namespace: "apps", Name: "other", Field: "password"}
	if ds.Resources[0].Service.SecretEnvRefs["DB_PASSWORD"].Name != "db" {
		t.Fatal("ToHCluster aggregate refs shared resource maps")
	}
}
