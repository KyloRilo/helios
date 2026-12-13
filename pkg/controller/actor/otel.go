package actor

import (
	"context"
	"fmt"
	"net/http"

	"go.opentelemetry.io/otel"
	bridgeOT "go.opentelemetry.io/otel/bridge/opentracing"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	promExporter "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/opentracing/opentracing-go"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type OtelConfig struct {
	ServiceName  string
	OTLPEndpoint string
	MetricsPort  int
}

type otelProviders struct {
	MeterProvider  metric.MeterProvider
	TracerProvider *sdktrace.TracerProvider
}

func initOtel(ctx context.Context, cfg OtelConfig) (*otelProviders, error) {
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceNameKey.String(cfg.ServiceName),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("otel resource: %w", err)
	}

	// --- Metrics: Prometheus reader + optional OTLP exporter ---
	promExp, err := promExporter.New()
	if err != nil {
		return nil, fmt.Errorf("prometheus exporter: %w", err)
	}

	meterOpts := []sdkmetric.Option{
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(promExp.Reader),
	}

	if cfg.OTLPEndpoint != "" {
		otlpMetric, err := otlpmetricgrpc.New(ctx,
			otlpmetricgrpc.WithEndpoint(cfg.OTLPEndpoint),
			otlpmetricgrpc.WithInsecure(),
		)
		if err != nil {
			return nil, fmt.Errorf("otlp metric exporter: %w", err)
		}
		meterOpts = append(meterOpts, sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(otlpMetric),
		))
	}

	mp := sdkmetric.NewMeterProvider(meterOpts...)
	otel.SetMeterProvider(mp)

	// Serve Prometheus scrape endpoint
	port := cfg.MetricsPort
	if port == 0 {
		port = 2222
	}
	mux := http.NewServeMux()
	mux.Handle("/", promhttp.Handler())
	go func() {
		_ = http.ListenAndServe(fmt.Sprintf(":%d", port), mux)
	}()

	// --- Traces: OTLP exporter (if endpoint configured) ---
	var tp *sdktrace.TracerProvider
	if cfg.OTLPEndpoint != "" {
		traceExp, err := otlptracegrpc.New(ctx,
			otlptracegrpc.WithEndpoint(cfg.OTLPEndpoint),
			otlptracegrpc.WithInsecure(),
		)
		if err != nil {
			return nil, fmt.Errorf("otlp trace exporter: %w", err)
		}
		tp = sdktrace.NewTracerProvider(
			sdktrace.WithResource(res),
			sdktrace.WithBatcher(traceExp),
		)
		otel.SetTracerProvider(tp)

		// Bridge OpenTracing → OTel so Proto.Actor's tracing middleware emits OTel spans
		bridge := bridgeOT.NewBridgeTracer()
		bridge.SetOpenTelemetryTracer(tp.Tracer("protoactor-bridge"))
		opentracing.SetGlobalTracer(bridge)
	}

	return &otelProviders{
		MeterProvider:  mp,
		TracerProvider: tp,
	}, nil
}
