package telemetry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"stackyrd/config"
	"stackyrd/pkg/logger"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// InitTracing configures the global OpenTelemetry tracer and logger providers
// from the tracing.* config section. It is a no-op when tracing is disabled.
// The returned function flushes pending telemetry and must be called on
// shutdown.
func InitTracing(ctx context.Context, cfg *config.Config, log *logger.Logger) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }
	if cfg == nil || !cfg.Tracing.Enabled {
		logger.SetOTelSink(nil)
		return noop, nil
	}

	endpoint := strings.TrimSpace(cfg.Tracing.Endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("tracing.endpoint is empty")
	}

	serviceName := strings.TrimSpace(cfg.Tracing.ServiceName)
	if serviceName == "" {
		serviceName = strings.TrimSpace(cfg.App.Name)
	}
	if serviceName == "" {
		serviceName = "stackyrd"
	}

	ratio := cfg.Tracing.SampleRatio
	if ratio <= 0 {
		ratio = 1
	}
	if ratio > 1 {
		ratio = 1
	}

	attrs := []attribute.KeyValue{
		attribute.String("service.name", serviceName),
		attribute.String("service.version", cfg.App.Version),
		attribute.String("deployment.environment", cfg.App.Env),
	}
	res, resErr := resource.New(ctx, resource.WithAttributes(attrs...), resource.WithHost())
	if resErr != nil {
		res = resource.Default()
		if log != nil {
			log.Warn("Tracing resource fallback to defaults", "error", resErr)
		}
	}

	// Traces
	traceOpts := []otlptracehttp.Option{otlptracehttp.WithEndpoint(endpoint)}
	if cfg.Tracing.Insecure {
		traceOpts = append(traceOpts, otlptracehttp.WithInsecure())
	}
	traceExporter, err := otlptracehttp.New(ctx, traceOpts...)
	if err != nil {
		return nil, fmt.Errorf("create otlp trace exporter: %w", err)
	}

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(traceExporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	// Logs — every pkg/logger entry is mirrored to OTLP with trace correlation.
	var loggerProvider *sdklog.LoggerProvider
	if cfg.Tracing.LogsEnabled {
		logOpts := []otlploghttp.Option{otlploghttp.WithEndpoint(endpoint)}
		if cfg.Tracing.Insecure {
			logOpts = append(logOpts, otlploghttp.WithInsecure())
		}
		logExporter, lerr := otlploghttp.New(ctx, logOpts...)
		if lerr != nil {
			_ = tp.Shutdown(ctx)
			return nil, fmt.Errorf("create otlp log exporter: %w", lerr)
		}

		loggerProvider = sdklog.NewLoggerProvider(
			sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter)),
			sdklog.WithResource(res),
		)
		global.SetLoggerProvider(loggerProvider)
		otelLogger := loggerProvider.Logger("stackyrd")
		logger.SetOTelSink(func(ctx context.Context, level, msg string, emitErr error, keyvals []any) {
			emitOTelLog(ctx, otelLogger, level, msg, emitErr, keyvals)
		})
	} else {
		logger.SetOTelSink(nil)
	}

	if log != nil {
		log.Info("OpenTelemetry enabled",
			"endpoint", endpoint,
			"service", serviceName,
			"sample_ratio", ratio,
			"logs", cfg.Tracing.LogsEnabled,
		)
	}

	return func(ctx context.Context) error {
		logger.SetOTelSink(nil)
		var errs []error
		if loggerProvider != nil {
			errs = append(errs, loggerProvider.Shutdown(ctx))
		}
		errs = append(errs, tp.Shutdown(ctx))
		return errors.Join(errs...)
	}, nil
}

func emitOTelLog(ctx context.Context, l otellog.Logger, level, msg string, err error, keyvals []any) {
	var rec otellog.Record
	now := time.Now()
	rec.SetTimestamp(now)
	rec.SetObservedTimestamp(now)
	rec.SetSeverity(severityFor(level))
	rec.SetSeverityText(strings.ToUpper(level))
	rec.SetBody(otellog.StringValue(msg))

	attrs := make([]otellog.KeyValue, 0, len(keyvals)/2+4)
	for i := 0; i+1 < len(keyvals); i += 2 {
		key, ok := keyvals[i].(string)
		if !ok {
			key = fmt.Sprintf("%v", keyvals[i])
		}
		attrs = append(attrs, otellog.KeyValue{Key: key, Value: toLogValue(keyvals[i+1])})
	}
	if err != nil {
		attrs = append(attrs, otellog.String("exception.message", err.Error()))
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		attrs = append(attrs,
			otellog.String("trace_id", sc.TraceID().String()),
			otellog.String("span_id", sc.SpanID().String()),
		)
	}
	rec.AddAttributes(attrs...)
	l.Emit(ctx, rec)
}

func severityFor(level string) otellog.Severity {
	switch strings.ToLower(level) {
	case "debug":
		return otellog.SeverityDebug
	case "info":
		return otellog.SeverityInfo
	case "warn", "warning":
		return otellog.SeverityWarn
	case "error":
		return otellog.SeverityError
	case "fatal":
		return otellog.SeverityFatal
	default:
		return otellog.SeverityUndefined
	}
}

func toLogValue(v any) otellog.Value {
	switch x := v.(type) {
	case nil:
		return otellog.StringValue("")
	case string:
		return otellog.StringValue(x)
	case bool:
		return otellog.BoolValue(x)
	case int:
		return otellog.Int64Value(int64(x))
	case int8:
		return otellog.Int64Value(int64(x))
	case int16:
		return otellog.Int64Value(int64(x))
	case int32:
		return otellog.Int64Value(int64(x))
	case int64:
		return otellog.Int64Value(x)
	case uint:
		return otellog.Int64Value(int64(x))
	case uint8:
		return otellog.Int64Value(int64(x))
	case uint16:
		return otellog.Int64Value(int64(x))
	case uint32:
		return otellog.Int64Value(int64(x))
	case uint64:
		return otellog.StringValue(fmt.Sprintf("%d", x))
	case float32:
		return otellog.Float64Value(float64(x))
	case float64:
		return otellog.Float64Value(x)
	case error:
		return otellog.StringValue(x.Error())
	case time.Duration:
		return otellog.StringValue(x.String())
	case time.Time:
		return otellog.StringValue(x.Format(time.RFC3339))
	default:
		return otellog.StringValue(fmt.Sprintf("%v", x))
	}
}
