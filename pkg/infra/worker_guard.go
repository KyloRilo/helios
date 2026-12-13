package infra

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ErrStaleToken indicates the fencing token is older than the current generation.
var ErrStaleToken = fmt.Errorf("stale fencing token")

// ErrCoordinatorLost indicates the worker has lost contact with its coordinator.
var ErrCoordinatorLost = fmt.Errorf("coordinator lost")

// ErrNoCoordinator indicates no coordinator generation has been established.
var ErrNoCoordinator = fmt.Errorf("no coordinator established")

// TaskRequest represents an incoming task from the coordinator. The worker
// validates the fencing token before accepting execution.
type TaskRequest struct {
	TaskID       string `json:"task_id"`
	OperationID  string `json:"operation_id"`
	ResourceName string `json:"resource_name"`
	Action       string `json:"action"`
	FencingToken uint64 `json:"fencing_token"`
}

// TaskResult represents the outcome of a task execution. The fencing token
// must match the current coordinator generation to be accepted.
type TaskResult struct {
	TaskID       string `json:"task_id"`
	OperationID  string `json:"operation_id"`
	ResourceName string `json:"resource_name"`
	FencingToken uint64 `json:"fencing_token"`
	Success      bool   `json:"success"`
	ProviderID   string `json:"provider_id,omitempty"`
	Error        string `json:"error,omitempty"`
}

// WorkerGuard tracks coordinator generation and provides fencing token
// validation for worker task execution. It ensures that:
// - Workers reject tasks from stale coordinator generations
// - In-flight tasks are cancelled when the coordinator is lost
// - Task results from stale generations cannot overwrite current state
type WorkerGuard struct {
	mtx              sync.RWMutex
	currentToken     uint64
	coordinatorID    string
	lastHeartbeat    time.Time
	heartbeatTimeout time.Duration
	activeTasks      map[string]context.CancelFunc // taskID → cancel
}

// WorkerGuardOption configures a WorkerGuard.
type WorkerGuardOption func(*WorkerGuard)

func WithHeartbeatTimeout(d time.Duration) WorkerGuardOption {
	return func(g *WorkerGuard) { g.heartbeatTimeout = d }
}

func NewWorkerGuard(opts ...WorkerGuardOption) *WorkerGuard {
	g := &WorkerGuard{
		heartbeatTimeout: 30 * time.Second,
		activeTasks:      make(map[string]context.CancelFunc),
	}
	for _, opt := range opts {
		opt(g)
	}
	return g
}

// SetCoordinator establishes or updates the coordinator generation. If the
// new token is higher, all in-flight tasks from the previous generation are
// cancelled. Returns an error if the token is stale.
func (g *WorkerGuard) SetCoordinator(coordinatorID string, fencingToken uint64) error {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if fencingToken < g.currentToken {
		return ErrStaleToken
	}

	if fencingToken > g.currentToken {
		g.cancelAllLocked()
	}

	g.coordinatorID = coordinatorID
	g.currentToken = fencingToken
	g.lastHeartbeat = time.Now().UTC()
	return nil
}

// RecordHeartbeat updates the last heartbeat time for the current coordinator.
func (g *WorkerGuard) RecordHeartbeat() {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	g.lastHeartbeat = time.Now().UTC()
}

// IsCoordinatorAlive returns whether the coordinator has been heard from
// within the heartbeat timeout.
func (g *WorkerGuard) IsCoordinatorAlive() bool {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	if g.currentToken == 0 {
		return false
	}
	return time.Since(g.lastHeartbeat) < g.heartbeatTimeout
}

// ValidateRequest checks that an incoming task request uses the current
// fencing token. Returns an error if the token is stale or no coordinator
// has been established.
func (g *WorkerGuard) ValidateRequest(req *TaskRequest) error {
	g.mtx.RLock()
	defer g.mtx.RUnlock()

	if g.currentToken == 0 {
		return ErrNoCoordinator
	}
	if req.FencingToken < g.currentToken {
		return ErrStaleToken
	}
	return nil
}

// ValidateResult checks that a task result uses the current fencing token.
// Results with stale tokens are rejected to prevent overwriting state from
// a newer coordinator generation.
func (g *WorkerGuard) ValidateResult(result *TaskResult) error {
	g.mtx.RLock()
	defer g.mtx.RUnlock()

	if result.FencingToken < g.currentToken {
		return ErrStaleToken
	}
	return nil
}

// AcquireTask registers a task as in-flight and returns a cancellable context.
// The context is cancelled if the coordinator generation changes or the
// coordinator is lost. Returns an error if the fencing token is invalid.
func (g *WorkerGuard) AcquireTask(parent context.Context, req *TaskRequest) (context.Context, error) {
	g.mtx.Lock()
	defer g.mtx.Unlock()

	if g.currentToken == 0 {
		return nil, ErrNoCoordinator
	}
	if req.FencingToken < g.currentToken {
		return nil, ErrStaleToken
	}

	ctx, cancel := context.WithCancel(parent)
	g.activeTasks[req.TaskID] = cancel
	return ctx, nil
}

// ReleaseTask removes a task from the in-flight set. Should be called when
// a task completes (success or failure).
func (g *WorkerGuard) ReleaseTask(taskID string) {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	delete(g.activeTasks, taskID)
}

// CancelAll cancels all in-flight tasks. Called when coordinator loss is
// detected or a new coordinator generation is established.
func (g *WorkerGuard) CancelAll() {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	g.cancelAllLocked()
}

func (g *WorkerGuard) cancelAllLocked() {
	for id, cancel := range g.activeTasks {
		cancel()
		delete(g.activeTasks, id)
	}
}

// ActiveTaskCount returns the number of in-flight tasks.
func (g *WorkerGuard) ActiveTaskCount() int {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return len(g.activeTasks)
}

// CurrentGeneration returns the current fencing token and coordinator ID.
func (g *WorkerGuard) CurrentGeneration() (string, uint64) {
	g.mtx.RLock()
	defer g.mtx.RUnlock()
	return g.coordinatorID, g.currentToken
}

// CheckCoordinatorHealth detects coordinator loss and cancels all in-flight
// tasks if the heartbeat timeout has been exceeded. Returns true if the
// coordinator is healthy.
func (g *WorkerGuard) CheckCoordinatorHealth() bool {
	g.mtx.Lock()
	defer g.mtx.Unlock()
	if g.currentToken == 0 {
		return false
	}
	if time.Since(g.lastHeartbeat) >= g.heartbeatTimeout {
		g.cancelAllLocked()
		return false
	}
	return true
}
