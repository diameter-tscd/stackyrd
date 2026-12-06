package services

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"stackyrd/internal/services/modules"
	"stackyrd/pkg/logger"

	"github.com/labstack/echo/v4"
)

func BenchmarkGetProducts(b *testing.B) {
	l := logger.New(false, nil)
	svc := modules.NewProductsService(true, l)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	ctx := e.NewContext(req, w)

	b.ResetTimer()
	for b.Loop() {
		_ = svc.GetProducts(ctx)
	}
}
