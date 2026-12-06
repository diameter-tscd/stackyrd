# Logging Guide

stackyrd uses `pkg/logger` – a zerolog wrapper.

## Creating a Logger

```go
import "stackyrd/pkg/logger"

cfg := logger.LoggerConfig{Debug: true}
log := logger.NewWithConfig(cfg)
```

## Logging

```go
log.Info("message", "key", "value")
log.Debug("debug message")
log.Error(err).Msg("operation failed")
```

## Output

Console is enabled by default. Switch format:

```go
cfg := logger.OutputConfig{
    ConsoleFormat: "json",  // "fancy" | "simple" | "json"
    Colors:        false,
}
log = logger.NewWithConfig(cfg)
```

## File Logging

File logging is handled by `pkg/infrastructure/logfile` (`logfile` component). Enabled via `config.yaml`:

```yaml
log:
  enabled: true
  path: "logs"
  filename: "stackyrd.log"
  max_files: 7
  compress: true
```

Files are written as `logs/stackyrd.log.YYYY-MM-DD` (JSON lines). The logger auto-attaches the file writer in `internal/server/server.go` right after infrastructure init and `Dependencies.Seal()` via `logger.AddWriter()`, so it works in both console and TUI (`quiet`) modes. Requires `log.enabled: true`; the file is created on first write and rotated daily.

## OpenTelemetry Logs

Logs can be exported over OTLP/HTTP alongside traces. Enable it in `config.yaml`:

```yaml
tracing:
  enabled: true
  endpoint: "localhost:4318"   # OTLP HTTP collector
  insecure: true               # plaintext HTTP (local collector)
  sample_ratio: 1.0
  service_name: ""             # defaults to app.name
  logs_enabled: true
```

`pkg/telemetry.InitTracing` installs an OTel `LoggerProvider` and registers a sink on `pkg/logger`; every `Info/Debug/Warn/Error/Fatal` call is mirrored as an OTel log record with mapped severity. Use `logger.WithContext(ctx)` (the logger middleware does this automatically) so `trace_id` and `span_id` are attached to exported records. When tracing is disabled, the sink is a no-op and console/file output is unchanged.

The config file watcher is disabled when the config was loaded with `--config-url`, so remote config is never overwritten by a local `config.yaml`.

## Hot Reload

On a local filesystem load, `config.yaml` is watched with fsnotify. Changes are re-read, the cached config and `/api/v1/config` are refreshed, and the event is logged as `Configuration hot-reloaded`. Middleware and services are wired at boot, so restart for wiring changes.
