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
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/opentracing/opentracing-go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type OtelConfig struct {
	ServiceName  string
	OTLPEndpoint string
	MetricsPort  int
	Telemetry    *TelemetryConfig
}

type otelProviders struct {
	MeterProvider  metric.MeterProvider
	TracerProvider *sdktrace.TracerProvider
	Listener       ListenerState
}

func initOtel(ctx context.Context, cfg OtelConfig) (*otelProviders, error) {
	telemetry := cfg.Telemetry
	if telemetry != nil && telemetry.Mode == TelemetryNoop {
		telemetry.prometheus()
		return &otelProviders{
			MeterProvider: metricnoop.NewMeterProvider(),
			Listener:      ListenerState{},
		}, nil
	}

	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceNameKey.String(cfg.ServiceName),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("otel resource: %w", err)
	}

	// A supplied TelemetryConfig selects an isolated registry/gatherer and
	// avoids touching the process-wide OTel/Prometheus globals. A nil config is
	// the production path and keeps the existing global behavior.
	registerer := prometheus.Registerer(prometheus.DefaultRegisterer)
	gatherer := prometheus.Gatherer(prometheus.DefaultGatherer)
	if telemetry != nil {
		registerer = telemetry.Registerer
		if registerer == nil {
			registerer = prometheus.NewRegistry()
		}
		gatherer = telemetry.Gatherer
		if gatherer == nil {
			if g, ok := registerer.(prometheus.Gatherer); ok {
				gatherer = g
			} else {
				gatherer = prometheus.NewRegistry()
			}
		}
		telemetry.Gatherer = gatherer
	}

	// --- Metrics: Prometheus reader + optional OTLP exporter ---
	exporterOpts := []promExporter.Option{}
	if registerer != nil {
		exporterOpts = append(exporterOpts, promExporter.WithRegisterer(registerer))
	}
	promExp, err := promExporter.New(exporterOpts...)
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
	if telemetry == nil {
		otel.SetMeterProvider(mp)
	}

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
		if telemetry == nil {
			otel.SetTracerProvider(tp)
		}

		// Bridge OpenTracing → OTel so Proto.Actor's tracing middleware emits OTel spans
		bridge := bridgeOT.NewBridgeTracer()
		bridge.SetOpenTelemetryTracer(tp.Tracer("protoactor-bridge"))
		if telemetry == nil {
			opentracing.SetGlobalTracer(bridge)
		}
	}

	// Serve Prometheus scrape endpoint. The default path preserves production
	// behavior; a listener error is surfaced instead of being discarded.
	port := cfg.MetricsPort
	if port == 0 {
		port = 2222
	}
	addr := fmt.Sprintf(":%d", port)
	mux := http.NewServeMux()
	mux.Handle("/", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{}))
	ln, err := telemetry.listen(addr)
	if err != nil {
		listener := ListenerState{Started: false, Addr: addr, Err: err}
		telemetry.listenerObserver(listener)
		return nil, fmt.Errorf("metrics listener %s: %w", addr, err)
	}
	listener := ListenerState{Started: true, Addr: addr}
	telemetry.listenerObserver(listener)
	go func() {
		serveErr := http.Serve(ln, mux)
		telemetry.listenerObserver(ListenerState{Started: false, Addr: addr, Err: serveErr})
	}()

	return &otelProviders{
		MeterProvider:  mp,
		TracerProvider: tp,
		Listener:       listener,
	}, nil
}
