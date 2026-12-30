package secret

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

const maxPropertyDepth = 100

// PropertyNeedsCanonicalization reports whether value contains a shape that
// must be normalized to a JSON-shaped value before validation/redaction.
func PropertyNeedsCanonicalization(value any) bool {
	return propertyNeedsCanonicalization(reflect.ValueOf(value), 0)
}

func propertyNeedsCanonicalization(value reflect.Value, depth int) bool {
	if !value.IsValid() {
		return false
	}
	if depth > maxPropertyDepth {
		return true
	}
	if value.CanInterface() {
		if _, ok := value.Interface().(json.Marshaler); ok {
			return true
		}
		if value.CanAddr() {
			if _, ok := value.Addr().Interface().(json.Marshaler); ok {
				return true
			}
		}
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return false
		}
		return propertyNeedsCanonicalization(value.Elem(), depth+1)
	case reflect.Map:
		if value.IsNil() {
			return false
		}
		if value.Type().Key().Kind() != reflect.String {
			return true
		}
		iter := value.MapRange()
		for iter.Next() {
			if propertyNeedsCanonicalization(iter.Value(), depth+1) {
				return true
			}
		}
	case reflect.Struct:
		return true
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return false
		}
		for i := 0; i < value.Len(); i++ {
			if propertyNeedsCanonicalization(value.Index(i), depth+1) {
				return true
			}
		}
	case reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return true
		}
		for i := 0; i < value.Len(); i++ {
			if propertyNeedsCanonicalization(value.Index(i), depth+1) {
				return true
			}
		}
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.String:
		return false
	default:
		return true
	}
	return false
}

// CanonicalizeProperty converts value to the JSON-shaped representation used
// for validation and redaction: string-keyed maps, slices, byte slices, and
// primitive values. Byte slices are preserved so their base64 JSON encoding
// cannot smuggle secrets past redaction.
func CanonicalizeProperty(value any) (any, error) {
	return canonicalizeProperty(reflect.ValueOf(value), 0)
}

func canonicalizeProperty(value reflect.Value, depth int) (any, error) {
	if !value.IsValid() {
		return nil, nil
	}
	if depth > maxPropertyDepth {
		return nil, fmt.Errorf("property exceeds maximum nesting depth")
	}
	if (value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer) && value.IsNil() {
		return nil, nil
	}
	if value.CanInterface() {
		if marshaler, ok := value.Interface().(json.Marshaler); ok {
			return canonicalizeJSONMarshaler(marshaler)
		}
		if value.CanAddr() {
			if marshaler, ok := value.Addr().Interface().(json.Marshaler); ok {
				return canonicalizeJSONMarshaler(marshaler)
			}
		}
	}
	if value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer {
		return canonicalizeProperty(value.Elem(), depth+1)
	}

	switch value.Kind() {
	case reflect.Bool:
		return value.Bool(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return value.Int(), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return value.Uint(), nil
	case reflect.Float32, reflect.Float64:
		return value.Float(), nil
	case reflect.String:
		return value.String(), nil
	case reflect.Slice:
		if value.IsNil() {
			return nil, nil
		}
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return append([]byte(nil), value.Bytes()...), nil
		}
		out := make([]any, value.Len())
		for i := 0; i < value.Len(); i++ {
			item, err := canonicalizeProperty(value.Index(i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = item
		}
		return out, nil
	case reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			out := make([]byte, value.Len())
			for i := 0; i < value.Len(); i++ {
				out[i] = byte(value.Index(i).Uint())
			}
			return out, nil
		}
		out := make([]any, value.Len())
		for i := 0; i < value.Len(); i++ {
			item, err := canonicalizeProperty(value.Index(i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = item
		}
		return out, nil
	case reflect.Map:
		if value.IsNil() {
			return nil, nil
		}
		out := make(map[string]any, value.Len())
		iter := value.MapRange()
		for iter.Next() {
			key, err := canonicalPropertyKey(iter.Key())
			if err != nil {
				return nil, err
			}
			item, err := canonicalizeProperty(iter.Value(), depth+1)
			if err != nil {
				return nil, err
			}
			out[key] = item
		}
		return out, nil
	case reflect.Struct:
		return canonicalizeStruct(value, depth+1)
	default:
		return nil, fmt.Errorf("unsupported property type %s", value.Type())
	}
}

func canonicalizeJSONMarshaler(marshaler json.Marshaler) (any, error) {
	data, err := json.Marshal(marshaler)
	if err != nil {
		return nil, fmt.Errorf("marshal property type %T: %w", marshaler, err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode property type %T: %w", marshaler, err)
	}
	return out, nil
}

func canonicalizeStruct(value reflect.Value, depth int) (map[string]any, error) {
	if depth > maxPropertyDepth {
		return nil, fmt.Errorf("property exceeds maximum nesting depth")
	}
	out := make(map[string]any)
	typeInfo := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := typeInfo.Field(i)
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		tagName := strings.Split(tag, ",")[0]
		fieldValue := value.Field(i)

		if field.Anonymous {
			fieldType := field.Type
			if fieldType.Kind() == reflect.Pointer {
				if fieldValue.IsNil() {
					continue
				}
				fieldType = fieldType.Elem()
				fieldValue = fieldValue.Elem()
			}
			if fieldType.Kind() == reflect.Struct {
				child, err := canonicalizeStruct(fieldValue, depth+1)
				if err != nil {
					return nil, err
				}
				if tagName != "" {
					out[tagName] = child
					continue
				}
				for key, item := range child {
					out[key] = item
				}
				continue
			}
		}

		if field.PkgPath != "" {
			continue
		}
		name := tagName
		if name == "" {
			name = field.Name
		}
		item, err := canonicalizeProperty(fieldValue, depth+1)
		if err != nil {
			return nil, err
		}
		out[name] = item
	}
	return out, nil
}

func canonicalPropertyKey(key reflect.Value) (string, error) {
	if key.Kind() == reflect.Interface {
		if key.IsNil() {
			return "", fmt.Errorf("unsupported nil map key")
		}
		key = key.Elem()
	}
	switch key.Kind() {
	case reflect.String:
		return key.String(), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprintf("%d", key.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return fmt.Sprintf("%d", key.Uint()), nil
	case reflect.Bool:
		return fmt.Sprintf("%t", key.Bool()), nil
	default:
		return "", fmt.Errorf("unsupported map key type %s", key.Type())
	}
}
