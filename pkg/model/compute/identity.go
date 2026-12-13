package compute

import "strings"

// ResourceKey returns the canonical key for this node within a cluster.
func ResourceKey(n *Node) string {
	if n == nil {
		return ""
	}
	if n.Scope != "" {
		return n.Scope + "/" + n.Name
	}
	return n.Name
}

// ResolveDependencyKey resolves a dependency reference from the perspective of
// a resource. Scoped resources may reference a sibling by bare name, while
// unscoped resources continue to use bare names. Already-qualified references
// ("scope/name" or "cluster/scope/name") are preserved.
func ResolveDependencyKey(cluster, scope, dep string) string {
	if dep == "" {
		return ""
	}
	if scope == "" {
		return dep
	}
	if cluster != "" && strings.HasPrefix(dep, cluster+"/") {
		return strings.TrimPrefix(dep, cluster+"/")
	}
	if strings.Contains(dep, "/") {
		return dep
	}
	return scope + "/" + dep
}

// ResolveDependencyKeys resolves a list of dependency references.
func ResolveDependencyKeys(cluster, scope string, deps []string) []string {
	if len(deps) == 0 {
		return nil
	}
	resolved := make([]string, len(deps))
	for i, dep := range deps {
		resolved[i] = ResolveDependencyKey(cluster, scope, dep)
	}
	return resolved
}
