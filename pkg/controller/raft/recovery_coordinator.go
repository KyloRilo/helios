package raft

import (
	"context"
	"fmt"

	"github.com/KyloRilo/helios/pkg/infra"
	"github.com/KyloRilo/helios/pkg/model"
)

func (c *OperationCoordinator) GetOperation(operationID string) *model.Operation {
	return c.raft.FSM().GetOperation(operationID)
}

func (c *OperationCoordinator) ActiveOperations() []infra.ActiveOp {
	active := c.raft.FSM().ActiveOperations()
	result := make([]infra.ActiveOp, len(active))
	for i, lock := range active {
		result[i] = infra.ActiveOp{
			ClusterName:  lock.ClusterName,
			OperationID:  lock.OperationID,
			FencingToken: lock.FencingToken,
		}
	}
	return result
}

// EstablishRecoveryGeneration atomically advances the cluster generation and,
// when ownerOperationID is non-empty, records that operation as the owner.
func (c *OperationCoordinator) EstablishRecoveryGeneration(ctx context.Context, clusterName, ownerOperationID string) (infra.RecoveryGeneration, error) {
	return c.establishRecovery(ctx, EstablishRecoveryPayload{
		ClusterName:    clusterName,
		OwnerOperation: ownerOperationID,
	})
}

// EstablishRecoveryGenerationGuarded advances the generation only if the
// active owner still matches the recovery pass's snapshot.
func (c *OperationCoordinator) EstablishRecoveryGenerationGuarded(ctx context.Context, clusterName, ownerOperationID string, expected *infra.ActiveOp, expectNoActive bool) (infra.RecoveryGeneration, error) {
	payload := EstablishRecoveryPayload{
		ClusterName:    clusterName,
		OwnerOperation: ownerOperationID,
		ExpectNoActive: expectNoActive,
	}
	if expected != nil {
		payload.ExpectedOperation = expected.OperationID
		payload.ExpectedToken = expected.FencingToken
	}
	return c.establishRecovery(ctx, payload)
}

func (c *OperationCoordinator) establishRecovery(ctx context.Context, payload EstablishRecoveryPayload) (infra.RecoveryGeneration, error) {
	resp, err := c.apply(ctx, CmdEstablishRecovery, payload)
	if err != nil {
		return infra.RecoveryGeneration{}, err
	}
	result, ok := resp.(RecoveryGenerationResult)
	if !ok {
		return infra.RecoveryGeneration{}, fmt.Errorf("unexpected recovery generation response %T", resp)
	}
	return infra.RecoveryGeneration{
		ClusterName:          result.ClusterName,
		OperationID:          result.OperationID,
		FencingToken:         result.FencingToken,
		PreviousOperationID:  result.PreviousOperationID,
		PreviousFencingToken: result.PreviousFencingToken,
	}, nil
}

func (c *OperationCoordinator) RecordRecovery(ctx context.Context, record model.RecoveryRecord) error {
	_, err := c.apply(ctx, CmdRecordRecovery, RecordRecoveryPayload{Record: record})
	return err
}
