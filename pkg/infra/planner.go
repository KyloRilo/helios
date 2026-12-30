package infra

import (
	"fmt"
	"strings"

	"github.com/KyloRilo/helios/pkg/model"
	"github.com/KyloRilo/helios/pkg/model/compute"
)

// InfraOp describes the type of action for a planned resource change.
type InfraOp string

const (
	InfraOpCreate  InfraOp = "create"
	InfraOpUpdate  InfraOp = "update"
	InfraOpReplace InfraOp = "replace"
	InfraOpDelete  InfraOp = "delete"
	InfraOpNoop    InfraOp = "noop"
	InfraOpUnknown InfraOp = "unknown"
)

func (op InfraOp) IsDestructive() bool {
	return op == InfraOpDelete || op == InfraOpReplace
}

func (op InfraOp) IsMutating() bool {
	return op != InfraOpNoop && op != InfraOpUnknown
}

// InfraAction describes a single planned resource change.
type InfraAction struct {
	ResourceName string                 `json:"resource_name"`
	ResourceID   model.ResourceID       `json:"resource_id,omitempty"`
	Desired      *model.DesiredResource `json:"desired,omitempty"`
	ResourceType compute.ResourceType   `json:"resource_type,omitempty"`
	Provider     string                 `json:"provider"`
	Op           InfraOp                `json:"op"`
	Reason       string                 `json:"reason"`
	DesiredRev   string                 `json:"desired_rev,omitempty"`
	CurrentRev   string                 `json:"current_rev,omitempty"`
	DependsOn    []string               `json:"depends_on,omitempty"`
}

// InfraPlan is an execution plan produced by comparing desired state against
// recorded infrastructure state. It is read-only — executing the plan is a
// separate step.
type InfraPlan struct {
	ClusterName    string                        `json:"cluster_name"`
	DesiredRev     string                        `json:"desired_rev"`
	IdempotencyKey string                        `json:"idempotency_key,omitempty"`
	Actions        []InfraAction                 `json:"actions"`
	Outputs        map[string]model.PublicOutput `json:"outputs,omitempty"`
	Err            error                         `json:"-"`
}

func (p *InfraPlan) HasChanges() bool {
	if p == nil || p.Err != nil {
		return false
	}
	for _, a := range p.Actions {
		if a.Op.IsMutating() {
			return true
		}
	}
	return false
}

func (p *InfraPlan) DestructiveActions() []InfraAction {
	var result []InfraAction
	for _, a := range p.Actions {
		if a.Op.IsDestructive() {
			result = append(result, a)
		}
	}
	return result
}

func (p *InfraPlan) Summary() string {
	counts := map[InfraOp]int{}
	for _, a := range p.Actions {
		counts[a.Op]++
	}
	return fmt.Sprintf("create %d, update %d, replace %d, delete %d, noop %d, unknown %d",
		counts[InfraOpCreate], counts[InfraOpUpdate], counts[InfraOpReplace],
		counts[InfraOpDelete], counts[InfraOpNoop], counts[InfraOpUnknown])
}

func (p *InfraPlan) ActionByName(name string) *InfraAction {
	for i := range p.Actions {
		if p.Actions[i].ResourceName == name {
			return &p.Actions[i]
		}
	}
	var match *InfraAction
	for i := range p.Actions {
		a := &p.Actions[i]
		bare := a.ResourceID.Name
		if bare == "" {
			bare = a.ResourceName
		}
		if bare != name {
			continue
		}
		if match != nil {
			return nil
		}
		match = a
	}
	return match
}

// Levels groups plan actions into dependency-respecting execution levels.
func (p *InfraPlan) Levels() [][]InfraAction {
	actions := make([]*InfraAction, 0, len(p.Actions))
	for i := range p.Actions {
		actions = append(actions, &p.Actions[i])
	}
	return actionLevels(actions, false)
}

// ExecutionLevels groups mutating actions into the levels PlanExecutor runs:
// create/update/replace in forward dependency order, then deletes in reverse
// dependency order. Non-mutating actions do not execute and are omitted.
func (p *InfraPlan) ExecutionLevels() [][]InfraAction {
	var creates, deletes []*InfraAction
	for i := range p.Actions {
		a := &p.Actions[i]
		switch a.Op {
		case InfraOpNoop, InfraOpUnknown:
			continue
		case InfraOpDelete:
			deletes = append(deletes, a)
		default:
			creates = append(creates, a)
		}
	}

	levels := actionLevels(creates, false)
	return append(levels, actionLevels(deletes, true)...)
}

// PlannerOption configures an InfraPlanner.
type PlannerOption func(*InfraPlanner)

// WithTranslator sets a ResourceController for translating desired resources
// into compute.Nodes for revision hashing. Without a translator, revision
// comparison is skipped and any existing resource with a desired counterpart
// is marked as needing update.
func WithTranslator(rc *ResourceController) PlannerOption {
	return func(p *InfraPlanner) { p.controller = rc }
}

// InfraPlanner compares DesiredState against ClusterResourceState (and
// optionally ObservedState) to produce an InfraPlan. It is a pure function —
// no infrastructure is created, modified, or destroyed.
type InfraPlanner struct {
	controller *ResourceController
}

func NewInfraPlanner(opts ...PlannerOption) *InfraPlanner {
	p := &InfraPlanner{}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Plan compares desired state against recorded resource state and produces
// an execution plan. The observed parameter is optional — when provided, it
// refines decisions (e.g., marking resources with unknown observation as
// needing manual intervention rather than blind create).
func (ip *InfraPlanner) Plan(
	desired *model.DesiredState,
	current *model.ClusterResourceState,
	observed *model.ObservedState,
) *InfraPlan {
	if desired == nil {
		return &InfraPlan{Err: fmt.Errorf("desired state is nil")}
	}
	plan := &InfraPlan{
		ClusterName: desired.ClusterName,
		DesiredRev:  desired.Revision,
		Outputs:     desired.Outputs,
	}
	if err := desired.Validate(); err != nil {
		plan.Err = fmt.Errorf("invalid desired state: %w", err)
		return plan
	}

	mu := stateMutex(current)
	mu.Lock()
	defer mu.Unlock()

	currentMap := make(map[string]*model.ResourceState)
	if current != nil {
		currentMap = current.ResourceMap()
	}

	var obsMap map[string]*model.ObservedResource
	if observed != nil {
		obsMap = observed.ResourceMap()
	}

	desiredNames := make(map[string]bool, len(desired.Resources))
	for _, dr := range desired.Resources {
		key := dr.ID.Key()
		desiredNames[key] = true
		rs := currentMap[key]
		obs := obsMap[key]
		action := ip.planResource(dr, rs, obs, desired.Revision)
		plan.Actions = append(plan.Actions, action)
	}

	if current != nil {
		for _, rs := range current.Resources {
			if desiredNames[rs.ID.Key()] {
				continue
			}
			if rs.Status.IsTerminal() {
				continue
			}
			if !rs.Managed {
				continue
			}
			plan.Actions = append(plan.Actions, InfraAction{
				ResourceName: rs.ID.Key(),
				ResourceID:   rs.ID,
				ResourceType: rs.ResourceType,
				Provider:     rs.Provider,
				Op:           InfraOpDelete,
				Reason:       "resource removed from desired state",
				CurrentRev:   rs.DesiredRev,
				DependsOn:    canonicalDependencyKeys(rs.ID, rs.DependsOn),
			})
		}
	}

	return plan
}

// DestroyPlan generates a plan to tear down all non-terminal resources in
// a cluster. Only Helios-managed resources are included. Dependencies are
// preserved so the executor can destroy in reverse order.
func (ip *InfraPlanner) DestroyPlan(current *model.ClusterResourceState) *InfraPlan {
	plan := &InfraPlan{
		ClusterName: current.ClusterName,
	}
	if current.Incarnation != "" {
		plan.IdempotencyKey = model.IdempotencyKeyFor(current.ClusterName, model.OpTypeDestroy, current.Incarnation)
	}

	for _, rs := range current.Resources {
		if rs.Status.IsTerminal() {
			continue
		}
		if !rs.Managed {
			continue
		}
		plan.Actions = append(plan.Actions, InfraAction{
			ResourceName: rs.ID.Key(),
			ResourceID:   rs.ID,
			ResourceType: rs.ResourceType,
			Provider:     rs.Provider,
			Op:           InfraOpDelete,
			Reason:       "cluster teardown",
			CurrentRev:   rs.DesiredRev,
			DependsOn:    canonicalDependencyKeys(rs.ID, rs.DependsOn),
		})
	}

	return plan
}

// OrphanedResources returns resources in observed state that are not in desired
// state and not already tracked in cluster resource state. These are resources
// the provider reports but Helios didn't create.
func OrphanedResources(
	observed *model.ObservedState,
	desired *model.DesiredState,
	current *model.ClusterResourceState,
) []model.ObservedResource {
	desiredNames := make(map[string]bool)
	if desired != nil {
		for _, r := range desired.Resources {
			desiredNames[r.ID.Key()] = true
		}
	}

	currentNames := make(map[string]bool)
	if current != nil {
		for _, r := range current.Resources {
			currentNames[r.ID.Key()] = true
		}
	}

	var orphans []model.ObservedResource
	if observed != nil {
		for _, r := range observed.Resources {
			if r.Status != model.ObsFound {
				continue
			}
			if desiredNames[r.ID.Key()] || currentNames[r.ID.Key()] {
				continue
			}
			orphans = append(orphans, r)
		}
	}
	return orphans
}

func (ip *InfraPlanner) planResource(
	dr model.DesiredResource,
	rs *model.ResourceState,
	obs *model.ObservedResource,
	desiredRev string,
) InfraAction {
	desiredCopy := dr.RedactedCopy()
	action := InfraAction{
		ResourceName: dr.ID.Key(),
		ResourceID:   dr.ID,
		Desired:      &desiredCopy,
		ResourceType: dr.EffectiveType(),
		Provider:     dr.Provider,
		DesiredRev:   desiredRevisionForResource(dr, desiredRev),
		DependsOn:    canonicalDependencyKeys(dr.ID, dr.DependsOn),
	}

	if rs == nil {
		action.Op = InfraOpCreate
		action.Reason = "new resource"
		return action
	}

	action.CurrentRev = rs.DesiredRev

	if obs != nil && obs.Status == model.ObsUnknown {
		action.Op = InfraOpUnknown
		action.Reason = "observation inconclusive: " + obs.Error
		return action
	}

	if obs != nil && obs.Status == model.ObsNotFound && !rs.Status.IsTerminal() {
		action.Op = InfraOpCreate
		action.Reason = "resource missing from provider"
		return action
	}

	if rs.Status == model.ResStatusFailed {
		action.Op = InfraOpReplace
		action.Reason = "previous operation failed"
		return action
	}

	if (rs.Status == model.ResStatusPending || rs.Status == model.ResStatusCreating) && rs.ProviderID == "" {
		action.Op = InfraOpCreate
		action.Reason = "resource has not been created"
		return action
	}

	if rs.DesiredRev != "" && action.DesiredRev != "" && rs.DesiredRev != action.DesiredRev {
		action.Op = InfraOpUpdate
		action.Reason = fmt.Sprintf("revision changed: %s → %s", rs.DesiredRev, action.DesiredRev)
		return action
	}

	if legacyNonDefaultProviderTransition(dr, rs, action.DesiredRev) {
		action.Op = InfraOpUpdate
		action.Reason = fmt.Sprintf("provider changed: %s → %s", rs.Provider, dr.Provider)
		return action
	}

	if rs.Status == model.ResStatusDrifted {
		action.Op = InfraOpUpdate
		action.Reason = "resource drifted from desired state"
		return action
	}

	action.Op = InfraOpNoop
	return action
}

// desiredRevisionForResource returns a canonical per-resource revision for
// normal SHA-based desired state. Synthetic/legacy cluster revisions (used by
// older tests and callers) keep their original value so existing state records
// remain comparable during migration.
func desiredRevisionForResource(dr model.DesiredResource, clusterRevision string) string {
	if !strings.HasPrefix(clusterRevision, "sha256:") {
		return clusterRevision
	}
	return model.ResourceRevisionForDesired(dr)
}

// legacyNonDefaultProviderTransition handles the one migration case that the
// legacy hash cannot distinguish by itself. Before HELIOS-301 provider was
// omitted for every provider, so an old non-default ResourceState.DesiredRev
// equals the legacy hash now used for desired ""/"docker". When the revision
// comparison has already found those hashes equal, the recorded old provider
// is the discriminator: a genuinely old default/docker resource stays noop,
// while old non-default state changing to the default must update.
func legacyNonDefaultProviderTransition(dr model.DesiredResource, rs *model.ResourceState, desiredRev string) bool {
	if !strings.HasPrefix(desiredRev, "sha256:") {
		return false
	}
	if rs.DesiredRev == "" || rs.DesiredRev != desiredRev {
		return false
	}
	if dr.Provider != "" && dr.Provider != "docker" {
		return false
	}
	return rs.Provider != "" && rs.Provider != "docker"
}

func canonicalDependencyKeys(id model.ResourceID, deps []string) []string {
	resolved := model.ResolveDependencyKeys(id, deps)
	result := make([]string, 0, len(resolved))
	seen := make(map[string]bool, len(resolved))
	for _, dep := range resolved {
		if dep == "" || seen[dep] {
			continue
		}
		seen[dep] = true
		result = append(result, dep)
	}
	return result
}
