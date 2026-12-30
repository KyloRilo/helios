package infra

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// WorkerObserver records low-cardinality worker-fencing events. Implementations
// must never attach operation, task, worker, coordinator, or result IDs.
type WorkerObserver interface {
	RecordWorkerEvent(event, reason, outcome string)
}

type WorkerObserverFunc func(event, reason, outcome string)

func (f WorkerObserverFunc) RecordWorkerEvent(event, reason, outcome string) {
	f(event, reason, outcome)
}

type noopWorkerObserver struct{}

func (noopWorkerObserver) RecordWorkerEvent(string, string, string) {}

type WorkerFencingMetrics struct {
	counter metric.Int64Counter
}

func NewWorkerFencingMetrics(meter metric.MeterProvider) *WorkerFencingMetrics {
	m := &WorkerFencingMetrics{}
	if meter == nil {
		return m
	}
	counter, err := meter.Meter("helios/worker").Int64Counter(
		"helios.worker.fencing.events",
		metric.WithDescription("Worker fencing and coordinator-loss events by bounded reason/outcome."),
	)
	if err != nil {
		return m
	}
	m.counter = counter
	return m
}

func (m *WorkerFencingMetrics) RecordWorkerEvent(event, reason, outcome string) {
	if m == nil || m.counter == nil {
		return
	}
	m.counter.Add(context.Background(), 1,
		metric.WithAttributes(
			attribute.String("event", boundedWorkerLabel(event)),
			attribute.String("reason", boundedWorkerLabel(reason)),
			attribute.String("outcome", boundedWorkerLabel(outcome)),
		))
}

func boundedWorkerLabel(value string) string {
	switch value {
	case "establish", "heartbeat", "dispatch", "result", "loss", "checkpoint", "observation", "auth":
		return value
	case "accepted", "rejected", "replayed", "canceled", "unknown", "completed_unreported", "recorded", "acknowledged":
		return value
	case "stale_generation", "future_generation", "unknown_coordinator", "invalid_proof", "invalid_identity", "invalid_sequence", "fingerprint_conflict", "task_conflict", "missing_operation", "conflicting_result", "no_coordinator", "lost":
		return value
	case "":
		return "none"
	default:
		return "other"
	}
}

// RecordingWorkerObserver is a concurrency-safe test observer.
type RecordingWorkerObserver struct {
	mu     sync.Mutex
	events []WorkerObservedEvent
}

type WorkerObservedEvent struct {
	Event   string
	Reason  string
	Outcome string
}

func (r *RecordingWorkerObserver) RecordWorkerEvent(event, reason, outcome string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, WorkerObservedEvent{Event: event, Reason: reason, Outcome: outcome})
}

func (r *RecordingWorkerObserver) Events() []WorkerObservedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]WorkerObservedEvent(nil), r.events...)
}
