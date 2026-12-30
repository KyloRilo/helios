package model

import "time"

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	clone := *t
	return &clone
}

// Clone returns a deep copy of the operation, including all tasks and pointer
// timestamps. Mutating the returned operation cannot mutate the original.
func (op *Operation) Clone() *Operation {
	if op == nil {
		return nil
	}
	clone := *op
	clone.AcceptedAt = cloneTimePtr(op.AcceptedAt)
	clone.StartedAt = cloneTimePtr(op.StartedAt)
	clone.EndedAt = cloneTimePtr(op.EndedAt)
	if op.Recovery != nil {
		recovery := *op.Recovery
		clone.Recovery = &recovery
	}
	clone.redactor = op.redactor
	if op.Tasks != nil {
		clone.Tasks = make([]Task, len(op.Tasks))
		for i := range op.Tasks {
			clone.Tasks[i] = op.Tasks[i].Clone()
		}
	}
	if op.Observations != nil {
		clone.Observations = make([]WorkerResultObservation, len(op.Observations))
		for i := range op.Observations {
			clone.Observations[i] = op.Observations[i].Clone()
		}
	}
	return &clone
}

// Clone returns a deep copy of the task, including all pointer timestamps.
func (t Task) Clone() Task {
	clone := t
	clone.DispatchedAt = cloneTimePtr(t.DispatchedAt)
	clone.StartedAt = cloneTimePtr(t.StartedAt)
	clone.EndedAt = cloneTimePtr(t.EndedAt)
	clone.redactor = t.redactor
	if t.WorkerAssignment != nil {
		assignment := *t.WorkerAssignment
		clone.WorkerAssignment = &assignment
	}
	if t.WorkerResult != nil {
		result := *t.WorkerResult
		clone.WorkerResult = &result
	}
	return clone
}
