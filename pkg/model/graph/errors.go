package graph

import (
	"fmt"
	"strings"
)

type CycleError struct {
	Nodes []string
}

func (e *CycleError) Error() string {
	return fmt.Sprintf("dependency cycle detected involving nodes: %v", e.Nodes)
}

type MissingDepError struct {
	Node       string
	Dependency string
}

func (e *MissingDepError) Error() string {
	return fmt.Sprintf("service %q depends on %q, which is not defined", e.Node, e.Dependency)
}

// ValidationError collects multiple validation failures.
type ValidationError struct {
	Errors []error
}

func (e *ValidationError) Error() string {
	msgs := make([]string, len(e.Errors))
	for i, err := range e.Errors {
		msgs[i] = err.Error()
	}
	return fmt.Sprintf("graph validation failed: %s", strings.Join(msgs, "; "))
}

// UnsupportedVersionError is returned when deserializing a graph with an
// unknown schema version.
type UnsupportedVersionError struct {
	Got       int
	Supported int
}

func (e *UnsupportedVersionError) Error() string {
	return fmt.Sprintf("unsupported graph schema version %d (supported: %d)", e.Got, e.Supported)
}
