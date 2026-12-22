package core

import (
	"fmt"
	"sync"
	"time"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

// DesiredStateRetentionManager owns validated retention policy, protected
// revision lookup, pruning counters, and nil-safe metric emission for one
// logical writer. Callers must invoke Prune once after each logical desired
// write.
type DesiredStateRetentionManager struct {
	mu        sync.RWMutex
	policy    model.DesiredStateRetentionPolicy
	protector model.RevisionProtector
	metrics   *infra.RetentionMetrics
	status    model.DesiredStateRetentionStatus
}

func NewDesiredStateRetentionManager(policy model.DesiredStateRetentionPolicy, protector model.RevisionProtector, metrics *infra.RetentionMetrics) *DesiredStateRetentionManager {
	if policy.Keep == 0 {
		policy = model.DefaultDesiredStateRetentionPolicy()
	}
	if protector == nil {
		protector = model.NoopRevisionProtector()
	}
	return &DesiredStateRetentionManager{
		policy:    policy,
		protector: protector,
		metrics:   metrics,
		status: model.DesiredStateRetentionStatus{
			ConfiguredRetention: policy.Keep,
		},
	}
}

func (m *DesiredStateRetentionManager) SetProtector(protector model.RevisionProtector) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if protector == nil {
		protector = model.NoopRevisionProtector()
	}
	m.protector = protector
}

func (m *DesiredStateRetentionManager) SetMetrics(metrics *infra.RetentionMetrics) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.metrics = metrics
}

func (m *DesiredStateRetentionManager) Policy() model.DesiredStateRetentionPolicy {
	if m == nil {
		return model.DefaultDesiredStateRetentionPolicy()
	}
	return m.policy
}

// Prune applies retention after a successful desired-state save. The
// just-written revision is pinned in addition to any protector-supplied pins;
// the store also protects whichever revision is current at delete time.
func (m *DesiredStateRetentionManager) Prune(store model.DesiredStateStore, clusterName, justWrittenRevision string) (int, error) {
	if m == nil || store == nil {
		return 0, nil
	}
	if err := m.policy.Validate(); err != nil {
		return 0, m.record(clusterName, 0, 0, err)
	}

	protected, err := m.protector.ProtectedRevisions(clusterName)
	if err != nil {
		return 0, m.record(clusterName, 0, 0, fmt.Errorf("resolving protected revisions: %w", err))
	}
	if justWrittenRevision != "" {
		protected = append(protected, justWrittenRevision)
	}

	var deleted int
	if pruner, ok := store.(model.DesiredStateRevisionPruner); ok {
		deleted, err = pruner.PruneDesiredStateRevisionsWithPolicy(clusterName, m.policy, protected)
	} else {
		// Compatibility stores keep the older total-count contract. The
		// production Consul store implements the policy-aware seam.
		deleted, err = store.PruneDesiredStateRevisions(clusterName, m.policy.Keep)
	}
	retained := 0
	if revisions, listErr := store.ListDesiredStateRevisions(clusterName); listErr == nil {
		retained = len(revisions)
	}
	if err != nil {
		return deleted, m.record(clusterName, deleted, retained, err)
	}

	m.record(clusterName, deleted, retained, nil)
	return deleted, nil
}

func (m *DesiredStateRetentionManager) record(clusterName string, deleted, retained int, err error) error {
	m.mu.Lock()
	m.status.ConfiguredRetention = m.policy.Keep
	m.status.PruneRuns++
	m.status.LastPruneTime = time.Now().UTC()
	m.status.PrunedRevisions += int64(deleted)
	m.status.LastPrunedRevisions = deleted
	m.status.RetainedRevisions = retained
	if err != nil {
		m.status.PruneFailures++
		m.status.LastPruneError = err.Error()
	} else {
		m.status.LastPruneError = ""
	}
	m.mu.Unlock()

	m.metrics.RecordPrune(clusterName, deleted, retained, m.policy.Keep, err != nil)
	return err
}

func (m *DesiredStateRetentionManager) Status(store model.DesiredStateStore, clusterName string) model.DesiredStateRetentionStatus {
	if m == nil {
		return model.DesiredStateRetentionStatus{}
	}
	m.mu.RLock()
	status := m.status
	m.mu.RUnlock()
	status.ConfiguredRetention = m.policy.Keep
	status.StatusError = ""
	if store == nil {
		status.StatusError = "desired-state store unavailable"
		return status
	}
	if revisions, err := store.ListDesiredStateRevisions(clusterName); err != nil {
		status.StatusError = fmt.Sprintf("listing retained desired revisions: %v", err)
	} else {
		status.RetainedRevisions = len(revisions)
	}
	return status
}

// RetentionStatus exposes the manager's current counters and a live retained
// revision count using Core's configured store and cluster.
func (cs *CoreService) RetentionStatus() model.DesiredStateRetentionStatus {
	if cs == nil {
		return model.DesiredStateRetentionStatus{}
	}
	clusterName := ""
	if cs.conf != nil {
		clusterName = cs.conf.Name
	} else if cs.desired != nil {
		clusterName = cs.desired.ClusterName
	}
	return cs.RetentionStatusFor(cs.desiredStore, clusterName)
}

// RetentionStatusFor reports retention status for an explicit store/cluster
// pair. Leader uses this so status follows the same store selected for writes.
func (cs *CoreService) RetentionStatusFor(store model.DesiredStateStore, clusterName string) model.DesiredStateRetentionStatus {
	if cs == nil || cs.desiredRetention == nil {
		return model.DesiredStateRetentionStatus{}
	}
	return cs.desiredRetention.Status(store, clusterName)
}
