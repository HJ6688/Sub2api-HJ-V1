package handler

import (
	"context"
	"crypto/subtle"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/supplier"
	"github.com/gin-gonic/gin"
)

// Mirror the lifetime and process locality of the native PKCE stores. Never
// expose the administrative exchange endpoint or send exchanged tokens to Vue.
type supplierSession struct {
	owner           int64
	platform, state string
	expiry          time.Time
}
type supplierSessions struct {
	sync.Mutex
	sessions map[string]supplierSession
	starts   map[int64][]time.Time
}

func (s *supplierSessions) allow(owner int64, now time.Time) bool {
	s.Lock()
	defer s.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[string]supplierSession)
		s.starts = make(map[int64][]time.Time)
	}
	for id, v := range s.sessions {
		if !now.Before(v.expiry) {
			delete(s.sessions, id)
		}
	}
	for uid, history := range s.starts {
		for len(history) > 0 && !now.Before(history[0]) {
			history = history[1:]
		}
		if len(history) == 0 {
			delete(s.starts, uid)
		} else {
			s.starts[uid] = history
		}
	}
	if owner <= 0 || len(s.starts[owner]) >= 6 || len(s.sessions) >= 4096 {
		return false
	}
	s.starts[owner] = append(s.starts[owner], now.Add(time.Minute))
	return true
}
func (s *supplierSessions) take(owner int64, platform string, a *supplier.Authorization, now time.Time) bool {
	s.Lock()
	defer s.Unlock()
	item, ok := s.sessions[a.SessionID]
	if !ok || item.owner != owner || item.platform != platform || !now.Before(item.expiry) {
		return false
	}
	delete(s.sessions, a.SessionID)
	// Claude can display just a code. Its native exchange also binds the PKCE verifier.
	if a.State == "" && platform == "anthropic" {
		return true
	}
	return a.State != "" && subtle.ConstantTimeCompare([]byte(item.state), []byte(a.State)) == 1
}

func (h *SupplierHandler) StartOAuth(c *gin.Context) {
	if !h.storageReady(c) {
		return
	}
	var in struct {
		Platform string `json:"platform"`
	}
	if !supplierBind(c, &in) {
		return
	}
	owner := supplierActor(c)
	if !h.auth.allow(owner, time.Now()) {
		response.Error(c, 429, "Please wait before starting another authorization")
		return
	}
	var authURL, sessionID string
	var err error
	ctx := c.Request.Context()
	switch in.Platform {
	case "openai":
		var x *service.OpenAIAuthURLResult
		x, err = h.openai.GenerateAuthURL(ctx, nil, "", "openai")
		if err == nil {
			authURL, sessionID = x.AuthURL, x.SessionID
		}
	case "anthropic":
		var x *service.GenerateAuthURLResult
		x, err = h.claude.GenerateAuthURL(ctx, nil)
		if err == nil {
			authURL, sessionID = x.AuthURL, x.SessionID
		}
	case "gemini":
		var x *service.GeminiAuthURLResult
		x, err = h.gemini.GenerateAuthURL(ctx, nil, "", "", "google_one", "")
		if err == nil {
			authURL, sessionID = x.AuthURL, x.SessionID
		}
	default:
		supplierResult(c, nil, supplier.ErrInvalid)
		return
	}
	parsed, e := url.Parse(authURL)
	if err != nil || e != nil || parsed.Scheme != "https" || parsed.Query().Get("state") == "" || sessionID == "" {
		response.Error(c, 422, "Provider authorization unavailable. Check the operator OAuth configuration.")
		return
	}
	h.auth.Lock()
	h.auth.sessions[sessionID] = supplierSession{owner, in.Platform, parsed.Query().Get("state"), time.Now().Add(10 * time.Minute)}
	h.auth.Unlock()
	c.Header("Cache-Control", "no-store")
	response.Success(c, gin.H{"auth_url": authURL, "session_id": sessionID})
}

func (h *SupplierHandler) resolveSupplierOAuth(c *gin.Context, in *supplier.Submission) bool {
	a := in.Authorization
	if a == nil {
		return true
	}
	if !in.Consent || in.Type != "oauth" || len(in.Credentials) > 0 || strings.TrimSpace(a.Code) == "" || len(a.Code) > 4096 || strings.ContainsAny(a.Code, "#\r\n") || !h.auth.take(supplierActor(c), in.Platform, a, time.Now()) {
		response.BadRequest(c, "Authorization invalid or expired. Start authorization again.")
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
	defer cancel()
	var creds map[string]any
	switch in.Platform {
	case "openai":
		info, err := h.openai.ExchangeCode(ctx, &service.OpenAIExchangeCodeInput{SessionID: a.SessionID, State: a.State, Code: a.Code})
		if err == nil && info != nil {
			creds = h.openai.BuildAccountCredentials(info)
		}
	case "anthropic":
		code := a.Code
		if a.State != "" {
			code += "#" + a.State
		}
		info, err := h.claude.ExchangeCode(ctx, &service.ExchangeCodeInput{SessionID: a.SessionID, Code: code})
		if err == nil && info != nil {
			creds = map[string]any{"access_token": info.AccessToken, "refresh_token": info.RefreshToken, "expires_at": info.ExpiresAt, "token_type": info.TokenType, "scope": info.Scope, "org_uuid": info.OrgUUID, "account_uuid": info.AccountUUID, "email_address": info.EmailAddress}
		}
	case "gemini":
		info, err := h.gemini.ExchangeCode(ctx, &service.GeminiExchangeCodeInput{SessionID: a.SessionID, State: a.State, Code: a.Code, OAuthType: "google_one"})
		if err == nil && info != nil {
			creds = h.gemini.BuildAccountCredentials(info)
			// Omit optional provider-specific drive usage metadata.
			for k := range info.Extra {
				delete(creds, k)
			}
		}
	}
	if creds == nil {
		response.Error(c, 422, "Authorization exchange failed. Start authorization again.")
		return false
	}
	in.Credentials = creds
	in.Authorization = nil
	return true
}
