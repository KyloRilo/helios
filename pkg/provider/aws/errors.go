package aws

import (
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go"
)

// ProviderError wraps AWS errors into actionable Helios errors.
type ProviderError struct {
	Operation    string
	ResourceType string
	ResourceName string
	AWSCode      string
	Message      string
	Cause        error
}

func (e *ProviderError) Error() string {
	if e.AWSCode != "" {
		return fmt.Sprintf("aws %s %s/%s: [%s] %s", e.Operation, e.ResourceType, e.ResourceName, e.AWSCode, e.Message)
	}
	return fmt.Sprintf("aws %s %s/%s: %s", e.Operation, e.ResourceType, e.ResourceName, e.Message)
}

func (e *ProviderError) Unwrap() error { return e.Cause }

func wrapAWSError(op, resourceType, resourceName string, err error) error {
	if err == nil {
		return nil
	}

	pe := &ProviderError{
		Operation:    op,
		ResourceType: resourceType,
		ResourceName: resourceName,
		Cause:        err,
	}

	var ae smithy.APIError
	if errors.As(err, &ae) {
		pe.AWSCode = ae.ErrorCode()
		pe.Message = ae.ErrorMessage()
		return pe
	}

	pe.Message = err.Error()
	return pe
}

func missingProperty(resourceName, property string) error {
	return fmt.Errorf("resource %q missing required property %q", resourceName, property)
}

func propertyType[T any](props map[string]any, key string) (T, bool) {
	v, ok := props[key]
	if !ok {
		var zero T
		return zero, false
	}
	typed, ok := v.(T)
	return typed, ok
}

func requiredString(props map[string]any, key, resourceName string) (string, error) {
	v, ok := propertyType[string](props, key)
	if !ok || v == "" {
		return "", missingProperty(resourceName, key)
	}
	return v, nil
}

func optionalString(props map[string]any, key string) string {
	v, _ := propertyType[string](props, key)
	return v
}

func optionalBool(props map[string]any, key string) *bool {
	v, ok := propertyType[bool](props, key)
	if !ok {
		return nil
	}
	return aws.Bool(v)
}

func optionalInt32(props map[string]any, key string) *int32 {
	switch v := props[key].(type) {
	case float64:
		i := int32(v)
		return &i
	case int:
		i := int32(v)
		return &i
	case int32:
		return &v
	default:
		return nil
	}
}

func optionalStringSlice(props map[string]any, key string) []string {
	v, ok := props[key]
	if !ok {
		return nil
	}
	switch s := v.(type) {
	case []string:
		return s
	case []any:
		result := make([]string, 0, len(s))
		for _, item := range s {
			if str, ok := item.(string); ok {
				result = append(result, str)
			}
		}
		return result
	default:
		return nil
	}
}
