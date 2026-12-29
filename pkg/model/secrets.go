package model

import (
	"fmt"
	"sort"
	"strings"

	"github.com/KyloRilo/helios/pkg/model/eval"
	"github.com/KyloRilo/helios/pkg/secret"
)

// SecretRef is the model-facing alias of the evaluator-owned structured
// reference. It is never parsed from ordinary strings.
type SecretRef = eval.SecretRef

// SecretDeclaration is declaration metadata without value material. Desired
// state persists it so revision identity can be reconstructed; HCluster still
// keeps it out of its own JSON surface.
type SecretDeclaration = eval.SecretDeclaration

// ServiceSecretRefs records structured references converted at allowed sinks.
type ServiceSecretRefs = eval.ServiceSecretRefs

// SecretWarning is a non-fatal source-located transition warning.
type SecretWarning = eval.Warning

func validateSecretDeclarations(clusterName string, declarations []SecretDeclaration, refs map[string]ServiceSecretRefs) error {
	seen := map[string]bool{}
	validRefs := map[string]bool{}
	for _, decl := range declarations {
		if !eval.ValidateSecretName(decl.Name) {
			return fmt.Errorf("invalid secret name %q", decl.Name)
		}
		if !eval.ValidateSecretName(decl.Namespace) {
			return fmt.Errorf("invalid namespace for secret %q", decl.Name)
		}
		if decl.Key != "" {
			if seen[decl.Key] {
				return fmt.Errorf("duplicate secret instance %q", decl.Key)
			}
			seen[decl.Key] = true
		}
		if len(decl.Fields) == 0 {
			return fmt.Errorf("secret %q requires at least one field", decl.Name)
		}
		fieldSet := map[string]bool{}
		for _, field := range decl.Fields {
			if !eval.ValidateSecretField(field) {
				return fmt.Errorf("invalid field for secret %q", decl.Name)
			}
			if fieldSet[field] {
				return fmt.Errorf("duplicate field for secret %q", decl.Name)
			}
			fieldSet[field] = true
			ref := decl.Ref
			ref.Field = field
			validRefs[secretRefKey(ref)] = true
		}
	}
	for _, serviceRefs := range refs {
		for _, ref := range serviceRefs.Environment {
			if !validRefs[secretRefKey(ref)] {
				return fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
			}
		}
		for _, ref := range serviceRefs.BuildArgs {
			if !validRefs[secretRefKey(ref)] {
				return fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
			}
		}
	}
	return nil
}

func secretRefKey(ref SecretRef) string {
	return ref.Namespace + "/" + ref.Name + "/" + ref.Instance + "/" + ref.Field
}

func redactMapWithRefs(values map[string]string, refs map[string]SecretRef) map[string]string {
	if values == nil {
		return nil
	}
	out := secret.RedactMap(values)
	for key, ref := range refs {
		value, ok := values[key]
		if !ok {
			continue
		}
		if ref.ReferenceName() == value {
			out[key] = value
		}
	}
	return out
}

func validateInlineSecretOwnership(clusterName string, declarations []SecretDeclaration, inline []eval.InlineReference) error {
	named := map[string]bool{}
	for _, decl := range declarations {
		path := canonicalBackendPath(clusterName, decl.Namespace, decl.Name)
		named[path] = true
	}
	for _, ref := range inline {
		if named[canonicalInlineBackendPath(ref.Path)] {
			return fmt.Errorf("ambiguous_secret_ownership")
		}
	}
	return nil
}

// canonicalInlineBackendPath strips a KV-v2 mount/data prefix only when it
// precedes the Helios canonical path. A data segment that is actually the
// declared namespace (for example helios/default/<id>/data/db) is preserved.
func canonicalInlineBackendPath(path string) string {
	path = normalizeVaultPath(path)
	const root = "helios/default/"
	const separator = "/data/" + root
	if strings.HasPrefix(path, root) {
		return path
	}
	idx := strings.Index(path, separator)
	if idx <= 0 {
		return path
	}
	mount := path[:idx]
	if strings.Contains(mount, "/") {
		return path
	}
	return root + path[idx+len(separator):]
}

func canonicalBackendPath(clusterName, namespace, name string) string {
	cluster := clusterName
	if cluster == "" {
		cluster = "default"
	}
	return "helios/default/" + ClusterID(cluster) + "/" + namespace + "/" + name
}

func normalizeVaultPath(path string) string {
	path = strings.Trim(path, "/")
	parts := strings.Split(path, "/")
	out := parts[:0]
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return strings.Join(out, "/")
}

func normalizeReferencesForDeclarations(declarations []SecretDeclaration) []SecretDeclaration {
	out := make([]SecretDeclaration, len(declarations))
	for i, decl := range declarations {
		out[i] = decl
		out[i].Fields = append([]string(nil), decl.Fields...)
		sort.Strings(out[i].Fields)
		out[i].References = append([]SecretRef(nil), decl.References...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Instance < out[j].Instance
	})
	return out
}

func legacyRefToSecretReference(value string) (SecretRef, bool) {
	if !secret.IsVaultReference(value) {
		return SecretRef{}, false
	}
	ref, err := secret.ParseVaultReference(value)
	if err != nil {
		return SecretRef{}, false
	}
	_ = ref
	return SecretRef{}, false
}
