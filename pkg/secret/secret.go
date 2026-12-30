// Package secret centralizes sensitive-value detection, redaction, and
// redaction-safe error handling. It never performs provider or state I/O.
package secret

import (
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Marker replaces sensitive values in durable state and diagnostics.
const Marker = "[REDACTED]"

const sensitiveKeyPattern = `(?:[a-z0-9]+[_-])*(?:secret[_-]?access[_-]?key|client[_-]?secret|secret|token|password|passwd|passphrase|pwd|pass|private[_-]?key|credentials?|auth(?:[_-]?(?:token|key|secret))?|api[_-]?key|access[_-]?key(?:[_-]?id)?|session[_-]?token)(?:[_-][a-z0-9]+)*`

var (
	sensitiveKeyRegex            = regexp.MustCompile(`(?i)^` + sensitiveKeyPattern + `$`)
	secretPattern                = regexp.MustCompile(`(?i)(` + sensitiveKeyPattern + `)(\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	jsonSecretDoubleQuotePattern = regexp.MustCompile(`(?i)("\s*` + sensitiveKeyPattern + `\s*"\s*:\s*)"(?:\\.|[^"\\])*"`)
	jsonSecretSingleQuotePattern = regexp.MustCompile(`(?i)('\s*` + sensitiveKeyPattern + `\s*'\s*:\s*)'(?:\\.|[^'\\])*'`)
	awsAccessKeyPattern          = regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`)
)

// IsSensitiveKey reports whether key is a common secret-bearing env/build-arg
// key. It is a heuristic boundary, not a claim that every secret uses a
// recognizable name.
func IsSensitiveKey(key string) bool {
	return sensitiveKeyRegex.MatchString(strings.TrimSpace(key))
}

// Redactor replaces configured exact values plus common secret-shaped text.
// Configured values are matched literally, including values that do not follow
// a recognizable key/assignment format.
type Redactor struct {
	mu     sync.RWMutex
	values []string
}

// NewRedactor constructs a redactor with optional exact values.
func NewRedactor(values ...string) *Redactor {
	r := &Redactor{}
	r.Add(values...)
	return r
}

// Add registers exact sensitive values. Empty values are ignored.
func (r *Redactor) Add(values ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, value := range values {
		if value == "" {
			continue
		}
		duplicate := false
		for _, existing := range r.values {
			if existing == value {
				duplicate = true
				break
			}
		}
		if !duplicate {
			r.values = append(r.values, value)
		}
	}
}

func (r *Redactor) configuredValues() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	values := append([]string(nil), r.values...)
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	return values
}

// Values returns a copy of the configured exact values.
func (r *Redactor) Values() []string {
	return r.configuredValues()
}

// Redact removes configured exact values and common secret assignment forms
// from arbitrary text.
func (r *Redactor) Redact(text string) string {
	if text == "" {
		return text
	}
	for _, value := range r.configuredValues() {
		text = strings.ReplaceAll(text, value, Marker)
	}
	text = jsonSecretDoubleQuotePattern.ReplaceAllString(text, `$1"`+Marker+`"`)
	text = jsonSecretSingleQuotePattern.ReplaceAllString(text, `$1'`+Marker+`'`)
	text = secretPattern.ReplaceAllString(text, "$1$2"+Marker)
	return awsAccessKeyPattern.ReplaceAllString(text, Marker)
}

// RedactText applies common redaction without preconfigured exact values.
func RedactText(text string) string {
	return NewRedactor().Redact(text)
}

// RedactMap returns a copy of a string map with sensitive literals replaced.
// Valid vault references and ordinary non-sensitive values are preserved.
func RedactMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = redactMapValue(key, value)
	}
	return out
}

// RedactAnyMap returns a copy of a map with sensitive-key values redacted.
// Nested maps and slices are copied recursively.
func RedactAnyMap(values map[string]any) map[string]any {
	if values == nil {
		return nil
	}
	if PropertyNeedsCanonicalization(values) {
		canonical, err := CanonicalizeProperty(values)
		if err != nil {
			return map[string]any{}
		}
		canonicalValues, ok := canonical.(map[string]any)
		if !ok {
			return map[string]any{}
		}
		out := make(map[string]any, len(canonicalValues))
		for key, value := range canonicalValues {
			out[key] = redactCanonicalValue(key, value)
		}
		return out
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = redactAnyValue(key, value)
	}
	return out
}

func redactMapValue(key, value string) string {
	if value == "" {
		return value
	}
	if IsSensitiveKey(key) {
		if IsVaultReference(value) || value == Marker {
			return value
		}
		return Marker
	}
	return RedactText(value)
}

func redactAnyValue(key string, value any) any {
	if value == nil {
		return nil
	}
	if PropertyNeedsCanonicalization(value) {
		canonical, err := CanonicalizeProperty(value)
		if err != nil {
			return Marker
		}
		return redactCanonicalValue(key, canonical)
	}
	return redactReflectValue(key, reflect.ValueOf(value)).Interface()
}

func redactCanonicalValue(key string, value any) any {
	switch typed := value.(type) {
	case string:
		return redactMapValue(key, typed)
	case []byte:
		return Marker
	case map[string]any:
		out := make(map[string]any, len(typed))
		parentSensitive := IsSensitiveKey(key)
		for nested, item := range typed {
			child := nested
			if parentSensitive {
				child = key
			}
			out[nested] = redactCanonicalValue(child, item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactCanonicalValue(key, item)
		}
		return out
	default:
		return value
	}
}

func redactReflectValue(key string, value reflect.Value) reflect.Value {
	if !value.IsValid() {
		return value
	}
	if value.Kind() == reflect.Interface {
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		redacted := redactReflectValue(key, value.Elem())
		out := reflect.New(value.Type()).Elem()
		if redacted.IsValid() && redacted.Type().AssignableTo(value.Type()) {
			out.Set(redacted)
		} else if redacted.IsValid() && redacted.Type().AssignableTo(value.Elem().Type()) {
			out.Set(redacted)
		} else {
			out.Set(value)
		}
		return out
	}
	parentSensitive := IsSensitiveKey(key)
	childKey := func(nested string) string {
		if parentSensitive {
			return key
		}
		return nested
	}
	switch value.Kind() {
	case reflect.String:
		out := reflect.New(value.Type()).Elem()
		out.SetString(redactMapValue(key, value.String()))
		return out
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		if value.Type().Key().Kind() != reflect.String {
			out := make(map[string]any, value.Len())
			iter := value.MapRange()
			for iter.Next() {
				nestedKey := fmt.Sprint(iter.Key().Interface())
				out[nestedKey] = redactAnyValue(childKey(nestedKey), iter.Value().Interface())
			}
			return reflect.ValueOf(out)
		}
		out := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			nested := iter.Key()
			nestedKey := nested.String()
			out.SetMapIndex(nested, redactReflectValue(childKey(nestedKey), iter.Value()))
		}
		return out
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		if value.Type().Elem().Kind() == reflect.Uint8 {
			// Byte slices are opaque binary to JSON (base64). Replace them
			// rather than allowing an encoded secret to bypass redaction.
			out := reflect.New(value.Type()).Elem()
			out.SetBytes([]byte(Marker))
			return out
		}
		out := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(redactReflectValue(key, value.Index(i)))
		}
		return out
	case reflect.Array:
		out := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(redactReflectValue(key, value.Index(i)))
		}
		return out
	case reflect.Struct:
		out := reflect.New(value.Type()).Elem()
		out.Set(value)
		typeInfo := value.Type()
		for i := 0; i < value.NumField(); i++ {
			if typeInfo.Field(i).PkgPath != "" || !out.Field(i).CanSet() {
				continue
			}
			out.Field(i).Set(redactReflectValue(childKey(typeInfo.Field(i).Name), value.Field(i)))
		}
		return out
	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.New(value.Type().Elem())
		out.Elem().Set(redactReflectValue(key, value.Elem()))
		return out
	default:
		return value
	}
}

// SafeError preserves the original error for errors.Is/errors.As while
// redacting its rendered message.
type SafeError struct {
	err      error
	redactor *Redactor
}

// NewSafeError wraps err so Error is redacted but Unwrap exposes the cause.
func NewSafeError(err error, redactor *Redactor) error {
	if err == nil {
		return nil
	}
	if redactor == nil {
		redactor = NewRedactor()
	}
	return &SafeError{err: err, redactor: redactor}
}

func (e *SafeError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.redactor.Redact(e.err.Error())
}

func (e *SafeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}
