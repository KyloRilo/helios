package raft

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

const maxRecoveryHistoryPerCluster = 20

func (f *OperationFSM) applyRecoverOperation(data json.RawMessage) interface{} {
	var p RecoverOperationStatusPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal recover_operation: %w", err)
	}
	op := f.operations[p.OperationID]
	if op == nil {
		return fmt.Errorf("%w: %s", ErrOperationNotFound, p.OperationID)
	}
	if op.Status != p.Status {
		if err := validateRecoveryStatusTransition(op, p.Status); err != nil {
			return err
		}
		if err := op.Transition(p.Status); err != nil {
			return fmt.Errorf("recover_operation: %w", err)
		}
	}
	if p.Error != "" {
		op.SetError(p.Error)
	}
	if p.FencingToken > op.FencingToken {
		op.FencingToken = p.FencingToken
	}
	op.Recovery = &model.OperationRecovery{
		ClusterName: op.ClusterName,
		Generation:  p.FencingToken,
		Action:      p.Action,
		Reason:      p.Reason,
		Error:       p.Error,
		RecoveredAt: op.UpdatedAt,
	}
	return nil
}

func (f *OperationFSM) applyEstablishRecovery(data json.RawMessage) interface{} {
	var p EstablishRecoveryPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal establish_recovery_generation: %w", err)
	}
	if p.ClusterName == "" {
		return fmt.Errorf("establish_recovery_generation: cluster name is required")
	}
	previous := f.activeOps[p.ClusterName]
	if p.ExpectNoActive {
		if previous != nil {
			return fmt.Errorf("%w: cluster %s now owned by operation %s/%d", ErrActiveOpMismatch, p.ClusterName, previous.OperationID, previous.FencingToken)
		}
	} else if p.ExpectedOperation != "" || p.ExpectedToken != 0 {
		if previous == nil {
			return fmt.Errorf("%w: expected %s/%d, no active operation", ErrActiveOpMismatch, p.ExpectedOperation, p.ExpectedToken)
		}
		if previous.OperationID != p.ExpectedOperation || previous.FencingToken != p.ExpectedToken {
			return fmt.Errorf("%w: expected %s/%d, got %s/%d", ErrActiveOpMismatch, p.ExpectedOperation, p.ExpectedToken, previous.OperationID, previous.FencingToken)
		}
	}

	// Validate the owner before any state mutation so a rejected owner cannot
	// advance the durable generation.
	var owner *model.Operation
	if p.OwnerOperation != "" {
		if err := validateActiveOp(p.ClusterName, p.OwnerOperation); err != nil {
			return fmt.Errorf("establish_recovery_generation: %w", err)
		}
		owner = f.operations[p.OwnerOperation]
		if owner == nil {
			return fmt.Errorf("%w: %s", ErrOperationNotFound, p.OwnerOperation)
		}
		if owner.ClusterName != p.ClusterName {
			return fmt.Errorf("%w: operation %s belongs to cluster %s", ErrInvalidOperationLease, owner.ID, owner.ClusterName)
		}
	}

	maxToken := f.activeLeases[p.ClusterName].FencingToken
	if previous != nil && previous.FencingToken > maxToken {
		maxToken = previous.FencingToken
	}
	if opToken := f.maxOperationFencingToken(p.ClusterName); opToken > maxToken {
		maxToken = opToken
	}
	newToken := maxToken + 1
	lease := OperationLeaseResult{
		OperationID:  p.OwnerOperation,
		ClusterName:  p.ClusterName,
		FencingToken: newToken,
	}
	f.activeLeases[p.ClusterName] = lease
	if owner != nil {
		owner.FencingToken = newToken
		for i := range owner.Tasks {
			owner.Tasks[i].FencingToken = newToken
		}
		f.activeOps[p.ClusterName] = &ActiveOp{OperationID: owner.ID, FencingToken: newToken}
	}

	result := RecoveryGenerationResult{
		ClusterName:  p.ClusterName,
		OperationID:  p.OwnerOperation,
		FencingToken: newToken,
	}
	if previous != nil {
		result.PreviousOperationID = previous.OperationID
		result.PreviousFencingToken = previous.FencingToken
	}
	return result
}

func (f *OperationFSM) applyRecordRecovery(data json.RawMessage) interface{} {
	var p RecordRecoveryPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("unmarshal record_recovery: %w", err)
	}
	if p.Record.ClusterName == "" {
		return fmt.Errorf("record_recovery: cluster name is required")
	}
	f.appendRecoveryHistoryLocked(p.Record)
	return nil
}

func (f *OperationFSM) ActiveOperations() []ActiveOp {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	clusters := make([]string, 0, len(f.activeOps))
	for clusterName := range f.activeOps {
		clusters = append(clusters, clusterName)
	}
	sort.Strings(clusters)
	result := make([]ActiveOp, 0, len(clusters))
	for _, clusterName := range clusters {
		active := f.activeOps[clusterName]
		clone := *active
		clone.ClusterName = clusterName
		result = append(result, clone)
	}
	return result
}

func (f *OperationFSM) RecoveryHistory(clusterName string) []model.RecoveryRecord {
	f.mtx.RLock()
	defer f.mtx.RUnlock()
	return cloneRecoveryRecords(f.recoveryHistory[clusterName])
}

func cloneRecoveryRecords(records []model.RecoveryRecord) []model.RecoveryRecord {
	if len(records) == 0 {
		return nil
	}
	out := make([]model.RecoveryRecord, len(records))
	for i, record := range records {
		out[i] = cloneRecoveryRecord(record)
	}
	return out
}

func cloneRecoveryRecord(record model.RecoveryRecord) model.RecoveryRecord {
	clone := record
	clone.Errors = append([]string(nil), record.Errors...)
	if record.RecoveredOperations != nil {
		clone.RecoveredOperations = append([]model.RecoveryOperationRecord(nil), record.RecoveredOperations...)
	}
	return clone
}

func (f *OperationFSM) appendRecoveryHistoryLocked(record model.RecoveryRecord) {
	record = cloneRecoveryRecord(record)
	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}
	history := append(f.recoveryHistory[record.ClusterName], record)
	if len(history) > maxRecoveryHistoryPerCluster {
		history = append([]model.RecoveryRecord(nil), history[len(history)-maxRecoveryHistoryPerCluster:]...)
	}
	f.recoveryHistory[record.ClusterName] = history

	for _, opRecord := range record.RecoveredOperations {
		op := f.operations[opRecord.OperationID]
		if op == nil {
			continue
		}
		op.Recovery = &model.OperationRecovery{
			ClusterName:          record.ClusterName,
			Generation:           record.NewGeneration,
			PreviousOperationID:  record.PreviousOperationID,
			PreviousFencingToken: record.PreviousFencingToken,
			Action:               opRecord.Action,
			Reason:               opRecord.Reason,
			Error:                opRecord.Error,
			RecoveredAt:          record.Timestamp,
		}
	}
}

func (f *OperationFSM) maxOperationFencingToken(clusterName string) uint64 {
	maxToken := uint64(0)
	for _, op := range f.operations {
		if op.ClusterName == clusterName && op.FencingToken > maxToken {
			maxToken = op.FencingToken
		}
	}
	return maxToken
}

func validateRecoveryStatusTransition(op *model.Operation, target model.OpStatus) error {
	if op.Status == target {
		return nil
	}
	if !model.ValidOpTransition(op.Status, target) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidOperationRecovery, op.Status, target)
	}
	return nil
}
