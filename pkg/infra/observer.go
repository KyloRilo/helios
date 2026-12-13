package infra

import (
	"context"
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// ObserverOption configures a ClusterObserver.
type ObserverOption func(*ClusterObserver)

// WithObserverTimeout sets a per-resource observation timeout.
func WithObserverTimeout(d time.Duration) ObserverOption {
	return func(o *ClusterObserver) { o.timeout = d }
}

// ClusterObserver queries providers for the actual state of a cluster's
// resources, producing an ObservedState snapshot. Each resource is queried
// independently — a provider error for one resource does not abort the
// observation of others.
type ClusterObserver struct {
	controller *ResourceController
	timeout    time.Duration
}

func NewClusterObserver(controller *ResourceController, opts ...ObserverOption) *ClusterObserver {
	o := &ClusterObserver{
		controller: controller,
		timeout:    30 * time.Second,
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// ObserveResult holds the output of a cluster observation pass.
type ObserveResult struct {
	Observed *model.ObservedState
	Errors   []ResourceObserveError
}

// ResourceObserveError records a per-resource observation failure.
type ResourceObserveError struct {
	ResourceName string
	Provider     string
	Err          error
}

func (e ResourceObserveError) Error() string {
	return fmt.Sprintf("observing %s via %s: %v", e.ResourceName, e.Provider, e.Err)
}

// Observe queries providers for each resource in the cluster resource state
// and returns an ObservedState snapshot. Resources that cannot be queried
// are recorded as unknown — not as missing.
func (co *ClusterObserver) Observe(ctx context.Context, clusterState *model.ClusterResourceState) *ObserveResult {
	observed := model.NewObservedState(clusterState.ClusterName, "observer")
	result := &ObserveResult{Observed: observed}

	for _, rs := range clusterState.Resources {
		if rs.Status.IsTerminal() {
			continue
		}
		if rs.ProviderID == "" && (rs.Status == model.ResStatusPending || rs.Status == model.ResStatusCreating) {
			// There is no provider resource to inspect yet. Treat it as
			// missing so the planner can create it instead of turning an
			// empty-ID provider error into an unknown observation. If the
			// provider itself is not registered, fall through so the
			// configuration error remains visible.
			if _, err := co.controller.Registry().ForType(rs.ResourceType); err == nil {
				obs := model.NewNotFoundResource(clusterState.ClusterName, rs.ID.Name, rs.Provider, "observer")
				obs.ID = rs.ID
				observed.AddResource(obs)
				continue
			}
		}

		obs, err := co.observeResource(ctx, &rs)
		if err != nil {
			result.Errors = append(result.Errors, ResourceObserveError{
				ResourceName: rs.ID.Key(),
				Provider:     rs.Provider,
				Err:          err,
			})
			unknown := model.NewUnknownResource(
				clusterState.ClusterName, rs.ID.Name, rs.Provider, "observer", err.Error(),
			)
			unknown.ID = rs.ID
			observed.AddResource(unknown)
			continue
		}

		observed.AddResource(*obs)
	}

	return result
}

// ObserveAndUpdate performs observation and updates the ClusterResourceState
// with observation snapshots. It does not persist — the caller is responsible
// for saving state to the store.
func (co *ClusterObserver) ObserveAndUpdate(ctx context.Context, clusterState *model.ClusterResourceState) *ObserveResult {
	result := co.Observe(ctx, clusterState)

	for _, obs := range result.Observed.Resources {
		rs := clusterState.ResourceByName(obs.ID.Key())
		if rs == nil {
			continue
		}
		rs.RecordObservation(&obs)
	}

	return result
}

// RefreshCluster is a convenience that observes, correlates with desired state,
// and updates resource state in one call. It does not mutate infrastructure.
func (co *ClusterObserver) RefreshCluster(
	ctx context.Context,
	clusterState *model.ClusterResourceState,
	desired *model.DesiredState,
) *ObserveResult {
	result := co.ObserveAndUpdate(ctx, clusterState)

	if desired != nil {
		result.Observed.CorrelateWithDesired(desired)
	}

	return result
}

func (co *ClusterObserver) observeResource(ctx context.Context, rs *model.ResourceState) (*model.ObservedResource, error) {
	node := &compute.Node{
		Name:         rs.ID.Name,
		Id:           rs.ProviderID,
		ResourceType: rs.ResourceType,
		Scope:        rs.ID.Scope,
	}

	obsCtx, cancel := context.WithTimeout(ctx, co.timeout)
	defer cancel()

	obs, err := co.controller.Inspect(obsCtx, node)
	if err != nil {
		return nil, err
	}

	obs.ID = rs.ID
	obs.Provider = rs.Provider
	obs.Source = "observer"
	obs.Declared = true

	return obs, nil
}
