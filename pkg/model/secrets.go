package model

import (
	"fmt"
	"sort"
	"strconv"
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

func validateSecretRef(ref SecretRef) error {
	if !eval.ValidateSecretName(ref.Name) {
		return fmt.Errorf("invalid secret reference name %q", ref.Name)
	}
	if !eval.ValidateSecretName(ref.Namespace) {
		return fmt.Errorf("invalid secret reference namespace %q", ref.Namespace)
	}
	if !eval.ValidateSecretField(ref.Field) {
		return fmt.Errorf("invalid secret reference field %q", ref.Field)
	}
	if ref.Instance == "" {
		if ref.InstanceIsIndex {
			return fmt.Errorf("secret reference %q has an index marker without an instance", ref.ReferenceName())
		}
		return nil
	}
	if ref.InstanceIsIndex {
		n, err := strconv.Atoi(ref.Instance)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid secret reference index %q", ref.Instance)
		}
		return nil
	}
	if !eval.ValidateSecretName(ref.Instance) {
		return fmt.Errorf("invalid secret reference instance %q", ref.Instance)
	}
	return nil
}

func validateSecretDeclarations(clusterName string, declarations []SecretDeclaration, refs map[string]ServiceSecretRefs) error {
	validRefs := map[string]bool{}
	seen := map[string]bool{}
	for _, decl := range declarations {
		if err := validateSecretDeclaration(decl); err != nil {
			return err
		}
		for _, field := range decl.Fields {
			ref := decl.Ref
			ref.Field = field
			validRefs[secretRefKey(ref)] = true
		}
		if decl.Key != "" {
			if seen[decl.Key] {
				return fmt.Errorf("duplicate secret instance %q", decl.Key)
			}
			seen[decl.Key] = true
		}
	}
	for _, serviceRefs := range refs {
		for _, ref := range serviceRefs.Environment {
			if err := validateSecretRef(ref); err != nil {
				return err
			}
			if !validRefs[secretRefKey(ref)] {
				return fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
			}
		}
		for _, ref := range serviceRefs.BuildArgs {
			if err := validateSecretRef(ref); err != nil {
				return err
			}
			if !validRefs[secretRefKey(ref)] {
				return fmt.Errorf("unknown secret reference %q", ref.ReferenceName())
			}
		}
	}
	_ = clusterName
	return nil
}

func validateSecretDeclaration(decl SecretDeclaration) error {
	if !eval.ValidateSecretName(decl.Name) {
		return fmt.Errorf("invalid secret name %q", decl.Name)
	}
	if !eval.ValidateSecretName(decl.Namespace) {
		return fmt.Errorf("invalid namespace for secret %q", decl.Name)
	}
	if len(decl.Fields) == 0 {
		return fmt.Errorf("secret %q requires at least one field", decl.Name)
	}

	ref := decl.Ref
	if ref.Name == "" {
		ref.Name = decl.Name
	}
	if ref.Namespace == "" {
		ref.Namespace = decl.Namespace
	}
	if err := validateSecretRef(ref); err != nil {
		return fmt.Errorf("secret %q: %w", decl.Name, err)
	}
	if ref.Namespace != decl.Namespace {
		return fmt.Errorf("secret %q declaration namespace does not match its reference", decl.Name)
	}

	if decl.Instance == "" {
		if ref.Instance != "" {
			return fmt.Errorf("secret %q has an unexpected instance", decl.Name)
		}
		if decl.Name != ref.Name {
			return fmt.Errorf("secret %q logical name does not match its block name", decl.Name)
		}
		if decl.Key != "" && decl.Key != decl.Name {
			return fmt.Errorf("secret %q key does not match its logical name", decl.Name)
		}
	} else {
		if ref.Instance != decl.Instance {
			return fmt.Errorf("secret %q instance does not match its reference", decl.Name)
		}
		if decl.Key != "" && decl.Key != decl.Name {
			return fmt.Errorf("secret %q key does not match its logical name", decl.Name)
		}
		expectedName := ref.Name + "-" + decl.Instance
		if decl.Name != expectedName {
			return fmt.Errorf("secret %q logical name does not match its expanded instance", decl.Name)
		}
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
	}

	if len(decl.References) > 0 {
		if len(decl.References) != len(decl.Fields) {
			return fmt.Errorf("secret %q reference set does not match its fields", decl.Name)
		}
		seenRefs := map[string]bool{}
		for _, candidate := range decl.References {
			if candidate.Namespace != ref.Namespace || candidate.Name != ref.Name ||
				candidate.Instance != ref.Instance || candidate.InstanceIsIndex != ref.InstanceIsIndex {
				return fmt.Errorf("secret %q contains an incoherent reference", decl.Name)
			}
			if !fieldSet[candidate.Field] {
				return fmt.Errorf("secret %q contains a reference to an undeclared field", decl.Name)
			}
			key := secretRefKey(candidate)
			if seenRefs[key] {
				return fmt.Errorf("secret %q contains duplicate references", decl.Name)
			}
			seenRefs[key] = true
		}
	}
	return nil
}

func validateClusterSecretPersistence(cluster HCluster, legacy bool) error {
	if err := validateSecretDeclarations(cluster.Name, cluster.Secrets, cluster.SecretRefs); err != nil {
		return err
	}
	validRefs := validRefsForDeclarations(cluster.Secrets)
	services := make(map[string]HService, len(cluster.Services))
	for _, svc := range cluster.Services {
		services[svc.Name] = svc
		if err := validateServiceSecretPersistence(svc, validRefs, legacy); err != nil {
			return err
		}
	}
	for name, aggregate := range cluster.SecretRefs {
		svc, ok := services[name]
		if !ok {
			return fmt.Errorf("secret references name unknown service %q", name)
		}
		buildRefs := svc.SecretBuildArgRefs
		if svc.Build != nil {
			buildRefs = svc.Build.SecretBuildArgRefs
		}
		if !secretRefMapEqual(aggregate.Environment, svc.SecretEnvRefs) || !secretRefMapEqual(aggregate.BuildArgs, buildRefs) {
			return fmt.Errorf("service %q aggregate secret references do not match its bindings", name)
		}
	}
	return nil
}

func validRefsForDeclarations(declarations []SecretDeclaration) map[string]bool {
	validRefs := map[string]bool{}
	for _, decl := range declarations {
		for _, field := range decl.Fields {
			ref := decl.Ref
			if ref.Name == "" {
				ref.Name = decl.Name
			}
			if ref.Namespace == "" {
				ref.Namespace = decl.Namespace
			}
			ref.Field = field
			validRefs[secretRefKey(ref)] = true
		}
	}
	return validRefs
}

func validateServiceSecretPersistence(svc HService, validRefs map[string]bool, legacy bool) error {
	if err := validateSecretSink("environment", svc.Environment, svc.SecretEnvRefs, validRefs, legacy, false); err != nil {
		return fmt.Errorf("service %q: %w", svc.Name, err)
	}
	buildRefs := svc.SecretBuildArgRefs
	if svc.Build != nil {
		if len(buildRefs) == 0 {
			buildRefs = svc.Build.SecretBuildArgRefs
		}
		if err := validateSecretSink("build args", svc.Build.Args, buildRefs, validRefs, legacy, false); err != nil {
			return fmt.Errorf("service %q: %w", svc.Name, err)
		}
	}
	return nil
}

// validateSecretSink checks env/build-arg sink values against their structured
// ref map. validRefs is nil for direct HCL validation (where declarations are
// checked separately) and non-nil for persistence validation. legacy permits
// markers and empty sensitive values because schema 0/1 snapshots are redacted
// by construction; strict schema-2 envelopes must carry a real reference.
func validateSecretSink(kind string, values map[string]string, refs map[string]SecretRef, validRefs map[string]bool, legacy, allowLiteralMarkers bool) error {
	keys := make(map[string]bool, len(values)+len(refs))
	for key := range values {
		keys[key] = true
	}
	for key := range refs {
		keys[key] = true
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)

	for _, key := range ordered {
		ref, hasRef := refs[key]
		value, hasValue := values[key]
		sensitiveKey := secret.IsSensitiveKey(key)

		if hasRef {
			if err := validateSecretRef(ref); err != nil {
				return fmt.Errorf("%s key %q: %w", kind, key, err)
			}
			if !hasValue {
				return fmt.Errorf("%s key %q has a reference but no value", kind, key)
			}
			if value != ref.ReferenceName() {
				return fmt.Errorf("%s key %q value does not match its structured reference", kind, key)
			}
			if validRefs != nil && !validRefs[secretRefKey(ref)] {
				return fmt.Errorf("%s key %q uses an undeclared secret reference", kind, key)
			}
			continue
		}

		if !hasValue {
			continue
		}
		if value == "" {
			if sensitiveKey && !legacy {
				return fmt.Errorf("%s key %q has an empty sensitive value", kind, key)
			}
			continue
		}
		if secret.IsVaultReference(value) {
			continue
		}
		if strings.HasPrefix(value, "vault:") {
			if sensitiveKey || validRefs != nil {
				return fmt.Errorf("%s key %q contains a malformed vault reference", kind, key)
			}
			continue
		}
		if looksLikeNamedSecretRef(value) {
			if sensitiveKey || validRefs != nil {
				return fmt.Errorf("%s key %q contains a plain string that resembles a named secret reference", kind, key)
			}
			continue
		}
		if value == secret.Marker {
			if !sensitiveKey {
				continue
			}
			if legacy || allowLiteralMarkers {
				continue
			}
			return fmt.Errorf("%s key %q contains a redaction marker instead of a reference", kind, key)
		}
		if sensitiveKey {
			return fmt.Errorf("%s key %q contains a literal value instead of a reference", kind, key)
		}
	}
	return nil
}

// validateSecretProperties rejects reference-shaped or marker strings in
// provider property containers for schema-2 envelopes. Properties are not
// named-ref capable; ordinary literals are still defensively redacted by the
// existing redaction layer. Legacy envelopes stay readable because their
// properties were already sanitized by the older redaction rules.
func validateSecretProperties(values map[string]any, legacy bool) error {
	if legacy {
		return nil
	}
	return validateSecretPropertyValue("", values)
}

func validateSecretPropertyValue(path string, value any) error {
	switch typed := value.(type) {
	case string:
		if typed == secret.Marker {
			return fmt.Errorf("provider property %q contains a redaction marker", path)
		}
		if strings.HasPrefix(typed, "vault:") && !secret.IsVaultReference(typed) {
			return fmt.Errorf("provider property %q contains a malformed vault reference", path)
		}
		if looksLikeNamedSecretRef(typed) {
			return fmt.Errorf("provider property %q is not named-ref capable", path)
		}
	case map[string]any:
		for key, item := range typed {
			if err := validateSecretPropertyValue(joinPropertyPath(path, key), item); err != nil {
				return err
			}
		}
	case map[string]string:
		for key, item := range typed {
			if err := validateSecretPropertyValue(joinPropertyPath(path, key), item); err != nil {
				return err
			}
		}
	case []any:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case []string:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case []map[string]any:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case []map[string]string:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case []map[string][]string:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case []map[string]map[string]string:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case [][]string:
		for i, item := range typed {
			if err := validateSecretPropertyValue(path+"["+strconv.Itoa(i)+"]", item); err != nil {
				return err
			}
		}
	case map[string][]string:
		for key, item := range typed {
			if err := validateSecretPropertyValue(joinPropertyPath(path, key), item); err != nil {
				return err
			}
		}
	case map[string]map[string]string:
		for key, item := range typed {
			if err := validateSecretPropertyValue(joinPropertyPath(path, key), item); err != nil {
				return err
			}
		}
	case map[string][]map[string]string:
		for key, item := range typed {
			if err := validateSecretPropertyValue(joinPropertyPath(path, key), item); err != nil {
				return err
			}
		}
	}
	return nil
}

func joinPropertyPath(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func looksLikeNamedSecretRef(value string) bool {
	return strings.HasPrefix(value, "secret.") || strings.HasPrefix(value, "secret[")
}

func secretRefMapEqual(a, b map[string]SecretRef) bool {
	if len(a) != len(b) {
		return false
	}
	for key, left := range a {
		right, ok := b[key]
		if !ok || left != right {
			return false
		}
	}
	return true
}

func hasNamedSecretMetadata(declarations []SecretDeclaration, refs map[string]ServiceSecretRefs) bool {
	if len(declarations) > 0 || len(refs) > 0 {
		return true
	}
	return false
}

func hasNamedDesiredResources(resources []DesiredResource) bool {
	for _, resource := range resources {
		if len(resource.Service.SecretEnvRefs) > 0 {
			return true
		}
		if resource.Service.Build != nil && len(resource.Service.Build.SecretArgRefs) > 0 {
			return true
		}
	}
	return false
}

func hasNamedServiceRefs(services []HService) bool {
	for _, svc := range services {
		if len(svc.SecretEnvRefs) > 0 {
			return true
		}
		if svc.Build != nil && len(svc.Build.SecretBuildArgRefs) > 0 {
			return true
		}
	}
	return false
}

func secretRefKey(ref SecretRef) string {
	index := "0"
	if ref.InstanceIsIndex {
		index = "1"
	}
	return ref.Namespace + "/" + ref.Name + "/" + ref.Instance + "/" + index + "/" + ref.Field
}

func redactMapWithRefs(values map[string]string, refs map[string]SecretRef) map[string]string {
	if values == nil {
		return nil
	}
	out := secret.RedactMap(values)
	for key, value := range values {
		if ref, ok := refs[key]; ok {
			if ref.ReferenceName() == value {
				out[key] = value
			}
			continue
		}
		// Keep malformed reference-shaped strings visible to the persistence
		// validator instead of allowing redaction to disguise them as safe
		// literal markers. These are reference syntax, not secret material.
		if looksLikeNamedSecretRef(value) || (strings.HasPrefix(value, "vault:") && !secret.IsVaultReference(value)) {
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
	out := cloneSecretDeclarations(declarations)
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
