# Logging Guide

stackyrd uses `pkg/logger` for structured logging.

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
  static: false                  # mirror all logs to a single never-rotated stackyrd.log
  rotation: "daily"              # none | daily | size (size also splits at max_size_mb)
  max_size_mb: 100               # rotate when the current file reaches this size (rotation: size)
  max_files: 7
  compress: true
```

- `rotation: daily` — one file per day, `stackyrd.log.YYYY-MM-DD`, shifted through `max_files` numbered archives (`.1.`, `.2.`, ...).
- `rotation: size` — dated files that additionally rotate when the current file reaches `max_size_mb` (numbered archives per day).
- `rotation: none` — no rotated files; requires `static: true`.
- `static: true` — additionally mirrors every log line into a single, never-rotated `stackyrd.log` file (always present, unbounded). Combine with any rotation mode; set `rotation: none` for static-only logging.

Files are written as `logs/stackyrd.log.YYYY-MM-DD` (JSON lines) and rotated per `log.rotation` (daily by default). The logger auto-attaches the file writer in `internal/server/server.go` right after infrastructure init and `Dependencies.Seal()` via `logger.AddWriter()`, so it works in both console and TUI (`quiet`) modes. Requires `log.enabled: true`; the file is created on first write.

## Log Export (OTLP)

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

`pkg/telemetry.InitTracing` installs a log provider and registers a sink on `pkg/logger`; every `Info/Debug/Warn/Error/Fatal` call is mirrored as an exported log record with mapped severity. Use `logger.WithContext(ctx)` (the logger middleware does this automatically) so `trace_id` and `span_id` are attached to exported records. When tracing is disabled, the sink is a no-op and console/file output is unchanged.

The config file watcher is disabled when the config was loaded with `--config-url`, so remote config is never overwritten by a local `config.yaml`.

## Hot Reload

On a local filesystem load, `config.yaml` is watched for file changes. Changes are re-read, the cached config and `/api/v1/config` are refreshed, and the event is logged as `Configuration hot-reloaded`. Middleware and services are wired at boot, so restart for wiring changes.
