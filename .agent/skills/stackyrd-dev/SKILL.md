---
name: stackyrd-dev
description: >
  Development skill for the stackyrd Go framework — Echo v4 modular service
  framework with auto-discovered services, middleware, infrastructure components,
  dependency injection, TUI boot dashboard, OpenTelemetry tracing, and an MCP
  server. Trigger whenever the user works on this codebase: adding or modifying
  Go services, middleware, infrastructure components, config, tests; running
  build/test/dev commands; touching config.yaml, cmd/app, config/, internal/, or
  pkg/ (except assets/embed); mentioning stackyrd, RegisterService,
  RegisterServiceWithDeps, MiddlewareFactory, InfrastructureComponent,
  RouteRegistrar, Dependencies, InfraInitManager, TUI, or MCP. Even if the user
  does not name the skill explicitly, apply it for any stackyrd framework task.
  Embeds the ponytail philosophy: stdlib before deps, one file before three,
  delete before add, no speculative factories or config flags.
---

# stackyrd Dev Guide

## Quick Reference

| Command | What it does |
|---------|-------------|
| `go run cmd/app/main.go` | Run with config.yaml in CWD (`-c URL -port 8080 -env prod -verbose -no-tui`) |
| `go test ./...` | All tests |
| `go test -v ./tests/...` | Integration tests (verbose) |
| `go mod download` | Install dependencies |
| `./scripts/yrd <cmd>` | Run standalone CLI (builds platform binary on demand) |
| `./scripts/yrd init` | Rename project + guided onboarding (build, docker, pkg, swagger) |
| `./scripts/yrd build` | Build server binary to `dist/stackyrd` (garble/UPX/backup, TUI/CLI) |
| `./scripts/yrd service` | Generate a new service module |
| `./scripts/yrd pkg <cmd>` | Install/manage infra packages (install/list/info/remove/upgrade/update) |
| `./scripts/yrd swagger` | Regenerate Swagger docs |
| `./scripts/yrd docker` | Multi-stage Docker build |
| `./scripts/yrd test` | Run `go test` with CI flags (`-race -cover -v`) |
| `./scripts/yrd doctor` | Check config, secrets, ports, and enabled backends |
| `docker compose up` | Dev stack (Redis, PG, Kafka, Mongo, Grafana, MinIO) |

The CLI is a **standalone module** (`scripts/go.mod`, `module github.com/diameter-tscd/stackyrd/scripts`) independent of the main stackyrd module. Subcommands live in `scripts/internal/{init,build,service,pkg,swagger,docker,test,doctor,theme}` with a `Run(args)` entry point; `scripts/main.go` is the dispatcher. `-path <dir>` overrides the auto-detected project root.

## Architecture

```
cmd/app/                    Entry point: flags (-c, -port, -env, -verbose,
                             -no-tui), config loading (file or URL), bootstrap.
cmd/app/main.go             flag parsing + Application bootstrap.
cmd/app/application.go      Init steps: load config → validate → banner → port
                             check → logger → start (TUI or console).
cmd/app/config_manager.go   Config load/validate + CLI overrides (port/env/noTUI).
internal/server/server.go   Boot order: infra async init → deps seal → middleware
                             → infra RouteRegistrar routes → service discovery →
                             routes → Prometheus/Swagger → Echo start.
                             Health endpoints: /livez, /readyz, /health,
                             /health/dependencies, /api/v1/config.
internal/services/modules/  Business logic services, auto-discovered via init().
internal/middleware/         Echo middleware, auto-registered via init() with order.
pkg/infrastructure/         DB clients, message queues, MCP server, async init.
pkg/registry/               Service factory registry + Dependencies DI container.
pkg/interfaces/             Service interface (Name, Enabled, RegisterRoutes, Get).
pkg/cache/                  In-memory cache with TTL.
pkg/resilience/             Circuit breaker, retry, timeout.
pkg/utils/                  Utilities (system, HTTP, IO, date, numeric, broadcast).
pkg/tui/                    Bubbletea TUI: boot sequence + live dashboard + themes.
pkg/logger/                 Zerolog structured logger + theme color func.
pkg/metrics/                Prometheus metrics.
pkg/telemetry/              OpenTelemetry tracing init.
pkg/request/                Echo request binding + validation (*ValidationError).
pkg/response/               JSON response helpers (Success/Created/BadRequest/…/TraceError).
pkg/webhook/                Webhook handler.
pkg/websocket/              WebSocket handler.
pkg/batch/                  Batch processing.
pkg/pagination/             Cursor-based pagination.
pkg/testing/                Test helpers/mocks.
config/config.go            Viper-based config: config.yaml → Config struct.
config.yaml                 Repo root; YAML + env overrides (`.` → `_` separator).
```

## Boot Order

```
CLI flags (-c, -port, -env, -no-tui)
  → Load Config (file or URL, with -port/-env overrides)
  → Validate (port 1–65535, env development|production|staging, log.max_files >= 0)
  → Async infra init (InfraInitManager, parallel health checks, 10s timeout each)
  → Populate Dependencies from ComponentRegistry, Seal() (no more Set() after)
  → Middleware ApplyConfig → AutoDiscoverMiddlewares (sorted by order, same-order shuffled)
  → Infra RouteRegistrar routes mounted
  → Service auto-discovery (factories receive Dependencies)
  → Service routes boot under server.services_endpoint (/api/v1)
  → Optional: Prometheus (/metrics), Swagger UI
  → Start Echo server + config hot-reload watcher
  → Graceful shutdown on SIGINT/SIGTERM (Close() all sealed components)
```

## Adding a New Service

One file: `internal/services/modules/{name}_service.go`.

**Service interface** (`pkg/interfaces/service.go`):
```go
type Service interface {
	Name() string
	Enabled() bool
	RegisterRoutes(g *echo.Group)
	Get() any
}
```
`WireName()` and `Endpoints()` are NOT on the interface. Implement them optionally; server.go reads them via type assertion for `ServiceMeta` (MCP/health). Keep names unique — duplicate `RegisterService`/`RegisterServiceWithDeps` names are ignored with a stderr warning.

**Simple service (no deps):**
```go
package modules

import (
	"stackyrd/config"
	"stackyrd/pkg/interfaces"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/registry"
	"stackyrd/pkg/request"
	"stackyrd/pkg/response"

	"github.com/labstack/echo/v4"
)

type XService struct {
	enabled bool
	logger  *logger.Logger
}

func (s *XService) Name() string       { return "X Service" }
func (s *XService) Enabled() bool      { return s.enabled }
func (s *XService) Get() any           { return s }
func (s *XService) WireName() string   { return "x-service" }      // optional
func (s *XService) Endpoints() []string { return []string{"/x"} } // optional

func (s *XService) RegisterRoutes(g *echo.Group) {
	sub := g.Group("/x")
	sub.GET("", s.list)
	sub.POST("", s.create)
}

func (s *XService) list(c echo.Context) error {
	return response.Success(c, []string{"a","b"})
}

func (s *XService) create(c echo.Context) error {
	var item X
	if err := request.Bind(c, &item); err != nil {
		return response.BadRequest(c, "Invalid input")
	}
	return response.Created(c, item)
}

func init() {
	registry.RegisterService("x_service", func(cfg *config.Config, log *logger.Logger) interfaces.Service {
		return &XService{enabled: cfg.Services.IsEnabled("x_service"), logger: log}
	})
}
```

**Service with infrastructure dependency** (use `RegisterServiceWithDeps` + typed getters):
```go
func init() {
	registry.RegisterServiceWithDeps("x_service", func(cfg *config.Config, log *logger.Logger, deps *registry.Dependencies) interfaces.Service {
		helper := registry.NewServiceHelper(cfg, log, deps)
		if !helper.IsServiceEnabled("x_service") {
			return nil
		}
		pg := deps.Postgres()   // *infrastructure.PostgresConnectionManager or nil
		if !helper.RequireDependency("Postgres", pg != nil) {
			return nil
		}
		db, ok := pg.GetDefaultConnection()
		if !ok {
			return nil
		}
		return NewXService(db, true, log)
	})
}
```

Typed getters on `*registry.Dependencies`: `Redis()`, `Postgres()`, `Mongo()`, `Kafka()`, `Grafana()`, `MinIO()`, `Cron()` — each returns `*T` or `nil`. The container is sealed after boot; `Set()` is a no-op once sealed.

Add `x_service: true` under `services:` in `config.yaml`. Services default to enabled if unspecified.

## Adding Middleware

One file: `internal/middleware/{name}.go`.

```go
package middleware

import (
	"stackyrd/config"
	"stackyrd/pkg/logger"
	"github.com/labstack/echo/v4"
)

func init() {
	RegisterMiddlewareWithOrder("name", 0, func(cfg *config.Config, log *logger.Logger) (echo.MiddlewareFunc, error) {
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c echo.Context) error {
				// your middleware logic
				return next(c)
			}
		}, nil
	})
}
```

`RegisterMiddlewareWithOrder(name, order, factory)` — lower order runs first; middlewares sharing an order are **shuffled on every boot** (never depend on map iteration order for same-order middleware). Built-in: `request_id` (order 20), `logger` (order 30), `permission_check` (order 80, blocks DELETE by default via `middleware.permission_check.blocked_methods`/`blocked_paths`).

Add `name: true` under `middleware:` in `config.yaml`. Middleware defaults to enabled if unspecified.

## Swagger UI

Mounted in `server.go` after service boot when `swagger.enabled: true`; UI at `{swagger.base_path}/index.html` (`base_path` defaults to `/swagger`). Three behaviors to preserve when editing auth/security middleware:

- **Auth exempt.** `internal/middleware/apikey.go` adds `swagger.base_path` to the apikey exempt list when Swagger is enabled, so the browser can load the UI without `Authorization: Bearer`. Don't remove this or Swagger returns `401 Invalid or missing API key`.
- **Scoped CSP.** `internal/middleware/security.go` keeps `default-src 'self'` for all routes but sends a relaxed CSP under the Swagger base path: `style-src`/`script-src 'unsafe-inline'` (inline UI assets) and `connect-src 'self' webpack:` (DevTools source maps). Keep it path-scoped — never relax the global CSP.
- **Native Basic Auth.** Optional `swagger.basic_auth`: `password_hash` is a bcrypt htpasswd hash (`htpasswd -nbB "" 'pass'`, copy after `:`) and takes precedence over plaintext `password`. Empty `username` accepts any username, so the user only enters the password. `401` sets `WWW-Authenticate: Basic realm="Swagger"` so the browser shows its own login prompt.

## Adding an Infrastructure Component

One file: `pkg/infrastructure/{name}.go`. Implement `InfrastructureComponent`:

```go
package infrastructure

import (
	"stackyrd/config"
	"stackyrd/pkg/logger"
)

type XManager struct{}

func (m *XManager) Name() string                      { return "X" }
func (m *XManager) Close() error                      { return nil }
func (m *XManager) GetStatus() map[string]any          { return map[string]any{"status": "ok", "connected": true} }

func init() {
	RegisterComponent("x", func(cfg *config.Config, log *logger.Logger) (InfrastructureComponent, error) {
		if !cfg.X.Enabled {
			return nil, nil
		}
		return &XManager{}, nil
	})
}
```

`GetStatus()` must return `"connected": true` when operational, otherwise the TUI shows it disconnected. Factory returning `nil, nil` = toggle off.

**Component routes** (optional): also implement `infrastructure.RouteRegistrar` (`RouteHandlers() []RouteHandler`) to mount routes under the component's path. `server.go` mounts all `RouteRegistrar` components after middleware, before services.

## Config

`config.yaml` (repo root) → Viper → `config/config.go` struct. Env var overrides use `_` separator (e.g. `SERVER_PORT=8080`). Service/middleware toggles default to `true` if unspecified. Never commit real secrets in config.yaml — use env vars in production.

Typed config sections: `App`, `Server`, `Services` (map), `Middleware` (map), `Auth`, `Swagger`, `Redis`, `Kafka`, `Postgres`, `Mongo`, `Webhook`, `MCP`, `Metrics`, `Grafana`, `Cron`, `MinIO`, `Encryption`, `Tracing`, `Log`, `Audit`.

Key defaults:
- `app.theme` = `"default"`; `app.tui.sidebar_min_width` = 135, `app.tui.sidebar_min_height` = 42
- `log.max_age_hours` = 168, `log.max_size_mb` = 100, `log.max_files` = 7, `log.compress` = true
- `mcp.enabled` = false, `mcp.endpoint` = `/mcp`, privileged tools gated behind `mcp.tools.{exec,filemanager,db,service_call,system}`
- `swagger.enabled` = false, `swagger.base_path` = `"/swagger"`, `swagger.basic_auth.password_hash` = `""` (bcrypt htpasswd; empty `username` = any user)

`(*Config).Validate()` runs automatically in `loadFromSource` — fail fast on bad config; do not silently default. `config.WatchConfig(fn)` enables hot-reload; URL-loaded configs disable hot-reload.

## Service States

Each service reports one of three states after boot:
- **running**: factory succeeded, instance created
- **failed**: enabled by config but factory returned nil (missing infra dependency)
- **disabled**: explicitly turned off in config.yaml

Tracked via `registry.GetServiceState(name)` / `GetServiceStates()`. `ServiceMeta{Name, State, WireName, Endpoints}` is set via `infrastructure.SetServices()` for MCP/health introspection.

## TUI

Run with `enable_tui: true` in config. Two phases:

1. **Boot sequence** (`cmd/app/boot.go` / `pkg/tui/boot.go`): service init queue with spinner.
2. **Live terminal dashboard** (`pkg/tui/terminal.go`): sidebar + log view + command bar.

The sidebar auto-hides unless the terminal is at least `app.tui.sidebar_min_width` x `app.tui.sidebar_min_height` (default 135x42); below that the dashboard shows log view + command bar only.

**Theme system** (`pkg/tui/themes.go`): 7 semantic color keys — `primary`, `secondary`, `success`, `warning`, `error`, `dim`, `text`. Styles call `TC(key)` at render time (not init time), so `:theme <name>` switches live. `config.SaveTheme(name)` persists `app.theme` to config.yaml via surgical line edit (byte-preserving).

**Available commands** (type `:` or raw in command mode):

| Command | Description |
|---------|-------------|
| `help` | List all commands |
| `clear` | Clear log view |
| `stats` | CPU, RAM, goroutines, host |
| `gc` | Force garbage collection, report heap before/after |
| `version` | App name, version, env, port, uptime |
| `uptime` | Time since TUI started |
| `services` | Summary: total / running / failed |
| `infra` | Summary: total / connected |
| `infra <name>` | Full status map of one infra component |
| `mw` / `middleware` | Middleware list with enabled/disabled state |
| `deps` | One-line dependency summary (all three layers) |
| `endpoints` | All registered service endpoints |
| `list` / `ls` | Everything: services, components, endpoints |
| `themes` / `theme list` | List available themes (active highlighted) |
| `theme <name>` | Switch theme live + persist to config.yaml |
| `redis\|postgres\|mongo\|kafka\|grafana\|minio\|cron\|webhook\|websocket\|afero` | Shortcut to infra component status |

`themes` and `list`/`ls` render as a full-screen styled overlay; press `y`/`n`/`esc` to dismiss. Log messages word-wrap to panel width; long unbreakable tokens flatten to one line. Mouse wheel scrolls the pane under cursor; `tab` cycles sidebar/logs/command.

## Testing

- `go test ./...` — all tests; `./scripts/yrd test` runs with CI flags (`-race -cover -v`)
- Use `testify/assert` + `httptest` + `echo.New()` (test mode)
- Test helpers: `pkg/testing/helpers.go` (`NewTestContext`, `AssertStatus`, `AssertJSON`)
- Tests in `tests/services/` or `tests/infrastructure/`; one test file per service/component
- Every `tests/**` package has `goleak_testmain.go` with `goleak.VerifyTestMain` — leaked cron tickers, kafka pollers, redis reconnections, or websocket loops fail the package. Do not add bare `go func()`; use `utils.GoSafe` or the infra `WorkerPool`. Keep `Close()` idempotent.
- `pkg/testing.MockService` is guarded by `var _ interfaces.Service = (*MockService)(nil)` and `RegisterRoutes` takes `*echo.Group` (not `any`). If a Service signature changes and the guard fails, fix the mock — do not silence the guard or widen to `any`.

Ponytail: one runnable test per non-trivial function. No table-driven for a single happy path. No test framework overkill.

## Error Handling & Exception Tracing

- `pkg/response.{Success,Created,BadRequest,NotFound,Error,ValidationError,Conflict,Unauthorized,Forbidden,InternalServerError,ServiceUnavailable,NoContent,SuccessWithMeta}`
- For traceable failures use `response.TraceError(c, status, err, "Struct.Method", "wire-name")`; panics use `response.TracePanic` (recovery middleware only)
- `pkg/request.Bind(c, &target)` returns typed `*ValidationError`; inspect with `errors.As`, not a bare type assertion
- Error wrapping: `fmt.Errorf("context: %w", err)`; match sentinels with `errors.Is` / typed chains with `errors.As`
- Every error response carries `error.details.trace{trace_id,endpoint,method,path,handler,service,kind,code,constraint,table,stack}` with `correlation_id == trace.trace_id`
- `pkg/response/exception.go`: `Trace` struct, `Classify(err)` (`sql|mongo|db|validation|http|redis|kafka|auth|panic|internal`; SQLSTATE `23505→409`, `23503/23502/23514→400`, else `500`), `TraceError`, `TracePanic`, `GetCorrelationID(c)`, `SetTraceDebug(bool)`
- `internal/middleware/recovery.go` (auto-registered via `init()`) renders panics as traced JSON; `HTTPErrorHandler(l)` covers 404/405/`*echo.HTTPError`. Debug flag from `cfg.App.Debug`; `SetTraceDebug` redacts stack/table/raw 500 in production.

## MCP Server

Built into `pkg/infrastructure/mcpserver.go` (+ `mcpserver_tools_*.go`). Exposes stackyrd internal state as MCP tools over streamable HTTP (`POST /mcp`), with optional Bearer token auth.

**Config:** `mcp.enabled`, `mcp.endpoint` (default `/mcp`), `mcp.token` (empty = auto-generate temp token), `mcp.allowed_origins`, rate limiting, `mcp.tools.{exec,filemanager,db,service_call,system}` opt-in gates.

**Core tools:** `stackyrd_health`, `stackyrd_services`, `stackyrd_infra`, `stackyrd_infra_detail`, `stackyrd_endpoints`.

**System tools** (require `mcp.tools.system`): `stackyrd_uptime`, `stackyrd_resources`, `stackyrd_middleware`, `stackyrd_dashboard`, `stackyrd_app`, `stackyrd_identity`, `stackyrd_cluster`, `stackyrd_memory`, `stackyrd_goroutines`, `stackyrd_config`, `stackyrd_cron`, `stackyrd_cron_trigger`, `stackyrd_build`, `stackyrd_system_control`.

**Privileged tools** (opt-in): `stackyrd_exec` (exec), `stackyrd_filemanager` (filemanager), `stackyrd_db` (db), `stackyrd_service_call` (service_call).

**Resources:** `stackyrd://dashboard`, `stackyrd://resources`, `stackyrd://services`, `stackyrd://infra`, `stackyrd://middleware`, `stackyrd://endpoints`, `stackyrd://app`, `stackyrd://identity`, `stackyrd://cluster`, `stackyrd://memory`, `stackyrd://goroutines`, `stackyrd://config`, `stackyrd://cron`, `stackyrd://build`, `stackyrd://fs`, `stackyrd://svc`, `stackyrd://db`.

Rate limit: `golang.org/x/time/rate.NewLimiter(20, 50)` in `Handler()` — return `429` with JSON-RPC `-32003` when `!limiter.Allow()`. Follow this pattern for token-gated endpoints; do not hand-roll counters.

## Postman Collection — keep in sync (check task)

Source of truth: `postman/stackyrd.postman_collection.json` (+ `postman/stackyrd.postman_environment.json`). Collection is v2.1 with folders per service, `{{baseUrl}}`/`{{apiBase}}`/`{{mcpToken}}` variables, collection pre-request (fresh `requestId`/`correlationId` → `X-Request-ID`/`X-Correlation-ID`) and collection test (response-time + `success` flag + `correlation_id` echo).

**Check task — run on ANY endpoint change.** An endpoint change is any of: new/renamed/removed route, changed method or path, changed request body/query/path params, changed auth (Bearer/`X-MCP-Token`/JWT/apikey/HMAC), changed response envelope/status code, new service / middleware-gated route / infra `RouteRegistrar` route, service enabled-by-default flipping.

1. Update the matching folder/request(s): name, method, URL (`{{apiBase}}` for services, root for infra), headers, body example, description (handler + file + quirks).
2. Keep correlation alive: captures (`userId`, `taskId`, `orderId`, `productId`, `cacheKey`, `streamId`, `encryptedData`, `grafanaUid`) must still fire in run order; add negative tests (400/401/403/404/405/422) for new branches.
3. Keep auth accurate: MCP + `dashboard-logs` = Bearer `{{mcpToken}}` (aliases `X-MCP-Token`/`X-Api-Key`/`?token=`); note `permission_check` DELETE blocks and disabled-by-default services (encryption, grafana, metrics, swagger, webhook).
4. Validate: `python3 -c "import json; json.load(open('postman/stackyrd.postman_collection.json'))"` must pass; request count should grow with new endpoints.

Ponytail: smallest diff that keeps the collection green — update affected request(s) only, no folder restructure.

## Ponytail Rules

These override generic ponytail rules for this project:

1. **One file per component.** Service = 1 file. Middleware = 1 file. Infra = 1 file.
2. **No speculative toggles.** Add the config flag only when adding the feature.
3. **No extra interfaces.** `Service`, `InfrastructureComponent`, `RouteRegistrar`, `MiddlewareFactory` exist. Don't add more.
4. **Mock data over databases.** In-memory slices first. Add persistence when needed.
5. **Use existing helpers.** `response.Success`, `response.Error`, `request.Bind`, `logger.Info`, `response.TraceError`.
6. **`init()` is free.** Follow the auto-discovery pattern; don't add manual registration.
7. **Shortest config diff wins.** One line in config.yaml, not a file restructure.
8. **Test the minimum.** One test per non-trivial function.
9. **Endpoint change = Postman change.** Any new/renamed/removed route, method/path/body/auth/response change must update `postman/stackyrd.postman_collection.json` per the Postman check task above. No endpoint PR is done without it.

## When NOT to Be Lazy

- Input validation at trust boundaries (Echo handlers)
- Error handling that prevents data loss (DB writes, file saves)
- Security headers, auth checks, encryption
- Anything the user explicitly asked for — if they say "full XYZ", build it
