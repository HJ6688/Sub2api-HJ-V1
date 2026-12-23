package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSupplierAdminAccessAndStepUp(t *testing.T) {
	h := &handler.Handlers{Supplier: &handler.SupplierHandler{}}
	for _, tc := range []struct {
		role, method, key string
		status            int
	}{
		{"user", "jwt", "", 403},
		{"admin", "admin_api_key", "", 403},
		{"admin", "jwt", "machine", 403},
		{"admin", "jwt", "", 428},
	} {
		engine := gin.New()
		admin := engine.Group("/api/v1/admin")
		admin.Use(func(c *gin.Context) {
			c.Set(string(middleware.ContextKeyUserRole), tc.role)
			c.Set("auth_method", tc.method)
			c.Next()
		})
		registerSupplierAdminRoutes(admin, h, func(c *gin.Context) { c.AbortWithStatus(428) })
		registerSupplierUserRoutes(engine.Group("/api/v1"), h)
		require.Len(t, engine.Routes(), 32)
		for _, path := range []string{"withdrawals/1/review", "model-costs"} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/suppliers/"+path, nil)
			req.Header.Set("x-api-key", tc.key)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code, path)
		}
	}
}
