package infra

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRetentionMetricsNilSafe(t *testing.T) {
	var metrics *RetentionMetrics
	metrics.RecordPrune("prod", 1, 2, 3, false)
	metrics.RecordPrune("prod", 0, 0, 3, true)
}

func TestRetentionMetricsExportsPruneActivityAndFailures(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	metrics := NewRetentionMetrics(provider)
	if !metrics.InstrumentsInitialized() {
		t.Fatal("retention instruments were not initialized")
	}

	metrics.RecordPrune("prod", 2, 5, 10, false)
	metrics.RecordPrune("prod", 0, 5, 10, true)

	var resource metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resource); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	got := collectRetentionMetrics(resource)
	if got["helios.desired_state.revisions_pruned"] != 2 {
		t.Fatalf("pruned metric = %v, want 2", got)
	}
	if got["helios.desired_state.prune_failures"] != 1 {
		t.Fatalf("failure metric = %v, want 1", got)
	}
	if got["helios.desired_state.retained_revisions"] != 5 {
		t.Fatalf("retained metric = %v, want 5", got)
	}
	if got["helios.desired_state.configured_retention"] != 10 {
		t.Fatalf("configured metric = %v, want 10", got)
	}
}

func TestRetentionMetricsFailureExportsPartialPruneAndGauges(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	metrics := NewRetentionMetrics(provider)

	metrics.RecordPrune("prod", 2, 5, 10, true)

	var resource metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resource); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	got := collectRetentionMetrics(resource)
	if got["helios.desired_state.revisions_pruned"] != 2 {
		t.Fatalf("pruned metric = %v, want 2", got)
	}
	if got["helios.desired_state.prune_failures"] != 1 {
		t.Fatalf("failure metric = %v, want 1", got)
	}
	if got["helios.desired_state.retained_revisions"] != 5 {
		t.Fatalf("retained metric = %v, want 5", got)
	}
	if got["helios.desired_state.configured_retention"] != 10 {
		t.Fatalf("configured metric = %v, want 10", got)
	}
}

func collectRetentionMetrics(resource metricdata.ResourceMetrics) map[string]int64 {
	values := make(map[string]int64)
	for _, scope := range resource.ScopeMetrics {
		for _, metric := range scope.Metrics {
			switch data := metric.Data.(type) {
			case metricdata.Sum[int64]:
				for _, point := range data.DataPoints {
					if metricAttribute(point.Attributes, "cluster") == "prod" {
						values[metric.Name] = point.Value
					}
				}
			case metricdata.Gauge[int64]:
				for _, point := range data.DataPoints {
					if metricAttribute(point.Attributes, "cluster") == "prod" {
						values[metric.Name] = point.Value
					}
				}
			}
		}
	}
	return values
}

func metricAttribute(attrs attribute.Set, key string) string {
	value, ok := attrs.Value(attribute.Key(key))
	if !ok {
		return ""
	}
	return value.AsString()
}
