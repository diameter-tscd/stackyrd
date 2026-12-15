package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	_ "stackyrd/internal/services/modules"

	"stackyrd/config"
	"stackyrd/internal/middleware"
	"stackyrd/pkg/infrastructure"
	"stackyrd/pkg/logger"
	"stackyrd/pkg/metrics"
	"stackyrd/pkg/registry"
	"stackyrd/pkg/response"
	"stackyrd/pkg/telemetry"
	_ "stackyrd/pkg/websocket"

	"github.com/labstack/echo/v4"
	echomiddleware "github.com/labstack/echo/v4/middleware"
)

type Server struct {
	e                *echo.Echo
	config           *config.Config
	cfgMu            sync.RWMutex
	logger           *logger.Logger
	dependencies     *registry.Dependencies
	InfraInitManager *infrastructure.InfraInitManager
	tracingShutdown  func(context.Context) error
}

func New(cfg *config.Config, l *logger.Logger) *Server {
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	// Recovery is registered by internal/middleware (order 10, just inside
	// tracing at order 5) instead of being applied twice.
	// Cap request bodies (memory DoS) and slowloris-style connections.
	e.Use(echomiddleware.BodyLimit("2M"))
	e.HTTPErrorHandler = middleware.HTTPErrorHandler(l)
	response.SetTraceDebug(cfg.App.Debug)
	e.Server.ReadHeaderTimeout = 5 * time.Second
	e.Server.ReadTimeout = 15 * time.Second
	e.Server.WriteTimeout = 60 * time.Second
	e.Server.IdleTimeout = 60 * time.Second

	e.RouteNotFound("/*", func(c echo.Context) error {
		l.Warn("Endpoint not found", "path", c.Request().URL.Path, "method", c.Request().Method)
		return response.TraceError(c, http.StatusNotFound, fmt.Errorf("endpoint not found: %s %s", c.Request().Method, c.Request().URL.Path), "Server.RouteNotFound", "")
	})

	echo.MethodNotAllowedHandler = func(c echo.Context) error {
		l.Warn("Method not allowed", "path", c.Request().URL.Path, "method", c.Request().Method)
		return response.TraceError(c, http.StatusMethodNotAllowed, fmt.Errorf("method not allowed: %s %s", c.Request().Method, c.Request().URL.Path), "Server.MethodNotAllowed", "")
	}

	return &Server{
		e:      e,
		config: cfg,
		logger: l,
	}
}

func (s *Server) getConfig() *config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.config
}

// Echo returns the underlying Echo instance (useful for tests).
func (s *Server) Echo() *echo.Echo { return s.e }

// Logger returns the server logger (useful for tests).
func (s *Server) Logger() *logger.Logger { return s.logger }

// SetConfig swaps the live config (used by the viper hot-reload watcher).
func (s *Server) SetConfig(cfg *config.Config) {
	if cfg == nil {
		return
	}
	s.cfgMu.Lock()
	s.config = cfg
	s.cfgMu.Unlock()
}

func (s *Server) Start() error {
	cfg := s.getConfig()
	if shutdown, err := telemetry.InitTracing(context.Background(), cfg, s.logger); err != nil {
		s.logger.Warn("Distributed tracing disabled", "error", err)
	} else {
		s.tracingShutdown = shutdown
	}

	if err := config.WatchConfig(func(newCfg *config.Config) {
		s.SetConfig(newCfg)
		s.logger.Info("Configuration hot-reloaded", "env", newCfg.App.Env, "port", newCfg.Server.Port)
	}); err != nil {
		s.logger.Warn("Config hot-reload unavailable", "error", err)
	}

	s.InfraInitManager = infrastructure.NewInfraInitManager(s.logger)
	s.logger.Info("Starting async infrastructure initialization...")
	componentRegistry := s.InfraInitManager.StartAsyncInitialization(cfg, s.logger)
	infrastructure.SetInitManager(s.InfraInitManager)

	s.dependencies = registry.NewDependencies()

	for name, component := range componentRegistry.GetAll() {
		s.dependencies.Set(name, component)
		s.logger.Info("Registered infrastructure component", "name", name, "type", fmt.Sprintf("%T", component))
	}

	s.dependencies.Seal()
	s.logger.Info("Dependencies sealed — no further infrastructure registration allowed")

	if comp, ok := componentRegistry.Get("logfile"); ok && comp != nil {
		if w, ok := comp.(io.Writer); ok {
			s.logger.AddWriter(w)
			s.logger.Info("File logging enabled", "path", comp.GetStatus()["path"], "filename", comp.GetStatus()["filename"])
		}
	}

	s.logger.Info("Initializing Middleware...")

	middleware.GetGlobalMiddlewareRegistry().ApplyConfig(cfg)

	middlewares := middleware.GetGlobalMiddlewareRegistry().AutoDiscoverMiddlewares(cfg, s.logger)
	for _, mw := range middlewares {
		if mw != nil {
			s.e.Use(mw)
		}
	}

	s.logger.Info("Registering infrastructure component routes...")
	for name, comp := range componentRegistry.GetAll() {
		if rr, ok := comp.(infrastructure.RouteRegistrar); ok {
			for _, rh := range rr.RouteHandlers() {
				rg := s.e.Group(rh.Path)
				if rh.Mode == infrastructure.RouterCustom && len(rh.Handlers) > 0 {
					rg.Use(rh.Handlers...)
				}
				rh.Handler(rg)
				s.logger.Info("Mounted component routes",
					"component", name, "path", rh.Path, "mode", rh.Mode)
			}
		}
	}

	s.logger.Info("Booting Services...")
	serviceRegistry := registry.NewServiceRegistry(s.logger)
	s.RegisterHealthEndpoints()

	services := registry.AutoDiscoverServices(cfg, s.logger, s.dependencies)
	for _, service := range services {
		serviceRegistry.Register(service)
	}

	if len(services) <= 0 {
		s.logger.Warn("No services registered!")
	}

	svcs := make([]infrastructure.ServiceMeta, 0, len(services))
	for _, svc := range services {
		meta := infrastructure.ServiceMeta{Name: svc.Name(), State: registry.GetServiceState(svc.Name())}
		if wne, ok := svc.Get().(interface {
			WireName() string
			Endpoints() []string
		}); ok {
			meta.WireName = wne.WireName()
			meta.Endpoints = wne.Endpoints()
		}
		svcs = append(svcs, meta)
	}
	infrastructure.SetServices(svcs)

	serviceRegistry.Boot(s.e)

	s.logger.Info("All services boot successfully")

	if cfg.Metrics.Enabled {
		s.logger.Info("Registering Prometheus metrics endpoint", "path", cfg.Metrics.Path)
		s.e.GET(cfg.Metrics.Path, echo.WrapHandler(metrics.GetMetrics().Handler()))
	}

	if cfg.Swagger.Enabled {
		s.logger.Info("Registering Swagger UI documentation...")
		middleware.RegisterSwaggerRoutes(s.e, middleware.SwaggerConfig{
			Enabled:  cfg.Swagger.Enabled,
			BasePath: cfg.Swagger.BasePath,
			BasicAuth: config.SwaggerBasicAuth{
				Username:     cfg.Swagger.BasicAuth.Username,
				Password:     cfg.Swagger.BasicAuth.Password,
				PasswordHash: cfg.Swagger.BasicAuth.PasswordHash,
			},
		})
		s.logger.Info("Swagger UI available at " + cfg.Swagger.BasePath + "/index.html")
	}

	port := cfg.Server.Port
	s.logger.Info("HTTP server starting immediately", "port", port, "env", cfg.App.Env)
	s.logger.Info("Infrastructure components initializing in background...")

	return s.e.Start(":" + port)
}

func (s *Server) RegisterHealthEndpoints() {
	// Liveness: the process is up. Never depends on infrastructure.
	s.e.GET("/livez", func(c echo.Context) error {
		return response.Success(c, map[string]any{"status": "ok"})
	})

	// Readiness: only 200 once async infrastructure initialization finished.
	s.e.GET("/readyz", func(c echo.Context) error {
		if !s.InfraInitManager.IsReady() {
			return response.Error(c, http.StatusServiceUnavailable, "NOT_READY",
				"infrastructure is still initializing",
				map[string]any{
					"status":                  "initializing",
					"initialization_progress": s.InfraInitManager.GetInitializationProgress(),
				})
		}
		return response.Success(c, map[string]any{"status": "ready"})
	})

	// Informational health endpoint. It always returns 200 and reports progress
	// in the body; use /readyz for traffic gating and /livez for liveness.
	s.e.GET("/health", func(c echo.Context) error {
		ready := s.InfraInitManager.IsReady()
		status := "ok"
		if !ready {
			status = "initializing"
		}
		return response.Success(c, map[string]any{
			"status":                  status,
			"server_ready":            ready,
			"infrastructure":          s.InfraInitManager.GetStatus(),
			"initialization_progress": s.InfraInitManager.GetInitializationProgress(),
		})
	})

	s.e.GET("/health/dependencies", func(c echo.Context) error {
		allComponents := s.dependencies.GetAll()
		allFactories := registry.GetServiceFactories()
		infraKeys := make([]string, 0, len(allComponents))
		for k := range allComponents {
			infraKeys = append(infraKeys, k)
		}
		svcKeys := make([]string, 0, len(allFactories))
		for k := range allFactories {
			svcKeys = append(svcKeys, k)
		}
		return response.Success(c, map[string]any{
			"total_infrastructure": len(allComponents),
			"list_infrastructure":  infraKeys,
			"total_service":        len(allFactories),
			"list_service":         svcKeys,
		})
	})

	// Secrets are omitted from the response via json:"-" tags on the config
	// structs, but the topology itself is sensitive. This endpoint is refused
	// when no auth is configured: auth.type=apikey is enforced by the global
	// APIKeyAuth middleware; auth.type=jwt additionally requires an admin role.
	s.e.GET("/api/v1/config", func(c echo.Context) error {
		cfg := s.getConfig()
		return response.Success(c, map[string]any{
			"app":              cfg.App,
			"server":           cfg.Server,
			"services":         cfg.Services,
			"middleware":       cfg.Middleware,
			"mcp":              cfg.MCP,
			"metrics":          cfg.Metrics,
			"tracing":          cfg.Tracing,
			"log":              cfg.Log,
			"audit":            cfg.Audit,
			"secrets_redacted": true,
		})
	}, func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			auth := s.getConfig().Auth
			switch auth.Type {
			case "apikey":
				// Already validated by the global APIKeyAuth middleware.
				return next(c)
			case "jwt":
				if auth.Secret == "" {
					return response.Forbidden(c, "config endpoint requires a non-empty auth.secret")
				}
				return middleware.JWTRequired(auth.Secret)(middleware.RequireAdmin()(next))(c)
			default:
				return response.Forbidden(c, "config endpoint requires auth.type=apikey or auth.type=jwt with a non-empty auth.secret")
			}
		}
	})
}

func (s *Server) Shutdown(ctx context.Context, logger *logger.Logger) error {
	if s.tracingShutdown != nil {
		if err := s.tracingShutdown(ctx); err != nil {
			logger.Warn("Tracing shutdown failed", "error", err)
		}
	}
	if s.dependencies == nil {
		return nil
	}
	logger.Info("Starting graceful shutdown of infrastructure...")

	var mu sync.Mutex
	var shutdownErrors []error
	var wg sync.WaitGroup

	for name, component := range s.dependencies.GetAll() {
		if component == nil {
			continue
		}
		c, ok := component.(interface{ Close() error })
		if !ok {
			continue
		}
		logger.Info("Shutting down component", "component", name)
		wg.Add(1)
		go func(name string, closeFn func() error) {
			defer wg.Done()
			if err := closeFn(); err != nil {
				mu.Lock()
				shutdownErrors = append(shutdownErrors, fmt.Errorf("%s shutdown error: %w", name, err))
				mu.Unlock()
			} else {
				logger.Info("Component shut down", "component", name)
			}
		}(name, c.Close)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	select {
	case <-done:
	case <-ctx.Done():
		logger.Warn("Shutdown deadline exceeded; some components may not have closed")
	case <-time.After(30 * time.Second):
		logger.Warn("Shutdown timed out after 30s; some components may not have closed")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(shutdownErrors) > 0 {
		logger.Warn("Graceful shutdown completed with errors", "error_count", len(shutdownErrors))
		return errors.Join(shutdownErrors...)
	}

	logger.Info("Graceful shutdown completed successfully")
	return nil
}
