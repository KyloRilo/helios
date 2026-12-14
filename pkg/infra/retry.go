package infra

import (
	"fmt"
	"time"

	"github.com/KyloRilo/helios/pkg/model"
)

// RetryableError wraps an error and marks it as retryable or non-retryable.
type RetryableError struct {
	Err       error
	Retryable bool
}

func (e *RetryableError) Error() string { return e.Err.Error() }
func (e *RetryableError) Unwrap() error { return e.Err }

// NewRetryableError creates an error that can be retried.
func NewRetryableError(err error) *RetryableError {
	return &RetryableError{Err: err, Retryable: true}
}

// NewNonRetryableError creates an error that should not be retried.
func NewNonRetryableError(err error) *RetryableError {
	return &RetryableError{Err: err, Retryable: false}
}

// IsRetryable returns true if the error is marked as retryable.
// Unknown errors (not wrapped in RetryableError) are treated as retryable
// by default — the safe assumption for transient infrastructure failures.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if re, ok := err.(*RetryableError); ok {
		return re.Retryable
	}
	return true
}

// RetryPolicy defines timeout and retry behavior for operations and tasks.
type RetryPolicy struct {
	MaxAttempts       int           `json:"max_attempts"`
	InitialBackoff    time.Duration `json:"initial_backoff"`
	MaxBackoff        time.Duration `json:"max_backoff"`
	BackoffMultiplier float64       `json:"backoff_multiplier"`
	TaskTimeout       time.Duration `json:"task_timeout"`
	OperationTimeout  time.Duration `json:"operation_timeout"`
}

// DefaultRetryPolicy returns a reasonable default retry policy.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		MaxAttempts:       3,
		InitialBackoff:    5 * time.Second,
		MaxBackoff:        2 * time.Minute,
		BackoffMultiplier: 2.0,
		TaskTimeout:       5 * time.Minute,
		OperationTimeout:  30 * time.Minute,
	}
}

// BackoffFor returns the backoff duration for the given attempt number (0-indexed).
func (p *RetryPolicy) BackoffFor(attempt int) time.Duration {
	if attempt <= 0 {
		return p.InitialBackoff
	}
	d := float64(p.InitialBackoff)
	for i := 0; i < attempt; i++ {
		d *= p.BackoffMultiplier
	}
	if time.Duration(d) > p.MaxBackoff {
		return p.MaxBackoff
	}
	return time.Duration(d)
}

// ShouldRetry determines whether a task should be retried given its current
// attempt count and the error that occurred.
func (p *RetryPolicy) ShouldRetry(attempts int, err error) bool {
	if attempts >= p.MaxAttempts {
		return false
	}
	return IsRetryable(err)
}

// RetryDecision describes what to do with a failed task.
type RetryDecision string

const (
	RetryDecisionRetry     RetryDecision = "retry"
	RetryDecisionIntervene RetryDecision = "needs_intervention"
	RetryDecisionAbandon   RetryDecision = "abandon"
)

// RetryRecord tracks retry history for a task.
type RetryRecord struct {
	TaskID    string        `json:"task_id"`
	Attempts  int           `json:"attempts"`
	LastError string        `json:"last_error"`
	Decision  RetryDecision `json:"decision"`
	NextRetry *time.Time    `json:"next_retry,omitempty"`
}

// TaskRetryEvaluator applies retry policy to task failures and determines
// the appropriate action: retry, escalate to intervention, or abandon.
type TaskRetryEvaluator struct {
	policy RetryPolicy
}

func NewTaskRetryEvaluator(policy RetryPolicy) *TaskRetryEvaluator {
	return &TaskRetryEvaluator{policy: policy}
}

// Evaluate determines the retry decision for a failed task.
func (e *TaskRetryEvaluator) Evaluate(task *model.Task, err error) RetryRecord {
	record := RetryRecord{
		TaskID:    task.ID,
		Attempts:  task.Attempts,
		LastError: errString(err),
	}

	if !IsRetryable(err) {
		record.Decision = RetryDecisionIntervene
		return record
	}

	if !e.policy.ShouldRetry(task.Attempts, err) {
		record.Decision = RetryDecisionIntervene
		return record
	}

	backoff := e.policy.BackoffFor(task.Attempts - 1)
	next := time.Now().UTC().Add(backoff)
	record.Decision = RetryDecisionRetry
	record.NextRetry = &next
	return record
}

// EvaluateOperation determines the overall retry decision for a failed operation
// based on its task states.
func (e *TaskRetryEvaluator) EvaluateOperation(op *model.Operation) RetryDecision {
	if !op.HasFailedTasks() {
		return RetryDecisionRetry
	}

	hasRetryable := false
	for _, t := range op.Tasks {
		if t.Status != model.TaskFailed {
			continue
		}

		err := taskError(t)
		if !IsRetryable(err) {
			return RetryDecisionIntervene
		}

		if e.policy.ShouldRetry(t.Attempts, err) {
			hasRetryable = true
		}
	}

	if hasRetryable {
		return RetryDecisionRetry
	}

	return RetryDecisionIntervene
}

// IsOperationTimedOut returns true if the operation has exceeded its timeout.
func (e *TaskRetryEvaluator) IsOperationTimedOut(op *model.Operation) bool {
	if e.policy.OperationTimeout == 0 || op.StartedAt == nil {
		return false
	}
	return time.Since(*op.StartedAt) > e.policy.OperationTimeout
}

// IsTaskTimedOut returns true if the task has exceeded the per-task timeout.
func (e *TaskRetryEvaluator) IsTaskTimedOut(task *model.Task) bool {
	if e.policy.TaskTimeout == 0 || task.StartedAt == nil {
		return false
	}
	return time.Since(*task.StartedAt) > e.policy.TaskTimeout
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func taskError(t model.Task) error {
	if t.Error == "" {
		return nil
	}
	return fmt.Errorf("%s", t.Error)
}
