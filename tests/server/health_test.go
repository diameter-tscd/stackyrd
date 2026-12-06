package server_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stackyrd/config"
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
	cfg.Auth.Secret = "AUTH_SECRET_VALUE"

	s := server.New(cfg, logger.NewQuiet(false, nil))
	s.InfraInitManager = infrastructure.NewInfraInitManager(s.Logger())
	s.RegisterHealthEndpoints()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
	rec := httptest.NewRecorder()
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

