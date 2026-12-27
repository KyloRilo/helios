package raft

func (f *OperationFSM) workerResultIDUsed(resultID string) bool {
	if resultID == "" {
		return false
	}
	for _, op := range f.operations {
		for _, task := range op.Tasks {
			if task.WorkerResult != nil && task.WorkerResult.ResultID == resultID {
				return true
			}
		}
		for _, observation := range op.Observations {
			if observation.ResultID == resultID {
				return true
			}
		}
	}
	return false
}
