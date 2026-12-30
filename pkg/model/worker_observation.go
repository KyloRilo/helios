package model

import "time"

// WorkerResultObservation is an immutable post-loss/stale worker result marker.
// It is evidence for later observation/acceptance workflows and deliberately
// does not mutate operation, task, lease, provider, resource, or retry state.
type WorkerResultObservation struct {
	ObservationID       string    `json:"observation_id"`
	ResultID            string    `json:"result_id"`
	BatchID             string    `json:"batch_id,omitempty"`
	ClusterName         string    `json:"cluster_name"`
	CoordinatorID       string    `json:"coordinator_id"`
	CoordinatorInstance string    `json:"coordinator_instance"`
	WorkerID            string    `json:"worker_id"`
	WorkerInstance      string    `json:"worker_instance"`
	Generation          uint64    `json:"generation"`
	DispatchID          string    `json:"dispatch_id"`
	TaskID              string    `json:"task_id"`
	OperationID         string    `json:"operation_id"`
	ResourceName        string    `json:"resource_name"`
	Action              string    `json:"action"`
	Outcome             string    `json:"outcome"`
	ProviderID          string    `json:"provider_id,omitempty"`
	Error               string    `json:"error,omitempty"`
	ObservedAt          time.Time `json:"observed_at"`
}

func (o WorkerResultObservation) Clone() WorkerResultObservation {
	return o
}
