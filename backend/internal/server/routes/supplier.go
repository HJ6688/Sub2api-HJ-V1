package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

// Called inside the existing JWT / administrator groups, inheriting native
// authentication, panel limits, audit and backend/compliance guards.
func registerSupplierUserRoutes(authenticated *gin.RouterGroup, h *handler.Handlers) {
	if h.Supplier == nil {
		return
	}
	r := authenticated.Group("/supplier")
	r.GET("/summary", h.Supplier.Summary)
	r.GET("/accounts", h.Supplier.ListAccounts)
	r.POST("/accounts", h.Supplier.Submit)
	r.POST("/accounts/:id/credentials", h.Supplier.ReplaceCredentials)
	r.POST("/accounts/:id/state", h.Supplier.AccountState)
	r.GET("/earnings", h.Supplier.ListEarnings)
	r.GET("/withdrawals", h.Supplier.ListWithdrawals)
	r.POST("/withdrawals", h.Supplier.Withdraw)
	r.POST("/withdrawals/:id/cancel", h.Supplier.CancelWithdrawal)
}

func registerSupplierAdminRoutes(admin *gin.RouterGroup, h *handler.Handlers, stepUp middleware.StepUpAuthMiddleware) {
	if h.Supplier == nil {
		return
	}
	r := admin.Group("/suppliers")
	// Financial administration requires a human admin session, never a machine key.
	r.Use(func(c *gin.Context) {
		role, ok := middleware.GetUserRoleFromContext(c)
		if !ok || role != "admin" || c.GetHeader("x-api-key") != "" || c.GetString("auth_method") != "jwt" {
			response.Error(c, 403, "An administrator JWT session is required")
			c.Abort()
			return
		}
		c.Next()
	})
	r.GET("/accounts", h.Supplier.AdminAccounts)
	r.GET("/earnings", h.Supplier.AdminEarnings)
	r.GET("/withdrawals", h.Supplier.AdminWithdrawals)
	r.GET("/audit", h.Supplier.Audit)
	secure := r.Group("")
	secure.Use(gin.HandlerFunc(stepUp))
	secure.POST("/accounts/:id/review", h.Supplier.ReviewAccount)
	secure.POST("/accounts/:id/state", h.Supplier.AdminAccountState)
	secure.POST("/withdrawals/:id/review", h.Supplier.ReviewWithdrawal)
	secure.GET("/withdrawals/:id/payout", h.Supplier.PayoutDetails)
	secure.POST("/wallets/:id/freeze", h.Supplier.Freeze)
	secure.POST("/earnings/:id/reverse", h.Supplier.Reverse)
}
