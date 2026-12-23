package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

const testSentinel = "helios-test-secret-7f3a91"

func assertNoSecret(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, value := range secrets {
		if value == "" {
			continue
		}
		if strings.Contains(text, value) {
			t.Fatal("secret leaked")
		}
	}
}

func TestRedactor_RedactsConfiguredValuesAndAssignments(t *testing.T) {
	r := NewRedactor(testSentinel)

	if got := r.Redact("prefix " + testSentinel + " suffix"); strings.Contains(got, testSentinel) {
		t.Fatal("configured value was not redacted")
	}

	cases := []struct {
		input  string
		secret string
	}{
		{"password=" + testSentinel, testSentinel},
		{`{"token":"` + testSentinel + `"}`, testSentinel},
		{"AKIA1234567890ABCDEF", "AKIA1234567890ABCDEF"},
	}
	for _, tc := range cases {
		got := r.Redact(tc.input)
		assertNoSecret(t, got, tc.secret)
		if !strings.Contains(got, Marker) {
			t.Fatalf("expected marker for %q", tc.input)
		}
	}
}

func TestRedactor_AddIsSafeForConcurrentExecution(t *testing.T) {
	r := NewRedactor()
	const value = "helios-test-secret-concurrent"

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			r.Add(value)
		}()
		go func() {
			defer wg.Done()
			_ = r.Redact("prefix " + value + " suffix")
		}()
	}
	wg.Wait()
	r.Add(value)
	assertNoSecret(t, r.Redact(value), value)
}

func TestSafeError_RedactsAndUnwraps(t *testing.T) {
	cause := errors.New("cause")
	err := NewSafeError(fmt.Errorf("password=%s: %w", testSentinel, cause), NewRedactor(testSentinel))
	assertNoSecret(t, err.Error(), testSentinel)
	if !strings.Contains(err.Error(), Marker) {
		t.Fatal("expected redacted marker")
	}
	if !errors.Is(err, cause) {
		t.Fatal("safe error must preserve errors.Is")
	}

	var target *testErrorType
	typed := NewSafeError(&testErrorType{secret: testSentinel}, NewRedactor(testSentinel))
	if !errors.As(typed, &target) {
		t.Fatal("safe error must preserve errors.As")
	}
	assertNoSecret(t, typed.Error(), testSentinel)
}

type testErrorType struct {
	secret string
}

func (e *testErrorType) Error() string { return "typed failure: " + e.secret }

func TestRedactor_ValuesAndDuplicateAdds(t *testing.T) {
	r := NewRedactor(testSentinel, "", testSentinel)
	r.Add(testSentinel)
	values := r.Values()
	if len(values) != 1 || values[0] != testSentinel {
		t.Fatal("duplicate or empty values were not filtered")
	}
	values[0] = "mutated"
	if r.Values()[0] != testSentinel {
		t.Fatal("Values must return a copy")
	}
}

func TestRedactor_NilReceiverAndSafeErrorNil(t *testing.T) {
	var r *Redactor
	r.Add("ignored")
	if got := r.Redact("plain"); got != "plain" {
		t.Fatal("nil redactor should leave text unchanged")
	}
	if r.Values() != nil {
		t.Fatal("nil redactor should return nil values")
	}
	if NewSafeError(nil, nil) != nil {
		t.Fatal("nil cause should produce nil safe error")
	}
	var safe *SafeError
	if safe.Error() != "" || safe.Unwrap() != nil {
		t.Fatal("nil SafeError should be safe")
	}
}

func TestRedactAnyMap_NestedValues(t *testing.T) {
	in := map[string]any{
		"password": testSentinel,
		"normal":   "value",
		"nested": map[string]any{
			"api_token": testSentinel,
			"ordinary":  "ok",
		},
		"string_map": map[string]string{
			"client_secret": testSentinel,
			"region":        "local",
		},
		"items": []any{
			map[string]any{"token": testSentinel},
			"plain",
		},
		"refs": []string{"vault:secret/data/db#password", "plain"},
	}
	out := RedactAnyMap(in)
	if out["password"] != Marker {
		t.Fatal("top-level sensitive value not redacted")
	}
	nested := out["nested"].(map[string]any)
	if nested["api_token"] != Marker || nested["ordinary"] != "ok" {
		t.Fatal("nested map redaction incorrect")
	}
	stringMap := out["string_map"].(map[string]string)
	if stringMap["client_secret"] != Marker || stringMap["region"] != "local" {
		t.Fatal("string map redaction incorrect")
	}
	items := out["items"].([]any)
	if items[0].(map[string]any)["token"] != Marker || items[1] != "plain" {
		t.Fatal("slice redaction incorrect")
	}
	refs := out["refs"].([]string)
	if refs[0] != "vault:secret/data/db#password" || refs[1] != "plain" {
		t.Fatal("slice strings should preserve references and ordinary values")
	}
	if in["password"] != testSentinel {
		t.Fatal("input map mutated")
	}
}

func TestRedactMap_PreservesReferencesAndNonSensitiveValues(t *testing.T) {
	ref := "vault:secret/data/db#password"
	in := map[string]string{
		"APP_ENV":     "prod",
		"DB_PASSWORD": testSentinel,
		"DB_REF":      ref,
		"API_TOKEN":   ref,
	}
	out := RedactMap(in)

	if out["APP_ENV"] != "prod" {
		t.Fatal("ordinary environment value changed")
	}
	if out["DB_PASSWORD"] != Marker {
		t.Fatal("sensitive literal was not replaced with marker")
	}
	if out["DB_REF"] != ref {
		t.Fatal("reference under non-sensitive key changed")
	}
	if out["API_TOKEN"] != ref {
		t.Fatal("reference under sensitive key changed")
	}
	if in["DB_PASSWORD"] != testSentinel {
		t.Fatal("input map was mutated")
	}
}

func TestIsSensitiveKey_CommonAliases(t *testing.T) {
	sensitive := []string{
		"DB_PASS",
		"DB_PWD",
		"PRIVATE_KEY",
		"CREDENTIALS",
		"AUTH",
		"auth_token",
		"client_credentials",
	}
	for _, key := range sensitive {
		t.Run(key, func(t *testing.T) {
			if !IsSensitiveKey(key) {
				t.Fatalf("expected %q to be sensitive", key)
			}
		})
	}

	ordinary := []string{"AUTHOR", "AUTHORS", "COMPASS", "PASSWORDLESS"}
	for _, key := range ordinary {
		t.Run(key, func(t *testing.T) {
			if IsSensitiveKey(key) {
				t.Fatalf("expected %q to be ordinary", key)
			}
		})
	}
}

func TestRedactor_RedactsCommonAliasAssignments(t *testing.T) {
	for _, key := range []string{"DB_PASS", "DB_PWD", "PRIVATE_KEY", "CREDENTIALS", "AUTH"} {
		t.Run(key, func(t *testing.T) {
			text := key + "=" + testSentinel
			assertNoSecret(t, RedactText(text), testSentinel)
			if !strings.Contains(RedactText(text), Marker) {
				t.Fatalf("expected marker for %s", key)
			}
		})
	}
}

func TestRedactAnyMap_PropertyContainerShapes(t *testing.T) {
	cases := []struct {
		name  string
		value func(string) any
	}{
		{
			name: "map of string slices",
			value: func(value string) any {
				return map[string][]string{"items": {value}}
			},
		},
		{
			name: "slice of maps",
			value: func(value string) any {
				return []map[string]any{{"value": value}}
			},
		},
		{
			name: "map of string maps",
			value: func(value string) any {
				return map[string]map[string]string{"inner": {"value": value}}
			},
		},
		{
			name: "combinations through any slice",
			value: func(value string) any {
				return []any{
					map[string][]string{"items": {value}},
					[]map[string]any{{"value": value}},
					map[string]map[string]string{"inner": {"value": value}},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactAnyMap(map[string]any{"credentials": tc.value(testSentinel)})
			data, err := jsonMarshal(out)
			if err != nil {
				t.Fatalf("marshal redacted properties: %v", err)
			}
			assertNoSecret(t, string(data), testSentinel)
			if !strings.Contains(string(data), Marker) {
				t.Fatalf("expected marker in %s", data)
			}
		})
	}
}

func jsonMarshal(value any) ([]byte, error) {
	return json.Marshal(value)
}

func TestRedactAnyMap_SensitiveSlicesAndNestedMaps(t *testing.T) {
	ref := "vault:secret/data/db#password"
	in := map[string]any{
		"password": []string{testSentinel, ref, "plain"},
		"credentials": []any{
			testSentinel,
			map[string]any{"value": testSentinel, "region": "local"},
			[]any{testSentinel},
		},
		"ordinary": []string{"one", "two"},
	}

	out := RedactAnyMap(in)
	password := out["password"].([]string)
	if password[0] != Marker || password[1] != ref || password[2] != Marker {
		t.Fatalf("sensitive string slice was not redacted: %#v", password)
	}
	credentials := out["credentials"].([]any)
	if credentials[0] != Marker {
		t.Fatalf("sensitive slice value was not redacted: %#v", credentials[0])
	}
	nested := credentials[1].(map[string]any)
	if len(nested) != 2 || nested["value"] != Marker || nested["region"] != Marker {
		t.Fatalf("nested map under sensitive key was not redacted: %#v", nested)
	}
	if credentials[2].([]any)[0] != Marker {
		t.Fatalf("nested slice under sensitive key was not redacted: %#v", credentials[2])
	}
	ordinary := out["ordinary"].([]string)
	if ordinary[0] != "one" || ordinary[1] != "two" {
		t.Fatal("ordinary slice changed")
	}
	if in["password"].([]string)[0] != testSentinel {
		t.Fatal("input map mutated")
	}
}
