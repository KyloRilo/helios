package model

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/KyloRilo/helios/pkg/secret"
)

func withCanonicalRevision(ds *DesiredState) *DesiredState {
	ds.Revision = ConfigRevision(ds.ToHCluster())
	return ds
}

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
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{propertyKey: shape.value(value.make("HELIOS305-MAP-2d71f4"))},
					}},
				}
				data, err := withCanonicalRevision(ds).Marshal()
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
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{propertyKey: shape.value(placeholder)},
					}},
				}
				base, err := withCanonicalRevision(ds).Marshal()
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

func TestReview_GenericCompositePropertyShapesFailClosed(t *testing.T) {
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
	}
	values := []struct {
		name  string
		value string
		raw   bool
	}{
		{name: "raw", value: "HELIOS305-MAP-2d71f4", raw: true},
		{name: "marker", value: secret.Marker},
		{name: "malformed vault", value: "vault:broken"},
		{name: "named", value: "secret.db.password"},
	}
	for _, shape := range cases {
		for _, target := range values {
			t.Run(shape.name+"/"+target.name, func(t *testing.T) {
				propertyKey := "config"
				if target.raw {
					propertyKey = "credentials"
				}
				ds := &DesiredState{
					SchemaVersion: 2,
					ClusterName:   "prod",
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{propertyKey: shape.value(target.value)},
					}},
				}
				data, err := withCanonicalRevision(ds).Marshal()
				if target.raw {
					if err != nil {
						t.Fatalf("raw literal should be redacted, not rejected: %v", err)
					}
					if strings.Contains(string(data), target.value) {
						t.Fatalf("raw property value survived persistence: %s", data)
					}
					copy := ds.Resources[0].Clone()
					cloneJSON, err := json.Marshal(copy)
					if err != nil {
						t.Fatalf("marshal clone: %v", err)
					}
					if strings.Contains(string(cloneJSON), target.value) {
						t.Fatalf("raw value survived clone: %s", cloneJSON)
					}
					return
				}
				if err == nil {
					t.Fatalf("marshal accepted %s value in %s", target.name, shape.name)
				}
			})
		}
	}
}

type reviewPropertyStruct struct {
	Password string
	Values   map[string]any
	List     []string
	hidden   string
}

type reviewNestedPropertyStruct struct {
	Credential reviewPropertyStruct
	Ptr        *reviewPropertyStruct
}

type reviewInnerAnonymous struct {
	Value  string
	Values map[string]string
	List   []string
	Ptr    *string
}

type reviewOuterAnonymous struct {
	reviewInnerAnonymous
	Inner reviewInnerAnonymous
}

type reviewOuterUnexportedAnonymous struct {
	hiddenInnerAnonymous
	Inner hiddenInnerAnonymous
}

type reviewOuterUnexportedAnonymousPointer struct {
	*hiddenInnerAnonymous
}

type hiddenInnerAnonymous struct {
	Value  string
	Values map[string]string
	List   []string
	Ptr    *string
}

type reviewTaggedProperty struct {
	Value string `json:"password"`
}

type reviewTaggedNonSensitive struct {
	Value string `json:"region"`
}

type reviewTaggedIgnored struct {
	Value string `json:"-"`
}

type reviewJSONMarshaler struct {
	Value string
}

func (m reviewJSONMarshaler) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]any{"password": m.Value})
}

type reviewCyclicProperty struct {
	Value string
	Next  *reviewCyclicProperty
}

func reviewHiddenPropertyValue(value string) hiddenInnerAnonymous {
	pointer := value
	return hiddenInnerAnonymous{
		Value:  value,
		Values: map[string]string{"nested": value},
		List:   []string{value},
		Ptr:    &pointer,
	}
}

func reviewHiddenPropertyPointer(value string) *hiddenInnerAnonymous {
	property := reviewHiddenPropertyValue(value)
	return &property
}

func TestReview_PropertyStructsAndNonStringMapsFailClosed(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "struct", value: func(v string) any {
			return reviewPropertyStruct{Password: v, Values: map[string]any{"nested": v}, List: []string{v}, hidden: "hidden"}
		}},
		{name: "pointer to struct", value: func(v string) any {
			return &reviewPropertyStruct{Password: v, Values: map[string]any{"nested": v}, List: []string{v}}
		}},
		{name: "struct with pointer", value: func(v string) any {
			return reviewNestedPropertyStruct{Credential: reviewPropertyStruct{Password: v}, Ptr: &reviewPropertyStruct{Password: v}}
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
		{name: "nested int map", value: func(v string) any {
			return map[string]map[int]string{"nested": {1: v}}
		}},
		{name: "slice of int map", value: func(v string) any {
			return []map[int]string{{1: v}}
		}},
		{name: "array of int map", value: func(v string) any {
			return [1]map[int]string{{1: v}}
		}},
		{name: "struct with int map", value: func(v string) any {
			return struct{ Values map[int]string }{Values: map[int]string{1: v}}
		}},
		{name: "nested bool map", value: func(v string) any {
			return map[string]map[bool]string{"nested": {true: v}}
		}},
		{name: "exported anonymous struct", value: func(v string) any {
			return reviewOuterAnonymous{reviewInnerAnonymous: reviewInnerAnonymous{Value: v}}
		}},
		{name: "unexported anonymous struct", value: func(v string) any {
			return reviewOuterUnexportedAnonymous{hiddenInnerAnonymous: hiddenInnerAnonymous{Value: v}}
		}},
		{name: "unexported anonymous pointer", value: func(v string) any {
			return reviewOuterUnexportedAnonymousPointer{hiddenInnerAnonymous: &hiddenInnerAnonymous{Value: v}}
		}},
		{name: "json tag", value: func(v string) any {
			return reviewTaggedProperty{Value: v}
		}},
	}
	values := []struct {
		name  string
		value string
		raw   bool
	}{
		{name: "raw", value: "HELIOS305-MAP-2d71f4", raw: true},
		{name: "marker", value: secret.Marker},
		{name: "malformed vault", value: "vault:broken"},
		{name: "named", value: "secret.db.password"},
	}
	for _, shape := range cases {
		for _, target := range values {
			t.Run(shape.name+"/"+target.name, func(t *testing.T) {
				ds := withCanonicalRevision(&DesiredState{
					SchemaVersion: 2,
					ClusterName:   "prod",
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{"credentials": shape.value(target.value)},
					}},
				})
				data, err := ds.Marshal()
				if target.raw {
					if err != nil {
						t.Fatalf("raw literal should be redacted, not rejected: %v", err)
					}
					encoded := base64Encode(target.value)
					if strings.Contains(string(data), target.value) || strings.Contains(string(data), encoded) {
						t.Fatalf("raw/base64 property value survived persistence: %s", data)
					}
					return
				}
				if err == nil {
					t.Fatalf("marshal accepted %s value in %s: %s", target.name, shape.name, data)
				}
			})
		}
	}
}

func TestReview_NestedTypedNonStringMapsDoNotPanic(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{name: "map string to map int", value: func(v string) any {
			return map[string]map[int]string{"nested": {1: v}}
		}},
		{name: "slice of map int", value: func(v string) any {
			return []map[int]string{{1: v}}
		}},
		{name: "array of map int", value: func(v string) any {
			return [1]map[int]string{{1: v}}
		}},
		{name: "struct with map int", value: func(v string) any {
			return struct {
				Values map[int]string
			}{Values: map[int]string{1: v}}
		}},
		{name: "map string to map bool", value: func(v string) any {
			return map[string]map[bool]string{"nested": {true: v}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := func(value string) *DesiredState {
				return withCanonicalRevision(&DesiredState{
					SchemaVersion: 2,
					ClusterName:   "prod",
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{"credentials": tc.value(value)},
					}},
				})
			}
			ds := state("HELIOS305-MAP-2d71f4")
			if err := ds.Validate(); err != nil {
				t.Fatalf("validate nested typed map: %v", err)
			}
			data, err := ds.Marshal()
			if err != nil {
				t.Fatalf("marshal nested typed map: %v", err)
			}
			if strings.Contains(string(data), "HELIOS305-MAP-2d71f4") ||
				strings.Contains(string(data), base64Encode("HELIOS305-MAP-2d71f4")) {
				t.Fatalf("raw/base64 value survived nested typed map: %s", data)
			}
			firstRevision := ResourceRevisionForDesired(ds.Resources[0])
			secondRevision := ResourceRevisionForDesired(state("HELIOS305-OTHER-91ac27").Resources[0])
			if firstRevision != secondRevision {
				t.Fatalf("redacted nested typed map revisions differ: %s != %s", firstRevision, secondRevision)
			}
			redactedJSON, err := json.Marshal(ds.Resources[0].RedactedCopy())
			if err != nil {
				t.Fatalf("marshal redacted nested typed map: %v", err)
			}
			if strings.Contains(string(redactedJSON), "HELIOS305-MAP-2d71f4") ||
				!strings.Contains(string(redactedJSON), secret.Marker) {
				t.Fatalf("redacted nested typed map did not fail closed: %s", redactedJSON)
			}
			clone := ds.Resources[0].Clone()
			if reflect.TypeOf(clone.Properties["credentials"]) != reflect.TypeOf(tc.value("")) {
				t.Fatalf("clone changed nested typed map type to %T", clone.Properties["credentials"])
			}
			cloneJSON, err := json.Marshal(clone)
			if err != nil {
				t.Fatalf("marshal clone: %v", err)
			}
			if strings.Contains(string(cloneJSON), "HELIOS305-MAP-2d71f4") {
				t.Fatalf("raw value survived clone: %s", cloneJSON)
			}
		})
	}
}

func TestReview_UnexportedAnonymousStructExportedFields(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	cases := []struct {
		name  string
		value any
	}{
		{name: "exported anonymous", value: reviewOuterAnonymous{
			reviewInnerAnonymous: reviewInnerAnonymous{
				Value: sentinel, Values: map[string]string{"nested": sentinel},
				List: []string{sentinel}, Ptr: new(string),
			},
			Inner: reviewInnerAnonymous{
				Value: sentinel, Values: map[string]string{"nested": sentinel},
				List: []string{sentinel}, Ptr: new(string),
			},
		}},
		{name: "unexported anonymous", value: reviewOuterUnexportedAnonymous{
			hiddenInnerAnonymous: reviewHiddenPropertyValue(sentinel),
			Inner:                reviewHiddenPropertyValue(sentinel),
		}},
		{name: "unexported anonymous pointer", value: reviewOuterUnexportedAnonymousPointer{
			hiddenInnerAnonymous: reviewHiddenPropertyPointer(sentinel),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := func(value any) *DesiredState {
				return withCanonicalRevision(&DesiredState{
					SchemaVersion: 2,
					ClusterName:   "prod",
					Resources: []DesiredResource{{
						ID:         ResourceID{Cluster: "prod", Name: "app"},
						Provider:   "docker",
						Service:    ServiceSpec{Image: "nginx"},
						Properties: map[string]any{"credentials": value},
					}},
				})
			}
			ds := state(tc.value)
			if err := ds.Validate(); err != nil {
				t.Fatalf("validate anonymous struct: %v", err)
			}
			data, err := ds.Marshal()
			if err != nil {
				t.Fatalf("marshal anonymous struct: %v", err)
			}
			if strings.Contains(string(data), sentinel) {
				t.Fatalf("raw anonymous struct field survived persistence: %s", data)
			}
			redactedJSON, err := json.Marshal(ds.Resources[0].RedactedCopy())
			if err != nil {
				t.Fatalf("marshal redacted anonymous struct: %v", err)
			}
			if strings.Contains(string(redactedJSON), sentinel) ||
				!strings.Contains(string(redactedJSON), secret.Marker) {
				t.Fatalf("redacted anonymous struct did not fail closed: %s", redactedJSON)
			}
			firstRevision := ResourceRevisionForDesired(ds.Resources[0])
			other := reflect.New(reflect.TypeOf(tc.value)).Elem()
			other.Set(reflect.ValueOf(tc.value))
			setReviewStringFields(other, "HELIOS305-OTHER-91ac27")
			secondRevision := ResourceRevisionForDesired(state(other.Interface()).Resources[0])
			if firstRevision != secondRevision {
				t.Fatalf("redacted anonymous struct revisions differ: %s != %s", firstRevision, secondRevision)
			}
			clone := cloneAny(tc.value)
			switch original := tc.value.(type) {
			case reviewOuterAnonymous:
				cloned := clone.(reviewOuterAnonymous)
				cloned.Value = "changed"
				cloned.Inner.Value = "changed"
				cloned.Values["nested"] = "changed"
				cloned.Inner.List[0] = "changed"
				*cloned.Ptr = "changed"
				*cloned.Inner.Ptr = "changed"
				if original.Value != sentinel || original.Inner.Value != sentinel ||
					original.Values["nested"] != sentinel || original.Inner.List[0] != sentinel ||
					*original.Ptr != "" || *original.Inner.Ptr != "" {
					t.Fatal("anonymous struct clone shared exported fields with source")
				}
			case reviewOuterUnexportedAnonymous:
				cloned := clone.(reviewOuterUnexportedAnonymous)
				cloned.Value = "changed"
				cloned.Inner.Value = "changed"
				cloned.Values["nested"] = "changed"
				cloned.Inner.List[0] = "changed"
				*cloned.Ptr = "changed"
				*cloned.Inner.Ptr = "changed"
				if original.Value != sentinel || original.Inner.Value != sentinel ||
					original.Values["nested"] != sentinel || original.Inner.List[0] != sentinel ||
					*original.Ptr != sentinel || *original.Inner.Ptr != sentinel {
					t.Fatal("unexported anonymous struct clone shared exported fields with source")
				}
			case reviewOuterUnexportedAnonymousPointer:
				if original.hiddenInnerAnonymous == nil {
					t.Fatal("test source pointer was not retained")
				}
				sourceValue := original.Value
				cloned := clone.(reviewOuterUnexportedAnonymousPointer)
				if cloned.hiddenInnerAnonymous == original.hiddenInnerAnonymous {
					t.Fatal("unexported anonymous pointer clone shared pointer with source")
				}
				cloned.Value = "changed"
				cloned.Values["nested"] = "changed"
				*cloned.Ptr = "changed"
				if original.Value != sourceValue || original.Values["nested"] != sentinel ||
					*original.Ptr != sentinel {
					t.Fatal("unexported anonymous pointer clone shared exported fields with source")
				}
			}
		})
	}
}

func setReviewStringFields(value reflect.Value, replacement string) {
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return
		}
		setReviewStringFields(value.Elem(), replacement)
		return
	}
	if value.Kind() != reflect.Struct {
		return
	}
	for i := 0; i < value.NumField(); i++ {
		field := value.Field(i)
		switch field.Kind() {
		case reflect.String:
			if field.CanSet() {
				field.SetString(replacement)
			}
		case reflect.Struct, reflect.Pointer:
			setReviewStringFields(field, replacement)
		}
	}
}

func TestReview_NonStringMapCloneIsolation(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	intMap := map[int]string{1: sentinel}
	intClone := cloneAny(intMap).(map[int]string)
	intClone[1] = "changed"
	if intMap[1] != sentinel {
		t.Fatal("int-key map clone shared backing storage")
	}
	anyMap := map[any]any{"password": []string{sentinel}}
	anyClone := cloneAny(anyMap).(map[any]any)
	anyClone["password"].([]string)[0] = "changed"
	if anyMap["password"].([]string)[0] != sentinel {
		t.Fatal("any-key map clone shared nested slice")
	}

	nested := map[string]map[int][]string{"nested": {1: {sentinel}}}
	nestedClone := cloneAny(nested).(map[string]map[int][]string)
	nestedClone["nested"][1][0] = "changed"
	if nested["nested"][1][0] != sentinel {
		t.Fatal("nested typed map clone shared backing storage")
	}
}

func TestReview_PropertyStructAndByteCloneIsolation(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	original := &reviewNestedPropertyStruct{
		Credential: reviewPropertyStruct{
			Password: sentinel,
			Values:   map[string]any{"nested": sentinel},
			List:     []string{sentinel},
		},
		Ptr: &reviewPropertyStruct{
			Password: sentinel,
			Values:   map[string]any{"nested": sentinel},
			List:     []string{sentinel},
		},
	}
	clone := cloneAny(original).(*reviewNestedPropertyStruct)
	clone.Credential.Password = "changed"
	clone.Credential.Values["nested"] = "changed"
	clone.Credential.List[0] = "changed"
	clone.Ptr.Password = "changed"
	clone.Ptr.Values["nested"] = "changed"
	clone.Ptr.List[0] = "changed"
	if original.Credential.Password != sentinel || original.Credential.Values["nested"] != sentinel || original.Credential.List[0] != sentinel {
		t.Fatal("struct clone shared nested fields with source")
	}
	if original.Ptr.Password != sentinel || original.Ptr.Values["nested"] != sentinel || original.Ptr.List[0] != sentinel {
		t.Fatal("pointer-to-struct clone shared nested fields with source")
	}

	originalBytes := []byte(sentinel)
	clonedBytes := cloneAny(originalBytes).([]byte)
	clonedBytes[0] = 'X'
	if string(originalBytes) != sentinel {
		t.Fatal("byte slice clone shared backing array")
	}
}

func TestReview_PropertyByteSliceValidationFailsClosed(t *testing.T) {
	for _, value := range []string{secret.Marker, "vault:broken", "secret.db.password"} {
		ds := withCanonicalRevision(&DesiredState{
			SchemaVersion: 2,
			ClusterName:   "prod",
			Resources: []DesiredResource{{
				ID:         ResourceID{Cluster: "prod", Name: "app"},
				Provider:   "docker",
				Service:    ServiceSpec{Image: "nginx"},
				Properties: map[string]any{"credentials": []byte(value)},
			}},
		})
		if _, err := ds.Marshal(); err == nil {
			t.Fatalf("marshal accepted []byte value %q", value)
		}
	}
}

func TestReview_PropertyByteSliceBase64CannotPersist(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	ds := withCanonicalRevision(&DesiredState{
		SchemaVersion: 2,
		ClusterName:   "prod",
		Resources: []DesiredResource{{
			ID:       ResourceID{Cluster: "prod", Name: "app"},
			Provider: "docker",
			Service:  ServiceSpec{Image: "nginx"},
			Properties: map[string]any{
				"credentials": []byte(sentinel),
				"nested":      map[string]any{"payload": []byte(sentinel)},
			},
		}},
	})
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal byte properties: %v", err)
	}
	if strings.Contains(string(data), base64Encode(sentinel)) {
		t.Fatalf("base64 byte property survived persistence: %s", data)
	}
}

func reviewPropertyState(properties map[string]any) *DesiredState {
	return withCanonicalRevision(&DesiredState{
		SchemaVersion: 2,
		ClusterName:   "prod",
		Resources: []DesiredResource{{
			ID:         ResourceID{Cluster: "prod", Name: "app"},
			Provider:   "docker",
			Service:    ServiceSpec{Image: "nginx"},
			Properties: properties,
		}},
	})
}

func TestReview_PropertyJSONShapesFailClosed(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	t.Run("sensitive json tag", func(t *testing.T) {
		data, err := reviewPropertyState(map[string]any{
			"config": reviewTaggedProperty{Value: sentinel},
		}).Marshal()
		if err != nil {
			t.Fatalf("marshal tagged property: %v", err)
		}
		if strings.Contains(string(data), sentinel) || !strings.Contains(string(data), secret.Marker) {
			t.Fatalf("json-tag sensitive field did not fail closed: %s", data)
		}
	})
	t.Run("ordinary json tag", func(t *testing.T) {
		data, err := reviewPropertyState(map[string]any{
			"config": reviewTaggedNonSensitive{Value: sentinel},
		}).Marshal()
		if err != nil {
			t.Fatalf("marshal ordinary tagged property: %v", err)
		}
		if !strings.Contains(string(data), sentinel) {
			t.Fatalf("ordinary json-tag field was over-redacted: %s", data)
		}
	})
	t.Run("ignored json field", func(t *testing.T) {
		data, err := reviewPropertyState(map[string]any{
			"config": reviewTaggedIgnored{Value: sentinel},
		}).Marshal()
		if err != nil {
			t.Fatalf("marshal ignored tagged property: %v", err)
		}
		if strings.Contains(string(data), sentinel) {
			t.Fatalf("json-ignored field survived persistence: %s", data)
		}
	})
	t.Run("custom json marshaler", func(t *testing.T) {
		data, err := reviewPropertyState(map[string]any{
			"config": reviewJSONMarshaler{Value: sentinel},
		}).Marshal()
		if err != nil {
			t.Fatalf("marshal custom marshaler property: %v", err)
		}
		if strings.Contains(string(data), sentinel) || !strings.Contains(string(data), secret.Marker) {
			t.Fatalf("custom marshaler did not use canonical JSON for redaction: %s", data)
		}
	})
}

func TestReview_PropertyUnsupportedAndCyclicValuesFailClosed(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	cyclic := &reviewCyclicProperty{Value: sentinel}
	cyclic.Next = cyclic
	cases := []struct {
		name  string
		value any
	}{
		{name: "unsupported map key", value: map[float64]string{1.5: sentinel}},
		{name: "nil interface map key", value: map[any]any{nil: sentinel}},
		{name: "function", value: func() {}},
		{name: "channel", value: make(chan string)},
		{name: "cyclic struct", value: cyclic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := reviewPropertyState(map[string]any{"credentials": tc.value})
			if err := ds.Validate(); err == nil {
				t.Fatalf("validate accepted %s", tc.name)
			}
			if _, err := ds.Marshal(); err == nil {
				t.Fatalf("marshal accepted %s", tc.name)
			}
			_ = ResourceRevisionForDesired(ds.Resources[0])
			redacted := secret.RedactAnyMap(map[string]any{"credentials": tc.value})
			data, err := json.Marshal(redacted)
			if err != nil {
				t.Fatalf("marshal redacted %s: %v", tc.name, err)
			}
			if strings.Contains(string(data), sentinel) {
				t.Fatalf("redacted %s leaked raw value: %s", tc.name, data)
			}
		})
	}
}

func TestReview_PropertyByteArrayAndRuneRedaction(t *testing.T) {
	const sentinel = "HELIOS305-MAP-2d71f4"
	var array [16]byte
	copy(array[:], sentinel)
	rawArray := string(array[:])
	ds := reviewPropertyState(map[string]any{
		"credentials": array,
		"runes":       []rune(sentinel),
	})
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal byte array and runes: %v", err)
	}
	for _, secret := range []string{rawArray, base64Encode(rawArray), sentinel, base64Encode(sentinel)} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("binary/rune property leaked raw or base64 value: %s", data)
		}
	}
	if !strings.Contains(string(data), secret.Marker) {
		t.Fatalf("byte array was not redacted: %s", data)
	}
}

func base64Encode(value string) string {
	return jsonBase64(value)
}

func jsonBase64(value string) string {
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

func TestReview_GenericCompositePropertyNilValuesArePreserved(t *testing.T) {
	if got := cloneAny(nil); got != nil {
		t.Fatalf("cloneAny(nil) = %#v", got)
	}
	ds := withCanonicalRevision(&DesiredState{
		SchemaVersion: 2,
		ClusterName:   "prod",
		Resources: []DesiredResource{{
			ID:       ResourceID{Cluster: "prod", Name: "app"},
			Provider: "docker",
			Service:  ServiceSpec{Image: "nginx"},
			Properties: map[string]any{
				"credentials": map[string][]map[string]any{"items": nil},
				"nil_value":   nil,
			},
		}},
	})
	data, err := ds.Marshal()
	if err != nil {
		t.Fatalf("marshal nil property values: %v", err)
	}
	if !strings.Contains(string(data), `"nil_value":null`) {
		t.Fatalf("nil property value was not preserved: %s", data)
	}
}

func TestReview_GenericCompositePropertyCloneIsIsolated(t *testing.T) {
	shapes := []struct {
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
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			const sentinel = "HELIOS305-MAP-2d71f4"
			original := shape.value(sentinel)
			clone := cloneAny(original)
			switch c := clone.(type) {
			case map[string]any:
				mutateAnyValue(c, "changed")
			case []map[string]any:
				for _, item := range c {
					mutateAnyValue(item, "changed")
				}
			case map[string][]map[string]any:
				for _, items := range c {
					for _, item := range items {
						mutateAnyValue(item, "changed")
					}
				}
			case map[string]map[string][]string:
				for _, items := range c {
					for key := range items {
						items[key][0] = "changed"
					}
				}
			case []map[string][]any:
				for _, items := range c {
					for key, values := range items {
						if len(values) > 0 {
							items[key][0] = "changed"
						}
					}
				}
			default:
				t.Fatalf("unexpected clone type %T", clone)
			}
			originalJSON, err := json.Marshal(original)
			if err != nil {
				t.Fatalf("marshal original: %v", err)
			}
			if !strings.Contains(string(originalJSON), sentinel) {
				t.Fatalf("clone mutation changed source: %s", originalJSON)
			}
		})
	}
}

func mutateAnyValue(values map[string]any, replacement string) {
	for key, value := range values {
		switch typed := value.(type) {
		case string:
			values[key] = replacement
		case []any:
			for i, item := range typed {
				if _, ok := item.(string); ok {
					typed[i] = replacement
				}
			}
		case map[string]any:
			mutateAnyValue(typed, replacement)
		case []map[string]any:
			for _, item := range typed {
				mutateAnyValue(item, replacement)
			}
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

func TestReview_BuildOnlyServiceRefsWithoutBuildUseSchemaTwo(t *testing.T) {
	cluster := HCluster{
		Name: "prod",
		Secrets: []SecretDeclaration{{
			Name: "db", Namespace: "apps", Fields: []string{"token"},
			Ref:        SecretRef{Namespace: "apps", Name: "db", Field: "token"},
			References: []SecretRef{{Namespace: "apps", Name: "db", Field: "token"}},
		}},
		Services: []HService{{
			Name:               "api",
			Image:              "nginx",
			SecretBuildArgRefs: map[string]SecretRef{"PUBLIC_BUILD": {Namespace: "apps", Name: "db", Field: "token"}},
		}},
	}
	snapshot := NewLeaderConfigSnapshot(cluster)
	if snapshot.SchemaVersion != 2 {
		t.Fatalf("schema = %d, want 2", snapshot.SchemaVersion)
	}
	data, err := snapshot.Marshal()
	if err != nil {
		t.Fatalf("marshal schema-2 build-only service refs: %v", err)
	}
	restored, err := UnmarshalLeaderConfigSnapshot(data)
	if err != nil {
		t.Fatalf("unmarshal schema-2 build-only service refs: %v", err)
	}
	if restored.SchemaVersion != 2 {
		t.Fatalf("restored schema = %d", restored.SchemaVersion)
	}
	if restored.Cluster.Services[0].SecretBuildArgRefs["PUBLIC_BUILD"].Name != "db" {
		t.Fatal("schema-2 round trip lost build refs")
	}

	for _, version := range []int{0, 1} {
		snapshot.SchemaVersion = version
		raw, err := json.Marshal(map[string]any{
			"schema_version": version,
			"cluster":        snapshot.Cluster,
			"cluster_id":     snapshot.ClusterID,
			"revision":       snapshot.Revision,
			"recorded_at":    snapshot.RecordedAt,
			"secrets":        snapshot.Secrets,
			"secret_refs":    snapshot.SecretRefs,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := UnmarshalLeaderConfigSnapshot(raw); err == nil {
			t.Fatalf("unmarshal accepted build-only named refs in schema %d", version)
		}
	}
	snapshot.SchemaVersion = 1
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("marshal accepted build-only named refs in schema 1")
	}
}

func TestReview_Schema2NonCanonicalRevisionRejected(t *testing.T) {
	cluster := helios305NamedCluster()
	desired := NewDesiredState(cluster)
	desired.Revision = "rev-review"
	if err := desired.Validate(); err == nil {
		t.Fatal("Validate accepted schema-2 desired state with non-canonical revision")
	}
	if _, err := desired.Marshal(); err == nil {
		t.Fatal("Marshal accepted schema-2 desired state with non-canonical revision")
	}

	snapshot := NewLeaderConfigSnapshot(cluster)
	snapshot.Revision = "rev-review"
	if err := snapshot.Validate("prod"); err == nil {
		t.Fatal("Validate accepted schema-2 leader snapshot with non-canonical revision")
	}
	if _, err := snapshot.Marshal(); err == nil {
		t.Fatal("Marshal accepted schema-2 leader snapshot with non-canonical revision")
	}

	data, err := NewLeaderConfigSnapshot(cluster).Marshal()
	if err != nil {
		t.Fatalf("marshal valid snapshot: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	raw["revision"] = "rev-review"
	tampered, _ := json.Marshal(raw)
	if _, err := UnmarshalLeaderConfigSnapshot(tampered); err == nil {
		t.Fatal("UnmarshalLeaderConfigSnapshot accepted non-canonical revision")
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
