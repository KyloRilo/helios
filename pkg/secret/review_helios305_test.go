package secret

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReview_RedactAnyMapHandlesAdditionalContainerShapes(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "slice of string maps", value: func(v string) any {
			return []map[string]string{{"password": v}}
		}},
		{name: "slice of string slices", value: func(v string) any {
			return []map[string][]string{{"password": {v}}}
		}},
		{name: "slice of string-map maps", value: func(v string) any {
			return []map[string]map[string]string{{"password": {"nested": v}}}
		}},
		{name: "slice of map slices", value: func(v string) any {
			return map[string][]map[string]string{"items": {{"password": v}}}
		}},
		{name: "slice of string slices at sensitive key", value: func(v string) any {
			return [][]string{{v}}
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
			var decoded map[string]any
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			round, err := json.Marshal(RedactAnyMap(decoded))
			if err != nil {
				t.Fatalf("marshal round trip: %v", err)
			}
			assertNoSecret(t, string(round), testSentinel)
		})
	}
}
