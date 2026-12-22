package handler

import (
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/supplier"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Use only an operator-provided redirect URI, never a user-supplied host.
func supplierWechatConfig() (wechatOAuthConfig, bool) {
	app := strings.TrimSpace(os.Getenv("HJ_WECHAT_APP_ID"))
	dest, err := url.Parse(os.Getenv("HJ_WECHAT_BIND_REDIRECT"))
	if err != nil || app == "" || dest.Scheme != "https" || dest.Hostname() == "" || dest.User != nil || dest.Path != "/supplier" || dest.RawQuery != "" || dest.Fragment != "" {
		return wechatOAuthConfig{}, false
	}
	secret, err := os.ReadFile(os.Getenv("HJ_WECHAT_APP_SECRET_FILE"))
	if err != nil || strings.TrimSpace(string(secret)) == "" {
		return wechatOAuthConfig{}, false
	}
	return wechatOAuthConfig{mode: "mp", appID: app, appSecret: strings.TrimSpace(string(secret)), scope: "snsapi_base", authorizeURL: "https://open.weixin.qq.com/connect/oauth2/authorize", redirectURI: dest.String()}, true
}
func (h *SupplierHandler) WechatStart(c *gin.Context) {
	if !h.storageReady(c) {
		return
	}
	cfg, ok := supplierWechatConfig()
	if !ok {
		supplierResult(c, nil, supplier.ErrPayoutUnavailable)
		return
	}
	owner := supplierActor(c)
	if !h.auth.allow(owner, time.Now()) {
		response.Error(c, 429, "Please wait before starting another authorization")
		return
	}
	state := "hjwx_" + uuid.NewString()
	authURL, err := buildWeChatAuthorizeURL(cfg, state)
	if err != nil {
		supplierResult(c, nil, supplier.ErrInvalid)
		return
	}
	h.auth.Lock()
	h.auth.sessions[state] = supplierSession{owner, "wechat:" + cfg.appID, state, time.Now().Add(10 * time.Minute)}
	h.auth.Unlock()
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"auth_url": authURL})
}
func (h *SupplierHandler) WechatFinish(c *gin.Context) {
	if !h.storageReady(c) {
		return
	}
	var a supplier.Authorization
	if !supplierBind(c, &a) {
		return
	}
	cfg, ok := supplierWechatConfig()
	a.SessionID = a.State
	owner := supplierActor(c)
	if !ok || a.Code == "" || len(a.Code) > 512 || !h.auth.take(owner, "wechat:"+cfg.appID, &a, time.Now()) {
		supplierResult(c, nil, supplier.ErrInvalid)
		return
	}
	tok, err := exchangeWeChatOAuthCode(c.Request.Context(), cfg, a.Code)
	if err != nil || tok == nil || tok.OpenID == "" {
		response.Error(c, 422, "WeChat authorization failed")
		return
	}
	supplierResult(c, gin.H{"bound": true}, h.svc.BindWechat(c.Request.Context(), owner, cfg.appID, tok.OpenID))
}
func (h *SupplierHandler) WechatUnbind(c *gin.Context) {
	supplierResult(c, gin.H{"bound": false}, h.svc.UnbindWechat(c.Request.Context(), supplierActor(c)))
}
