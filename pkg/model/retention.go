package model

import (
	"fmt"
	"time"
)

const (
	// DefaultDesiredStateRetention is the number of desired-state revision
	// snapshots to retain per cluster when no explicit policy is configured.
	DefaultDesiredStateRetention = 10
	MinDesiredStateRetention     = 1
	MaxDesiredStateRetention     = 100
)

// DesiredStateRetentionPolicy bounds the desired-state revision snapshots that
// may remain after a successful write. Protected revisions (current, in-flight,
// or caller-pinned) are retained in addition to this bound.
type DesiredStateRetentionPolicy struct {
	Keep int
}

func DefaultDesiredStateRetentionPolicy() DesiredStateRetentionPolicy {
	return DesiredStateRetentionPolicy{Keep: DefaultDesiredStateRetention}
}

func NewDesiredStateRetentionPolicy(keep int) (DesiredStateRetentionPolicy, error) {
	policy := DesiredStateRetentionPolicy{Keep: keep}
	if err := policy.Validate(); err != nil {
		return DesiredStateRetentionPolicy{}, err
	}
	return policy, nil
}

func (p DesiredStateRetentionPolicy) Validate() error {
	if p.Keep < MinDesiredStateRetention || p.Keep > MaxDesiredStateRetention {
		return fmt.Errorf("desired-state retention must be between %d and %d, got %d", MinDesiredStateRetention, MaxDesiredStateRetention, p.Keep)
	}
	return nil
}

// Normalized maps the zero value (an unset optional config field) to the safe
// default. Non-zero invalid values are preserved so validation can reject them.
func (p DesiredStateRetentionPolicy) Normalized() DesiredStateRetentionPolicy {
	if p.Keep == 0 {
		return DefaultDesiredStateRetentionPolicy()
	}
	return p
}

func (p DesiredStateRetentionPolicy) EffectiveKeep() int {
	return p.Normalized().Keep
}

// RevisionProtector supplies additional revisions that must survive pruning.
// The current revision is always protected by the store. Implementations backed
// by durable operation state can use this seam once that state is available.
type RevisionProtector interface {
	ProtectedRevisions(clusterName string) ([]string, error)
}

type RevisionProtectorFunc func(clusterName string) ([]string, error)

func (f RevisionProtectorFunc) ProtectedRevisions(clusterName string) ([]string, error) {
	return f(clusterName)
}

type noopRevisionProtector struct{}

func (noopRevisionProtector) ProtectedRevisions(string) ([]string, error) {
	return nil, nil
}

// NoopRevisionProtector returns the default protector used by this retention
// implementation. It provides no in-flight, recovery, or rollback pins; only
// the store's current-revision protection and caller-supplied pins are applied.
// Durable operation-backed protection must be wired explicitly.
func NoopRevisionProtector() RevisionProtector {
	return noopRevisionProtector{}
}

// DesiredStateRetentionStatus is a point-in-time view of revision retention for
// operator status surfaces.
type DesiredStateRetentionStatus struct {
	RetainedRevisions   int
	ConfiguredRetention int
	PruneRuns           int64
	PruneFailures       int64
	PrunedRevisions     int64
	LastPrunedRevisions int
	LastPruneError      string
	LastPruneTime       time.Time
	StatusError         string
}

// DesiredStateRevisionPruner is implemented by stores that can prune using a
// validated policy and caller-supplied protected revisions. The older
// DesiredStateStore.PruneDesiredStateRevisions method remains the compatibility
// wrapper.
type DesiredStateRevisionPruner interface {
	PruneDesiredStateRevisionsWithPolicy(clusterName string, policy DesiredStateRetentionPolicy, protectedRevisions []string) (int, error)
}
