---
name: stackyrd-cli-dev
description: Develop and maintain the standalone CLI in scripts/. Single binary with subcommands: build, service, pkg, swagger, docker, install-tool.
---

# stackyrd CLI Development

The scripts folder is a standalone Go module (`scripts/go.mod`). `scripts/yrd` is a dispatcher script that builds and execs the platform binary in `scripts/dist/` on demand.

## Subcommands

| Command | Package | Purpose |
|---------|---------|---------|
| `build` | `internal/build` | Compile, garble, UPX, backup (output: `dist/`) |
| `docker` | `internal/docker` | Multi-stage Docker build (10 targets) |
| `pkg` | `internal/pkg` | Install infra from GitHub index |
| `swagger` | `internal/swagger` | Generate OpenAPI docs |
| `service` | `internal/service` | Scaffold service from templates |
| `init` | `internal/init` | Create new project from template zip (when no project found) + rename + onboarding menu |
| `install-tool` | `internal/installtool` | Self-install yrd binary into user PATH (macOS/Linux/Windows) |

Deep docs: `.agent/skills/scripts/{NAME}_SCRIPT.md`.

## Architecture

Each subcommand lives in `scripts/internal/<name>/` as its own Go package with a single exported entry point:

```go
func Run(args []string)
```

`scripts/main.go` is the dispatcher. It strips a global `-path <dir>` flag (anywhere in args) and chdirs to that project root; otherwise it uses the current directory. It then calls the subcommand with `os.Args = append([]string{"yrd"}, args...)` so each subcommand's existing `flag.Parse()` / `os.Args` logic continues to work unchanged.

## Core Patterns

- **CLI flags:** stdlib `flag` package. No cobra/urfave — zero CLI framework deps.
- **Project root:** walk up from CWD looking for `cmd/app/main.go` (`findProjectRoot()`). NOT `go.mod` — `scripts/` has its own go.mod and must not be mistaken for the stackyrd root. `-path <dir>` overrides auto-detection.
- **Logger:** lightweight struct with `Info`/`Warn`/`Error`/`Success`/`Debug` + ANSI colors via `internal/theme` (e.g. `build.go`). Simpler subcommands (`doctor`, `install-tool`) use `theme.CB(...)` inline with plain `fmt` instead of a logger struct.
- **Flags:** newer subcommands prefer `flag.NewFlagSet("<name>", flag.ExitOnError)` over mutating global `flag`.
- **Manual path fallback:** when a subcommand fails to find the project root or load a file (config.yaml), call `internal/askpath` (`askpath.Project(err)` / `askpath.File(what, missingPath)`) to prompt interactively; it warns on nonexistent paths, expands `~`, and no-ops (suggesting `yrd -path <dir>`) in non-interactive sessions.
- **Download progress:** wrap any HTTP download body with `internal/pacman` — `body, finish := pacman.Reader(resp.Body, label, resp.ContentLength)` then `io.Copy(dst, body)` + `finish()`. Draws a pacman-eats-dots bar (size + speed) on stdout, TTY-only (silent in CI).
- **Multi-step workflows:** `[]struct{name string; fn func(*Logger) error}` + for-loop (see `build.go`)
- `./scripts/yrd <command> [flags]` for all tooling
- `./scripts/yrd -path <dir> <command>` for a specific project
- `cd scripts && go run . <command>` for development

## Adding a Subcommand

1. Create `scripts/internal/<name>/<name>.go` as its own package (e.g. `package build`).
2. Rename `func main()` → `func Run(args []string)` and prepend `os.Args = append([]string{"yrd"}, args...)`.
3. Add a case to `scripts/main.go` dispatcher: `<name>.<name>.Run(args)` (exception: `init` is imported aliased as `initcmd` to avoid the `init` qualifier).
4. Add new dep to `scripts/go.mod` if needed. `go mod tidy` in `scripts/`.
5. Update `.agent/skills/stackyrd-cli-dev/SKILL.md` and doc files.

## Script Bundling

- `scripts/` is its own Go module (independent `go.mod`).
- Import path: `github.com/diameter-tscd/stackyrd/scripts`
- The main `stackyrd` server does NOT import anything from `scripts/`.
- Build: `./scripts/yrd build` (dispatcher builds the CLI binary on demand)
- Vet/test: `cd scripts && go vet ./... && go test ./...`

## Testing

`cd scripts && go vet ./...` + `go test ./...`. Stdlib `testing.T` only. No test frameworks. Tests live next to their package (`internal/init/init_test.go`, `internal/installtool/installtool_test.go`) — the repo-root `tests/`-only rule does not apply to the `scripts/` module.
