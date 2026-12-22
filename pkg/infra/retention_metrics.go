package infra

import (
	"context"
	"log"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// RetentionMetrics holds nil-safe OTel instruments for desired-state revision
// retention. It is constructed through the supplied meter provider; normal and
// bootstrap leader construction wire it to the Proto.Actor provider.
type RetentionMetrics struct {
	pruned     metric.Int64Counter
	failures   metric.Int64Counter
	retained   metric.Int64Gauge
	configured metric.Int64Gauge
}

func NewRetentionMetrics(provider metric.MeterProvider) *RetentionMetrics {
	if provider == nil {
		provider = otel.GetMeterProvider()
	}
	meter := provider.Meter(meterName)
	m := &RetentionMetrics{}

	var err error
	m.pruned, err = meter.Int64Counter("helios.desired_state.revisions_pruned",
		metric.WithDescription("Total desired-state revision snapshots pruned"))
	if err != nil {
		log.Printf("metrics: desired-state pruned revisions: %v", err)
	}
	m.failures, err = meter.Int64Counter("helios.desired_state.prune_failures",
		metric.WithDescription("Total desired-state retention failures"))
	if err != nil {
		log.Printf("metrics: desired-state prune failures: %v", err)
	}
	m.retained, err = meter.Int64Gauge("helios.desired_state.retained_revisions",
		metric.WithDescription("Current desired-state revision snapshots retained"))
	if err != nil {
		log.Printf("metrics: desired-state retained revisions: %v", err)
	}
	m.configured, err = meter.Int64Gauge("helios.desired_state.configured_retention",
		metric.WithDescription("Configured desired-state revision retention"))
	if err != nil {
		log.Printf("metrics: desired-state configured retention: %v", err)
	}
	return m
}

// RecordPrune records a completed (or failed) retention pass. All methods are
// safe on a nil receiver so callers can wire metrics opportunistically.
func (m *RetentionMetrics) RecordPrune(cluster string, pruned, retained, configured int, failed bool) {
	if m == nil {
		return
	}
	ctx := context.Background()
	attrs := metric.WithAttributes(attribute.String("cluster", cluster))
	if failed {
		if m.failures != nil {
			m.failures.Add(ctx, 1, attrs)
		}
		return
	}
	if m.pruned != nil {
		m.pruned.Add(ctx, int64(pruned), attrs)
	}
	if m.retained != nil {
		m.retained.Record(ctx, int64(retained), attrs)
	}
	if m.configured != nil {
		m.configured.Record(ctx, int64(configured), attrs)
	}
}

func (m *RetentionMetrics) InstrumentsInitialized() bool {
	return m != nil && m.pruned != nil && m.failures != nil && m.retained != nil && m.configured != nil
}
