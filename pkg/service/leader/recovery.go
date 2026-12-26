package leader

import (
	"context"
	"fmt"
	"strings"

	heliosRaft "github.com/KyloRilo/helios/pkg/controller/raft"
	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

// RecoverOperationOwnership is the post-election barrier. It runs only on the
// Raft leader and is idempotent for the lifetime of this leader process.
func (l *LeaderService) RecoverOperationOwnership(ctx context.Context) error {
	if !l.IsLeader() {
		return nil
	}
	l.recoveryOnce.Do(func() {
		l.recoveryErr = l.runOperationRecovery(ctx)
	})
	return l.recoveryErr
}

// RecoverAndSpinUp reconciles operation ownership before any mutation work or
// health recovery starts. A failure leaves the leader degraded and prevents
// SpinUp from running.
func (l *LeaderService) RecoverAndSpinUp(ctx context.Context) error {
	if err := l.RecoverOperationOwnership(ctx); err != nil {
		return err
	}
	l.SpinUp()
	return nil
}

func (l *LeaderService) runOperationRecovery(ctx context.Context) error {
	if l.recoveryRunner != nil {
		return l.recoveryRunner(ctx)
	}
	if l.raft == nil {
		return fmt.Errorf("operation recovery requires raft")
	}
	coordinator := heliosRaft.NewOperationCoordinator(l.raft)
	var stateLoader model.ResourceStateStore
	var observer *infra.ClusterObserver
	if l.core != nil {
		stateLoader = l.core.ResourceStateStore()
		observer = l.core.Observer()
	}
	recovery := infra.NewOperationRecovery(coordinator, coordinator, stateLoader, infra.WithRecoveryObserver(observer))
	result := recovery.Recover(ctx)
	if result.HasErrors() {
		return fmt.Errorf("operation ownership recovery failed: %s", strings.Join(result.Errors, "; "))
	}
	return nil
}
