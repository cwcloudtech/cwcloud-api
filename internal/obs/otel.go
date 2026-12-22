// Package obs is the observability of the application: the OpenTelemetry traces,
// logs and metrics (OTLP over gRPC, when OTEL_COLLECTOR_ENDPOINT is set) and the
// Prometheus metrics.
//
// The Prometheus metrics are registered straight on the client library rather than
// through the OpenTelemetry exporter, which rewrites the names (it merges the
// repeated underscores): the dashboards rely on the exact ones.
package obs

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"cwcloud-api/internal/logger"
	"cwcloud-api/internal/py"
)

var serviceName = py.Env("CWCLOUD_API_NODE_NAME", "cwcloud-api")

func meter() metric.Meter {
	return otel.Meter(serviceName, metric.WithInstrumentationVersion(py.Env("VERSION", "0.1")))
}

// Setup installs the providers. The returned function flushes and stops them.
func Setup(ctx context.Context) (func(context.Context) error, error) {
	res := resource.NewSchemaless(attribute.String("service.name", serviceName))
	endpoint := os.Getenv("OTEL_COLLECTOR_ENDPOINT")
	if py.IsDisabled(endpoint) {
		otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithResource(res)))
		return func(context.Context) error { return nil }, nil
	}

	topts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint), otlptracegrpc.WithInsecure()}
	mopts := []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(endpoint), otlpmetricgrpc.WithInsecure()}
	lopts := []otlploggrpc.Option{otlploggrpc.WithEndpoint(endpoint), otlploggrpc.WithInsecure()}
	if strings.Contains(endpoint, "://") {
		topts[0], mopts[0], lopts[0] = otlptracegrpc.WithEndpointURL(endpoint), otlpmetricgrpc.WithEndpointURL(endpoint), otlploggrpc.WithEndpointURL(endpoint)
	}
	te, err := otlptracegrpc.New(ctx, topts...)
	if err != nil {
		return nil, err
	}
	me, err := otlpmetricgrpc.New(ctx, mopts...)
	if err != nil {
		return nil, err
	}
	le, err := otlploggrpc.New(ctx, lopts...)
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithBatcher(te))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(sdkmetric.NewPeriodicReader(me, sdkmetric.WithInterval(5*time.Second))))
	lp := sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(le)))
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	global.SetLoggerProvider(lp)
	logger.EnableOTLP()
	return func(ctx context.Context) error {
		return errors.Join(tp.Shutdown(ctx), mp.Shutdown(ctx), lp.Shutdown(ctx))
	}, nil
}

// Span starts the span "prefix-method[-action]", in lower case.
func Span(ctx context.Context, prefix, method, action string) (context.Context, trace.Span) {
	return otel.Tracer("cwcloud-api").Start(ctx, SpanName(prefix, method, action))
}

// SpanName is the name used by Span.
func SpanName(prefix, method, action string) string {
	name := prefix + "-" + method
	if action != "" && !strings.EqualFold(action, "unknown") && !strings.EqualFold(action, method) {
		name += "-" + action
	}
	return strings.ToLower(name)
}
