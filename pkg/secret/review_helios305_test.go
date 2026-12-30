package secret

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReview_GenericCompositeRedaction(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "map of slices of maps", value: func(v string) any {
			return map[string][]map[string]any{"items": {{"password": v}}}
		}},
		{name: "map of maps of string slices", value: func(v string) any {
			return map[string]map[string][]string{"items": {"password": {v}}}
		}},
		{name: "slice of maps of slices", value: func(v string) any {
			return []map[string][]any{{"password": {v}}}
		}},
		{name: "map of maps of map slices", value: func(v string) any {
			return map[string]map[string][]map[string]string{"items": {"nested": {{"password": v}}}}
		}},
		{name: "slice of maps of maps of any slices", value: func(v string) any {
			return []map[string]map[string][]any{{"items": {"password": {v}}}}
		}},
		{name: "deep mixed", value: func(v string) any {
			return map[string][]map[string][]map[string][]map[string]string{
				"a": {{"b": {{"c": {{"password": v}}}}}},
			}
		}},
		{name: "non-sensitive key ordinary values preserved", value: func(v string) any {
			return map[string]any{"config": map[string][]map[string]string{"items": {{"region": "local", "token": v}}}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactAnyMap(map[string]any{"credentials": tc.value(testSentinel)})
			data, err := json.Marshal(out)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			assertNoSecret(t, string(data), testSentinel)
			if !strings.Contains(string(data), Marker) {
				t.Fatalf("expected redaction marker in %s", data)
			}
			var decoded any
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			round, err := json.Marshal(RedactAnyMap(map[string]any{"credentials": decoded}))
			if err != nil {
				t.Fatalf("marshal round trip: %v", err)
			}
			assertNoSecret(t, string(round), testSentinel)
		})
	}
}

func TestReview_GenericRedactionPreservesNilValues(t *testing.T) {
	out := RedactAnyMap(map[string]any{
		"credentials": map[string][]map[string]any{"items": nil},
		"nil_value":   nil,
	})
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal nil property values: %v", err)
	}
	if !strings.Contains(string(data), `"nil_value":null`) {
		t.Fatalf("nil property value was not preserved: %s", data)
	}
}

func TestReview_GenericRedactionPreservesOrdinaryValues(t *testing.T) {
	out := RedactAnyMap(map[string]any{
		"config": map[string][]map[string]any{
			"items": {{"region": "local", "count": 3, "enabled": true}},
		},
	})
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"local", "3", "true"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("ordinary value %q changed: %s", want, data)
		}
	}
}
