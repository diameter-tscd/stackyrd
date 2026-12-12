# Getting Started

Install, run, and configure the framework, then write your first service.

## Prerequisites

- Go 1.27.5+
- Docker Compose (optional, for Redis/Postgres/Kafka/Mongo/MinIO)

## Run

```bash
git clone https://github.com/diameter-tscd/stackyrd.git
cd stackyrd

go mod download
go run cmd/app/main.go
```

The repo ships a working `config.yaml` at the root — no setup needed. To start the backing stores as well:

```bash
docker compose up -d
```

Verify it is alive:

```bash
curl http://localhost:8080/health
```

## Config

`config.yaml` at the repo root controls everything. Key sections:

```yaml
app:
  name: "My App"
  env: "development"
  enable_tui: false

server:
  port: "8080"
  services_endpoint: /api/v1

services:
  hello: true            # toggle any service here

infrastructure:
  redis: false           # toggle backing stores here
  postgres: false
```

Env vars override YAML values (`.` → `_`, e.g. `SERVER_PORT=8080`). Service and middleware toggles default to `true` when unspecified.

## Hello Service

One file: `internal/services/modules/hello_service.go`

```go
package modules

import (
    "stackyrd/config"
    "stackyrd/pkg/interfaces"
    "stackyrd/pkg/logger"
    "stackyrd/pkg/registry"
    "stackyrd/pkg/response"

    "github.com/labstack/echo/v4"
)

type HelloService struct{ enabled bool }

func (s *HelloService) Name() string    { return "Hello" }
func (s *HelloService) Enabled() bool   { return s.enabled }
func (s *HelloService) Get() any        { return s }
func (s *HelloService) RegisterRoutes(g *echo.Group) {
    g.GET("/hello", func(c echo.Context) error {
        return response.Success(c, "Hello, world!")
    })
}

func init() {
    registry.RegisterService("hello", func(cfg *config.Config, l *logger.Logger) interfaces.Service {
        return &HelloService{enabled: cfg.Services.IsEnabled("hello")}
    })
}
```

Enable it in `config.yaml`:

```yaml
services:
  hello: true
```

Restart and test:

```bash
curl http://localhost:8080/api/v1/hello
```

## CLI

The `scripts/yrd` CLI (Linux/macOS) and `scripts/yrd.cmd` (Windows) manage builds and codegen:

```bash
./scripts/yrd build      # compile server binary → dist/stackyrd
./scripts/yrd docker     # multi-stage images
./scripts/yrd service    # scaffold a new service
./scripts/yrd swagger    # generate OpenAPI docs
./scripts/yrd pkg ...    # package manager
./scripts/yrd doctor     # config, secrets, port, backend connectivity checks
```
