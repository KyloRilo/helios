package core

import (
	"context"
	"errors"
	"fmt"

	"github.com/KyloRilo/helios/pkg/controller/consul"
	"github.com/KyloRilo/helios/pkg/model"
)

var (
	ErrNotHydrated   = errors.New("leader state is not hydrated")
	ErrStateNotFound = errors.New("leader state is missing")
	ErrStateCorrupt  = errors.New("leader state is corrupt")
)

type HydrationError struct {
	Reason  string
	Message string
	Err     error
}

func (e *HydrationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Reason
}

func (e *HydrationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (cs *CoreService) SetDesiredState(desired *model.DesiredState) {
	cs.mutex().Lock()
	defer cs.mutex().Unlock()
	cs.desired = desired
}

func (cs *CoreService) configStore() model.LeaderConfigStore {
	cs.mutex().RLock()
	defer cs.mutex().RUnlock()
	return cs.configStoreLocked()
}

// configStoreLocked resolves the config store while the caller already holds
// at least a read lock. It never acquires another lock.
func (cs *CoreService) configStoreLocked() model.LeaderConfigStore {
	if cs.leaderConfigStore != nil {
		return cs.leaderConfigStore
	}
	if store, ok := cs.desiredStore.(model.LeaderConfigStore); ok {
		return store
	}
	if store, ok := cs.resourceStore.(model.LeaderConfigStore); ok {
		return store
	}
	return nil
}

// Hydrate loads and validates all durable state before atomically exposing it
// to callers. It is read-only: missing or corrupt state is never repaired by
// overwriting or deleting it.
func (cs *CoreService) Hydrate(ctx context.Context, clusterName string) error {
	// Hydrate opts the Core into the fail-closed contract. Once set, even a
	// stale non-nil config cannot make it appear usable after a later failure.
	cs.RequireHydration()
	fail := func(err error) error {
		cs.setHydrationError(err)
		return err
	}
	fail(ErrNotHydrated)
	if ctx == nil {
		ctx = context.Background()
	}
	if err := context.Cause(ctx); err != nil {
		return fail(err)
	}
	if clusterName == "" {
		clusterName = "helios"
	}

	cs.mutex().RLock()
	desiredStore := cs.desiredStore
	resourceStore := cs.resourceStore
	configStore := cs.configStoreLocked()
	cs.mutex().RUnlock()

	if desiredStore == nil {
		return fail(&HydrationError{Reason: "missing desired state", Message: "desired state store is not configured", Err: ErrStateNotFound})
	}
	desired, err := desiredStore.LoadDesiredState(clusterName)
	if err != nil {
		return fail(hydrationLoadError("desired", err))
	}
	if desired == nil {
		return fail(&HydrationError{Reason: "missing desired state", Message: fmt.Sprintf("desired state for cluster %q is missing", clusterName), Err: ErrStateNotFound})
	}
	if err := validateHydratedDesired(clusterName, desired); err != nil {
		return fail(err)
	}

	if resourceStore == nil {
		return fail(&HydrationError{Reason: "missing resource state", Message: "resource state store is not configured", Err: ErrStateNotFound})
	}
	resources, err := resourceStore.LoadResourceState(clusterName)
	if err != nil {
		return fail(hydrationLoadError("resource", err))
	}
	if resources == nil {
		return fail(&HydrationError{Reason: "missing resource state", Message: fmt.Sprintf("resource state for cluster %q is missing", clusterName), Err: ErrStateNotFound})
	}
	if err := validateHydratedResources(clusterName, desired, resources); err != nil {
		return fail(err)
	}

	if configStore == nil {
		return fail(&HydrationError{Reason: "missing config", Message: "leader config store is not configured", Err: ErrStateNotFound})
	}
	config, err := configStore.LoadLeaderConfigSnapshot(clusterName)
	if err != nil {
		return fail(hydrationLoadError("config", err))
	}
	if config == nil {
		return fail(&HydrationError{Reason: "missing config", Message: fmt.Sprintf("leader config snapshot for cluster %q is missing", clusterName), Err: ErrStateNotFound})
	}
	if err := config.Validate(clusterName); err != nil {
		return fail(&HydrationError{Reason: "invalid config", Message: fmt.Sprintf("invalid leader config snapshot: %v", err), Err: ErrStateCorrupt})
	}
	if config.ClusterID != "" && desired.ClusterID != "" && config.ClusterID != desired.ClusterID {
		return fail(&HydrationError{
			Reason:  "identity mismatch",
			Message: fmt.Sprintf("leader config cluster ID %q does not match desired state cluster ID %q", config.ClusterID, desired.ClusterID),
			Err:     ErrStateCorrupt,
		})
	}
	if desired.Revision == "" {
		return fail(&HydrationError{Reason: "invalid desired state", Message: fmt.Sprintf("desired state for cluster %q has no revision", clusterName), Err: ErrStateCorrupt})
	}
	if config.Revision == "" {
		return fail(&HydrationError{Reason: "invalid config", Message: fmt.Sprintf("leader config snapshot for cluster %q has no revision", clusterName), Err: ErrStateCorrupt})
	}
	if config.Revision != desired.Revision {
		return fail(&HydrationError{
			Reason:  "revision mismatch",
			Message: fmt.Sprintf("leader config revision %q does not match desired state revision %q", config.Revision, desired.Revision),
			Err:     ErrStateCorrupt,
		})
	}

	// The config snapshot validates identity and revision and carries the
	// effective service configuration. Literal environment and build-arg values
	// are restored from desired state, the existing durable runtime source.
	effective := mergeRuntimeConfig(config.Cluster, desired)
	cs.mutex().Lock()
	cs.conf = &effective
	cs.desired = desired
	cs.desiredSnapshot = cloneDesiredState(desired)
	cs.state = resources
	cs.markHydratedLocked()
	cs.mutex().Unlock()
	return nil
}

func mergeRuntimeConfig(stored model.HCluster, desired *model.DesiredState) model.HCluster {
	effective := stored
	effective.Secrets = cloneSecretDeclarationsCore(desired.Secrets)
	if len(desired.SecretRefs) == 0 {
		effective.SecretRefs = cloneServiceSecretRefsMapCore(desired.ToHCluster().SecretRefs)
		if len(effective.SecretRefs) == 0 {
			effective.SecretRefs = cloneServiceSecretRefsMapCore(stored.SecretRefs)
		}
	} else {
		effective.SecretRefs = cloneServiceSecretRefsMapCore(desired.SecretRefs)
	}
	byName := make(map[string]model.HService, len(stored.Services))
	for _, service := range stored.Services {
		byName[service.Name] = service
	}
	for _, service := range desired.ToHServices() {
		current, ok := byName[service.Name]
		if !ok {
			continue
		}
		current.Image = service.Image
		current.Environment = cloneStringMap(service.Environment)
		current.SecretEnvRefs = cloneSecretRefMapCore(service.SecretEnvRefs)
		current.SecretBuildArgRefs = cloneSecretRefMapCore(service.SecretBuildArgRefs)
		if service.Build != nil {
			build := *service.Build
			build.Args = cloneStringMap(service.Build.Args)
			build.SecretBuildArgRefs = cloneSecretRefMapCore(service.SecretBuildArgRefs)
			current.Build = &build
		} else {
			current.Build = nil
		}
		byName[service.Name] = current
	}
	effective.Services = make([]model.HService, len(stored.Services))
	for i, service := range stored.Services {
		effective.Services[i] = byName[service.Name]
	}
	return effective
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func hydrationLoadError(kind string, err error) *HydrationError {
	if consul.IsKeyNotFound(err) {
		return &HydrationError{
			Reason:  "missing " + kind + " state",
			Message: fmt.Sprintf("%s state is missing: %v", kind, err),
			Err:     ErrStateNotFound,
		}
	}
	return &HydrationError{
		Reason:  "invalid " + kind + " state",
		Message: fmt.Sprintf("loading %s state: %v", kind, err),
		Err:     errors.Join(ErrStateCorrupt, err),
	}
}

func validateHydratedDesired(clusterName string, desired *model.DesiredState) error {
	if desired.ClusterName != clusterName {
		return &HydrationError{
			Reason:  "identity mismatch",
			Message: fmt.Sprintf("desired state cluster %q does not match configured cluster %q", desired.ClusterName, clusterName),
			Err:     ErrStateCorrupt,
		}
	}
	expectedID := model.ClusterID(clusterName)
	if desired.ClusterID != "" && desired.ClusterID != expectedID {
		return &HydrationError{
			Reason:  "identity mismatch",
			Message: fmt.Sprintf("desired state cluster ID %q does not match configured cluster ID %q", desired.ClusterID, expectedID),
			Err:     ErrStateCorrupt,
		}
	}
	if len(desired.Resources) == 0 {
		return &HydrationError{
			Reason:  "invalid desired state",
			Message: fmt.Sprintf("desired state for cluster %q contains no resources", clusterName),
			Err:     ErrStateCorrupt,
		}
	}
	return nil
}

func validateHydratedResources(clusterName string, desired *model.DesiredState, resources *model.ClusterResourceState) error {
	if resources.ClusterName != clusterName {
		return &HydrationError{
			Reason:  "identity mismatch",
			Message: fmt.Sprintf("resource state cluster %q does not match configured cluster %q", resources.ClusterName, clusterName),
			Err:     ErrStateCorrupt,
		}
	}
	if resources.ClusterID != "" && desired.ClusterID != "" && resources.ClusterID != desired.ClusterID {
		return &HydrationError{
			Reason:  "identity mismatch",
			Message: fmt.Sprintf("resource state cluster ID %q does not match desired state cluster ID %q", resources.ClusterID, desired.ClusterID),
			Err:     ErrStateCorrupt,
		}
	}
	return nil
}
