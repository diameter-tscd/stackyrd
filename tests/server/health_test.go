package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stackyrd/config"
	"stackyrd/internal/middleware"
	"stackyrd/internal/server"
	"stackyrd/pkg/infrastructure"
	"stackyrd/pkg/logger"
)

func TestReadinessEndpointsBeforeInit(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Port = "0"
	l := logger.NewQuiet(false, nil)

	s := server.New(cfg, l)
	s.InfraInitManager = infrastructure.NewInfraInitManager(l)
	s.RegisterHealthEndpoints()

	cases := []struct {
		path string
		want int
	}{
		{path: "/livez", want: http.StatusOK},
		{path: "/readyz", want: http.StatusServiceUnavailable},
		{path: "/health", want: http.StatusOK},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		s.Echo().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s status = %d, want %d (body: %s)", tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestConfigEndpointRedactsSecrets(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Port = "0"
	cfg.MCP.Enabled = true
	cfg.MCP.Token = "MCP_TOKEN_VALUE"
	cfg.Auth.Type = "jwt"
	cfg.Auth.Secret = "AUTH_SECRET_VALUE"

	s := server.New(cfg, logger.NewQuiet(false, nil))
	s.InfraInitManager = infrastructure.NewInfraInitManager(s.Logger())
	s.RegisterHealthEndpoints()

	// Without auth configured the endpoint is refused outright (403).
	noAuthCfg := &config.Config{}
	noAuthCfg.Server.Port = "0"
	noAuthS := server.New(noAuthCfg, logger.NewQuiet(false, nil))
	noAuthS.InfraInitManager = infrastructure.NewInfraInitManager(s.Logger())
	noAuthS.RegisterHealthEndpoints()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	rec := httptest.NewRecorder()
	noAuthS.Echo().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 without auth configured (body: %s)", rec.Code, rec.Body.String())
	}

	// With jwt auth configured but no token → 401.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	rec = httptest.NewRecorder()
	s.Echo().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 without token (body: %s)", rec.Code, rec.Body.String())
	}

	// With a valid admin JWT the endpoint returns redacted config.
	token, err := middleware.GenerateToken("u1", "u1", "", "admin", cfg.Auth.Secret, time.Minute)
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	s.Echo().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, leaked := range []string{"MCP_TOKEN_VALUE", "AUTH_SECRET_VALUE", `"Token"`} {
		if strings.Contains(body, leaked) {
			t.Fatalf("config response leaked %q: %s", leaked, body)
		}
	}
	if !strings.Contains(body, `"secrets_redacted":true`) {
		t.Fatalf("config response missing secrets_redacted: %s", body)
	}
}
