package handler

import (
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"

	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/supplier"
	"github.com/stretchr/testify/require"
)

func TestSupplierOAuthBoundOnce(t *testing.T) {
	now := time.Now()
	var store supplierSessions
	require.True(t, store.allow(4, now))
	a := &supplier.Authorization{SessionID: "fixture", State: "expected", Code: "single"}
	store.sessions[a.SessionID] = supplierSession{owner: 4, platform: "openai", state: "expected", expiry: now.Add(time.Minute)}
	require.False(t, store.take(8, "openai", a, now))
	require.False(t, store.take(4, "gemini", a, now))
	require.True(t, store.take(4, "openai", a, now))
	require.False(t, store.take(4, "openai", a, now))
	store.sessions[a.SessionID] = supplierSession{owner: 4, platform: "openai", state: "changed", expiry: now.Add(time.Minute)}
	require.False(t, store.take(4, "openai", a, now))
	store.sessions[a.SessionID] = supplierSession{owner: 4, platform: "openai", state: "expected", expiry: now}
	require.False(t, store.take(4, "openai", a, now))
	for range 5 {
		require.True(t, store.allow(4, now))
	}
	require.False(t, store.allow(4, now))
	require.True(t, store.allow(4, now.Add(time.Minute)))
}

func TestSupplierNativeAuthorizationLinks(t *testing.T) {
	h := &SupplierHandler{stableKey: true, openai: service.NewOpenAIOAuthService(nil, nil), claude: service.NewOAuthService(nil, nil), gemini: service.NewGeminiOAuthService(nil, nil, nil, nil, &config.Config{})}
	defer h.openai.Stop()
	defer h.claude.Stop()
	defer h.gemini.Stop()
	for _, platform := range []string{"openai", "anthropic", "gemini"} {
		t.Run(platform, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 20})
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/supplier/oauth/start", strings.NewReader(`{"platform":"`+platform+`"}`))
			h.StartOAuth(c)
			require.Equal(t, 200, w.Code)
			var res struct {
				Data struct {
					URL string `json:"auth_url"`
					ID  string `json:"session_id"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
			link, err := url.Parse(res.Data.URL)
			require.NoError(t, err)
			require.Equal(t, "https", link.Scheme)
			require.NotEmpty(t, link.Query().Get("state"))
			require.NotEmpty(t, link.Query().Get("code_challenge"))
			require.NotEmpty(t, res.Data.ID)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}
}
