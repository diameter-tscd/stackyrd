package middleware

import (
	"net/http"

	"stackyrd/config"
	"stackyrd/pkg/logger"

	"github.com/labstack/echo/v4"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func init() {
	RegisterMiddlewareWithOrder("tracing", 5, func(cfg *config.Config, log *logger.Logger) (echo.MiddlewareFunc, error) {
		if !cfg.Tracing.Enabled {
			return nil, nil
		}
		return Tracing(), nil
	})
}

// Tracing starts a server span for every request, extracts W3C trace context
// from incoming headers, and echoes the trace id in X-Trace-ID.
func Tracing() echo.MiddlewareFunc {
	tracer := otel.Tracer("stackyrd/http")
	propagator := otel.GetTextMapPropagator()

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			req := c.Request()
			ctx := propagator.Extract(req.Context(), propagation.HeaderCarrier(req.Header))

			route := c.Path()
			if route == "" {
				route = req.URL.Path
			}

			ctx, span := tracer.Start(ctx, req.Method+" "+route,
				trace.WithSpanKind(trace.SpanKindServer),
				trace.WithAttributes(
					attribute.String("http.method", req.Method),
					attribute.String("http.route", route),
					attribute.String("http.target", req.URL.RequestURI()),
					attribute.String("http.user_agent", req.UserAgent()),
					attribute.String("net.peer.ip", c.RealIP()),
				),
			)
			defer span.End()

			if sc := span.SpanContext(); sc.IsValid() {
				c.Response().Header().Set("X-Trace-ID", sc.TraceID().String())
			}

			c.SetRequest(req.WithContext(ctx))
			err := next(c)

			status := c.Response().Status
			span.SetAttributes(attribute.Int("http.status_code", status))
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			} else if status >= http.StatusInternalServerError {
				span.SetStatus(codes.Error, http.StatusText(status))
			} else {
				span.SetStatus(codes.Ok, "")
			}
			return err
		}
	}
}
