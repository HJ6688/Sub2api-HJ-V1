package handler

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/supplier"
	"github.com/gin-gonic/gin"
)

type SupplierHandler struct {
	stableKey bool
	svc       *supplier.Service
	openai    *service.OpenAIOAuthService
	claude    *service.OAuthService
	gemini    *service.GeminiOAuthService
	auth      supplierSessions
}

func NewSupplierHandler(db *sql.DB, ent *dbent.Client, admin service.AdminService, accounts service.AccountRepository, secrets service.SecretEncryptor, openai *service.OpenAIOAuthService, claude *service.OAuthService, gemini *service.GeminiOAuthService, tests *service.AccountTestService, cfg *config.Config) *SupplierHandler {
	return &SupplierHandler{stableKey: cfg != nil && cfg.Totp.EncryptionKeyConfigured, svc: supplier.New(db, ent, admin, accounts, secrets).WithProbe(tests).WithGateways(supplier.ConfiguredGateways()), openai: openai, claude: claude, gemini: gemini}
}

func (h *SupplierHandler) storageReady(c *gin.Context) bool {
	if h.stableKey {
		return true
	}
	response.Error(c, 503, "Supplier hosting requires a persistent TOTP_ENCRYPTION_KEY")
	return false
}

func supplierResult(c *gin.Context, value any, err error) {
	if err == nil {
		response.Success(c, value)
		return
	}
	switch {
	case errors.Is(err, supplier.ErrInvalid):
		response.BadRequest(c, "Invalid input: check amount, credentials, account terms and operation ID")
	case errors.Is(err, supplier.ErrNotFound):
		response.Error(c, 404, "Supplier resource not found")
	case errors.Is(err, supplier.ErrConflict):
		response.Error(c, 409, "State, duplicate credential or operation ID conflict; refresh and check the existing record")
	case errors.Is(err, supplier.ErrPayoutUnavailable):
		response.Error(c, 409, "Payout channel unavailable or merchant changed")
	case errors.Is(err, supplier.ErrFunds):
		response.Error(c, 409, "Insufficient available funds or supplier wallet frozen")
	default:
		response.Error(c, http.StatusInternalServerError, "Supplier operation failed")
	}
}

func supplierActor(c *gin.Context) int64 {
	subject, _ := middleware.GetAuthSubjectFromContext(c)
	return subject.UserID
}
func supplierID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid ID")
		return 0, false
	}
	return id, true
}
func supplierPage(c *gin.Context) (int, int) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}
	if page > 100000 {
		page = 100000
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if limit < 1 || limit > 100 {
		limit = 50
	}
	return limit, (page - 1) * limit
}
func supplierBind(c *gin.Context, value any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 96*1024)
	if err := c.ShouldBindJSON(value); err != nil {
		response.BadRequest(c, "Invalid JSON request")
		return false
	}
	return true
}

func (h *SupplierHandler) Summary(c *gin.Context) {
	data, err := h.svc.Summary(c.Request.Context(), supplierActor(c))
	supplierResult(c, data, err)
}
func (h *SupplierHandler) Submit(c *gin.Context) {
	if !h.storageReady(c) {
		return
	}
	var in supplier.Submission
	if !supplierBind(c, &in) {
		return
	}
	if !h.resolveSupplierOAuth(c, &in) {
		return
	}
	id, err := h.svc.Submit(c.Request.Context(), supplierActor(c), in)
	supplierResult(c, gin.H{"id": id}, err)
}
func (h *SupplierHandler) ListAccounts(c *gin.Context)  { h.accounts(c, false) }
func (h *SupplierHandler) AdminAccounts(c *gin.Context) { h.accounts(c, true) }
func (h *SupplierHandler) accounts(c *gin.Context, admin bool) {
	limit, offset := supplierPage(c)
	data, err := h.svc.Accounts(c.Request.Context(), supplierActor(c), admin, limit, offset)
	supplierResult(c, gin.H{"items": data}, err)
}
func (h *SupplierHandler) ListEarnings(c *gin.Context)  { h.earnings(c, false) }
func (h *SupplierHandler) AdminEarnings(c *gin.Context) { h.earnings(c, true) }
func (h *SupplierHandler) earnings(c *gin.Context, admin bool) {
	limit, offset := supplierPage(c)
	data, err := h.svc.Earnings(c.Request.Context(), supplierActor(c), admin, limit, offset)
	supplierResult(c, gin.H{"items": data}, err)
}
func (h *SupplierHandler) ReviewAccount(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in supplier.Review
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.ReviewAccount(c.Request.Context(), supplierActor(c), id, in))
}
func (h *SupplierHandler) SaveLimits(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in supplier.LimitUpdate
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.SaveLimits(c.Request.Context(), supplierActor(c), id, in))
}
func (h *SupplierHandler) AccountState(c *gin.Context)      { h.accountState(c, false) }
func (h *SupplierHandler) AdminAccountState(c *gin.Context) { h.accountState(c, true) }
func (h *SupplierHandler) accountState(c *gin.Context, admin bool) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in struct {
		Action string `json:"action"`
	}
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.ChangeAccountState(c.Request.Context(), supplierActor(c), id, in.Action, admin))
}
func (h *SupplierHandler) Withdraw(c *gin.Context) {
	if !h.storageReady(c) {
		return
	}
	var in supplier.WithdrawalRequest
	if !supplierBind(c, &in) {
		return
	}
	id, err := h.svc.Withdraw(c.Request.Context(), supplierActor(c), in)
	supplierResult(c, gin.H{"id": id}, err)
}
func (h *SupplierHandler) ListWithdrawals(c *gin.Context)  { h.withdrawals(c, false) }
func (h *SupplierHandler) AdminWithdrawals(c *gin.Context) { h.withdrawals(c, true) }
func (h *SupplierHandler) withdrawals(c *gin.Context, admin bool) {
	limit, offset := supplierPage(c)
	data, err := h.svc.Withdrawals(c.Request.Context(), supplierActor(c), admin, limit, offset)
	supplierResult(c, gin.H{"items": data}, err)
}
func (h *SupplierHandler) CancelWithdrawal(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.ChangeWithdrawal(c.Request.Context(), supplierActor(c), id, "cancel", "", false))
}
func (h *SupplierHandler) ReviewWithdrawal(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in struct {
		Action string `json:"action"`
		Note   string `json:"note"`
	}
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.ChangeWithdrawal(c.Request.Context(), supplierActor(c), id, in.Action, in.Note, true))
}
func (h *SupplierHandler) PayoutDetails(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	data, err := h.svc.PayoutDetails(c.Request.Context(), supplierActor(c), id)
	supplierResult(c, gin.H{"payout_details": data}, err)
}
func (h *SupplierHandler) Freeze(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in struct {
		Frozen bool   `json:"frozen"`
		Reason string `json:"reason"`
	}
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.Freeze(c.Request.Context(), supplierActor(c), id, in.Frozen, in.Reason))
}
func (h *SupplierHandler) Reverse(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.Reverse(c.Request.Context(), supplierActor(c), id, in.Reason))
}
func (h *SupplierHandler) Audit(c *gin.Context) {
	limit, offset := supplierPage(c)
	data, err := h.svc.Audit(c.Request.Context(), limit, offset)
	supplierResult(c, gin.H{"items": data}, err)
}

func (h *SupplierHandler) ReplaceCredentials(c *gin.Context) {
	if !h.storageReady(c) {
		return
	}
	id, ok := supplierID(c)
	if !ok {
		return
	}
	var in supplier.Submission
	if !supplierBind(c, &in) {
		return
	}
	if !h.resolveSupplierOAuth(c, &in) {
		return
	}
	supplierResult(c, gin.H{"id": id}, h.svc.ReplaceCredentials(c.Request.Context(), supplierActor(c), id, in))
}

func (h *SupplierHandler) ModelCosts(c *gin.Context) {
	data, err := h.svc.ModelCosts(c.Request.Context())
	supplierResult(c, gin.H{"items": data}, err)
}

func (h *SupplierHandler) SaveModelCost(c *gin.Context) {
	var in supplier.ModelCostRule
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"saved": true}, h.svc.SaveModelCost(c.Request.Context(), supplierActor(c), in))
}

func (h *SupplierHandler) Rules(c *gin.Context) {
	data, err := h.svc.Rules(c.Request.Context())
	supplierResult(c, gin.H{"items": data}, err)
}
func (h *SupplierHandler) SaveRule(c *gin.Context) {
	var in supplier.Rule
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"platform": in.Platform}, h.svc.SaveRule(c.Request.Context(), supplierActor(c), in))
}

func (h *SupplierHandler) StartReconciliation() func() { return h.svc.StartReconciliation() }
func (h *SupplierHandler) Settings(c *gin.Context) {
	data, err := h.svc.Settings(c.Request.Context())
	if err == nil {
		cfg, ok := supplierWechatConfig()
		data.WechatOAuth = ok && h.stableKey
		if ok {
			data.WechatBound, err = h.svc.WechatBound(c.Request.Context(), supplierActor(c), cfg.appID)
		}
	}
	supplierResult(c, data, err)
}
func (h *SupplierHandler) SaveSettings(c *gin.Context) {
	var in supplier.Settings
	if !supplierBind(c, &in) {
		return
	}
	supplierResult(c, gin.H{"saved": true}, h.svc.SaveSettings(c.Request.Context(), supplierActor(c), in))
}
func (h *SupplierHandler) Quote(c *gin.Context) {
	var in struct {
		Amount string `json:"amount"`
	}
	if !supplierBind(c, &in) {
		return
	}
	data, err := h.svc.Quote(c.Request.Context(), in.Amount)
	supplierResult(c, data, err)
}
func (h *SupplierHandler) Confirmation(c *gin.Context) {
	id, ok := supplierID(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	data, err := h.svc.Confirmation(c.Request.Context(), supplierActor(c), id)
	supplierResult(c, data, err)
}
