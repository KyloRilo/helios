package graph

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/model/compute"
)

func TestClusterGraphUnmarshalRejectsInconsistentTopology(t *testing.T) {
	nodes := []*compute.Node{
		compute.NewNode(compute.WithName("a"), compute.WithResourceType(compute.ResVPC)),
		compute.NewNode(compute.WithName("b"), compute.WithDependsOn([]string{"a"})),
	}
	valid, err := FromNodes(nodes)
	if err != nil {
		t.Fatalf("FromNodes: %v", err)
	}
	validJSON, err := json.Marshal(valid)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	cases := map[string]string{
		"topology node without node": `{"schema_version":1,"nodes":[{"name":"a","status":"READY"}],"dependencies":{"a":[],"ghost":[]}}`,
		"node missing from topology": `{"schema_version":1,"nodes":[{"name":"a","status":"READY"},{"name":"b","status":"READY","depends_on":["a"]}],"dependencies":{"a":[]}}`,
		"duplicate identities":       `{"schema_version":1,"nodes":[{"name":"a","status":"READY"},{"name":"a","status":"READY"}],"dependencies":{"a":[]}}`,
		"unknown dependency":         `{"schema_version":1,"nodes":[{"name":"a","status":"READY"},{"name":"b","status":"READY","depends_on":["missing"]}],"dependencies":{"a":[],"b":["missing"]}}`,
		"cycle":                      `{"schema_version":1,"nodes":[{"name":"a","status":"READY","depends_on":["b"]},{"name":"b","status":"READY","depends_on":["a"]}],"dependencies":{"a":["b"],"b":["a"]}}`,
		"node deps disagree":         `{"schema_version":1,"nodes":[{"name":"a","status":"READY"},{"name":"b","status":"READY","depends_on":["a"]}],"dependencies":{"a":[],"b":[]}}`,
		"dep key not node":           `{"schema_version":1,"nodes":[{"name":"a","status":"READY"}],"dependencies":{"ghost":[]}}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			var cg ClusterGraph
			err := json.Unmarshal([]byte(raw), &cg)
			if err == nil {
				t.Fatal("expected error")
			}
		})
	}

	var cg ClusterGraph
	if err := json.Unmarshal(validJSON, &cg); err != nil {
		t.Fatalf("valid graph should round-trip: %v", err)
	}
}

func TestClusterGraphUnmarshalRejectsDuplicateScopedIdentity(t *testing.T) {
	raw := `{"schema_version":1,"nodes":[{"name":"db","scope":"prod/a","status":"READY"},{"name":"db","scope":"prod/a","status":"READY"}],"dependencies":{"prod/a/db":[]}}`
	var cg ClusterGraph
	err := json.Unmarshal([]byte(raw), &cg)
	if err == nil {
		t.Fatal("expected duplicate identity error")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("error should identify duplicate: %v", err)
	}
}
