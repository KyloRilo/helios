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

type reviewSecretStruct struct {
	Password string
	Values   map[string]any
	List     []string
	hidden   string
}

type reviewNestedSecretStruct struct {
	Credential reviewSecretStruct
	Ptr        *reviewSecretStruct
}

func TestReview_StructAndNonStringKeyRedaction(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "struct", value: func(v string) any {
			return reviewSecretStruct{Password: v, Values: map[string]any{"nested": v}, List: []string{v}, hidden: "hidden"}
		}},
		{name: "pointer struct", value: func(v string) any {
			return &reviewSecretStruct{Password: v, Values: map[string]any{"nested": v}, List: []string{v}}
		}},
		{name: "struct with pointer", value: func(v string) any {
			return reviewNestedSecretStruct{Credential: reviewSecretStruct{Password: v}, Ptr: &reviewSecretStruct{Password: v}}
		}},
		{name: "int map", value: func(v string) any {
			return map[int]string{1: v}
		}},
		{name: "bool map", value: func(v string) any {
			return map[bool]string{true: v}
		}},
		{name: "any key map", value: func(v string) any {
			return map[any]any{"password": v}
		}},
		{name: "byte slice", value: func(v string) any {
			return []byte(v)
		}},
		{name: "nested byte slice", value: func(v string) any {
			return map[string]any{"payload": []byte(v)}
		}},
	}
	values := []struct {
		name string
		make func(string) string
	}{
		{name: "raw", make: func(v string) string { return v }},
		{name: "marker", make: func(string) string { return Marker }},
		{name: "malformed vault", make: func(string) string { return "vault:broken" }},
		{name: "named", make: func(string) string { return "secret.db.password" }},
	}
	for _, tc := range cases {
		for _, target := range values {
			t.Run(tc.name+"/"+target.name, func(t *testing.T) {
				out := RedactAnyMap(map[string]any{"credentials": tc.value(target.make(testSentinel))})
				data, err := json.Marshal(out)
				if err != nil {
					t.Fatalf("marshal: %v", err)
				}
				assertNoSecret(t, string(data), testSentinel)
				assertNoSecret(t, string(data), base64Of(testSentinel))
				assertNoSecret(t, string(data), "vault:broken")
				assertNoSecret(t, string(data), "secret.db.password")
				if !strings.Contains(string(data), Marker) && !strings.Contains(string(data), base64Of(Marker)) {
					t.Fatalf("expected redaction marker in %s", data)
				}
			})
		}
	}
}

func TestReview_StructAndByteRedactionPreserveOrdinaryValues(t *testing.T) {
	out := RedactAnyMap(map[string]any{
		"config": reviewSecretStruct{
			Password: "literal",
			Values:   map[string]any{"region": "local", "count": 3},
			List:     []string{"one", "two"},
		},
		"raw": []byte("plain bytes"),
	})
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{Marker, "local", "3", "one", "two", `"raw":"` + base64Of(Marker) + `"`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q in %s", want, data)
		}
	}
}

func base64Of(value string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	data := []byte(value)
	var out strings.Builder
	for i := 0; i < len(data); i += 3 {
		remaining := len(data) - i
		b0 := data[i]
		var b1, b2 byte
		if remaining > 1 {
			b1 = data[i+1]
		}
		if remaining > 2 {
			b2 = data[i+2]
		}
		out.WriteByte(alphabet[b0>>2])
		out.WriteByte(alphabet[((b0&0x03)<<4)|(b1>>4)])
		if remaining > 1 {
			out.WriteByte(alphabet[((b1&0x0f)<<2)|(b2>>6)])
		} else {
			out.WriteByte('=')
		}
		if remaining > 2 {
			out.WriteByte(alphabet[b2&0x3f])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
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
