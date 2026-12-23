package infra

import (
	"context"
	"log"
	"time"

	"github.com/KyloRilo/helios/pkg/secret"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const meterName = "helios/infra"
const tracerName = "helios/infra"

// Metrics holds the OTel instruments for reconciliation and operation lifecycle.
type Metrics struct {
	// Operation metrics
	opCount    metric.Int64Counter
	opDuration metric.Float64Histogram
	opActive   metric.Int64UpDownCounter

	// Reconciliation metrics
	reconcileCount    metric.Int64Counter
	reconcileDuration metric.Float64Histogram
	reconcileErrors   metric.Int64Counter

	// Contention metrics
	opQueued metric.Int64UpDownCounter

	tracer   trace.Tracer
	redactor *secret.Redactor
}

// MetricsOption configures metric/trace redaction.
type MetricsOption func(*Metrics)

// WithMetricsRedactor redacts configured values and common secret-shaped
// attributes before they reach metrics or traces.
func WithMetricsRedactor(redactor *secret.Redactor) MetricsOption {
	return func(m *Metrics) {
		m.redactor = redactor
	}
}

// NewMetrics creates a Metrics using the global OTel meter/tracer providers.
func NewMetrics(opts ...MetricsOption) *Metrics {
	meter := otel.Meter(meterName)
	m := &Metrics{
		tracer: otel.Tracer(tracerName),
	}
	for _, opt := range opts {
		opt(m)
	}
	if m.redactor == nil {
		m.redactor = secret.NewRedactor()
	}

	var err error
	m.opCount, err = meter.Int64Counter("helios.operation.count",
		metric.WithDescription("Total operations by type and outcome"))
	if err != nil {
		log.Printf("metrics: operation count: %v", err)
	}

	m.opDuration, err = meter.Float64Histogram("helios.operation.duration_seconds",
		metric.WithDescription("Operation duration in seconds"),
		metric.WithExplicitBucketBoundaries(0.1, 0.5, 1, 5, 10, 30, 60, 120, 300))
	if err != nil {
		log.Printf("metrics: operation duration: %v", err)
	}

	m.opActive, err = meter.Int64UpDownCounter("helios.operation.active",
		metric.WithDescription("Currently active operations"))
	if err != nil {
		log.Printf("metrics: operation active: %v", err)
	}

	m.reconcileCount, err = meter.Int64Counter("helios.reconcile.count",
		metric.WithDescription("Total reconciliation runs"))
	if err != nil {
		log.Printf("metrics: reconcile count: %v", err)
	}

	m.reconcileDuration, err = meter.Float64Histogram("helios.reconcile.duration_seconds",
		metric.WithDescription("Reconciliation duration in seconds"),
		metric.WithExplicitBucketBoundaries(0.01, 0.05, 0.1, 0.5, 1, 5, 10))
	if err != nil {
		log.Printf("metrics: reconcile duration: %v", err)
	}

	m.reconcileErrors, err = meter.Int64Counter("helios.reconcile.errors",
		metric.WithDescription("Reconciliation errors"))
	if err != nil {
		log.Printf("metrics: reconcile errors: %v", err)
	}

	m.opQueued, err = meter.Int64UpDownCounter("helios.operation.queued",
		metric.WithDescription("Queued operations waiting for cluster lock"))
	if err != nil {
		log.Printf("metrics: operation queued: %v", err)
	}

	return m
}

func (m *Metrics) redactorOrDefault() *secret.Redactor {
	if m != nil && m.redactor != nil {
		return m.redactor
	}
	return secret.NewRedactor()
}

func (m *Metrics) attr(key, value string) attribute.KeyValue {
	return attribute.String(key, m.redactorOrDefault().Redact(value))
}

// RecordOperationStart records the start of an operation.
func (m *Metrics) RecordOperationStart(ctx context.Context, cluster, opType, opID, revision string) (context.Context, trace.Span) {
	if m == nil {
		return ctx, noopSpan()
	}

	attrs := []attribute.KeyValue{
		m.attr("cluster", cluster),
		m.attr("operation.type", opType),
		m.attr("operation.id", opID),
	}
	if revision != "" {
		attrs = append(attrs, m.attr("revision", revision))
	}

	m.opActive.Add(ctx, 1, metric.WithAttributes(attrs...))

	ctx, span := m.tracer.Start(ctx, "operation.execute",
		trace.WithAttributes(attrs...),
		trace.WithSpanKind(trace.SpanKindInternal))

	return ctx, span
}

// RecordOperationEnd records the completion of an operation.
func (m *Metrics) RecordOperationEnd(ctx context.Context, cluster, opType, outcome string, duration time.Duration) {
	if m == nil {
		return
	}

	attrs := []attribute.KeyValue{
		m.attr("cluster", cluster),
		m.attr("operation.type", opType),
		m.attr("outcome", outcome),
	}

	m.opCount.Add(ctx, 1, metric.WithAttributes(attrs...))
	m.opDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))
	m.opActive.Add(ctx, -1, metric.WithAttributes(
		m.attr("cluster", cluster),
		m.attr("operation.type", opType),
	))
}

// RecordReconcile records a reconciliation run.
func (m *Metrics) RecordReconcile(ctx context.Context, cluster string, duration time.Duration, convergenceStatus string, err error) {
	if m == nil {
		return
	}

	attrs := []attribute.KeyValue{
		m.attr("cluster", cluster),
		m.attr("convergence", convergenceStatus),
	}

	m.reconcileCount.Add(ctx, 1, metric.WithAttributes(attrs...))
	m.reconcileDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))
	if err != nil {
		m.reconcileErrors.Add(ctx, 1, metric.WithAttributes(attrs...))
	}
}

// RecordQueuedOp increments the queued operations gauge.
func (m *Metrics) RecordQueuedOp(ctx context.Context, cluster string) {
	if m == nil {
		return
	}
	m.opQueued.Add(ctx, 1, metric.WithAttributes(m.attr("cluster", cluster)))
}

// RecordDequeuedOp decrements the queued operations gauge.
func (m *Metrics) RecordDequeuedOp(ctx context.Context, cluster string) {
	if m == nil {
		return
	}
	m.opQueued.Add(ctx, -1, metric.WithAttributes(m.attr("cluster", cluster)))
}

// StartTaskSpan starts a trace span for a task within an operation.
func (m *Metrics) StartTaskSpan(ctx context.Context, taskID, resourceName, action string) (context.Context, trace.Span) {
	if m == nil {
		return ctx, noopSpan()
	}

	return m.tracer.Start(ctx, "task.execute",
		trace.WithAttributes(
			m.attr("task.id", taskID),
			m.attr("resource", resourceName),
			m.attr("action", action),
		),
		trace.WithSpanKind(trace.SpanKindInternal))
}

func noopSpan() trace.Span {
	return trace.SpanFromContext(context.Background())
}
