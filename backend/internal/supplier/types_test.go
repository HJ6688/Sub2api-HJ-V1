package supplier

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSupplierCredentialWhitelist(t *testing.T) {
	for _, platform := range []string{"openai", "anthropic", "gemini"} {
		req := Submission{Name: "account", Platform: platform, Type: "oauth", Consent: true, OperationID: "test-1234", Credentials: map[string]any{"access_token": "test-only-token", "expires_at": int64(1800000000)}}
		require.NoError(t, validateSubmission(req))
		for _, field := range []string{"base_url", "headers", "model_mapping", "password", "session_cookie", "proxy_id", "client_secret"} {
			req.Credentials[field] = "forbidden"
			require.ErrorIs(t, validateSubmission(req), ErrInvalid)
			delete(req.Credentials, field)
		}
		req.Consent = false
		require.ErrorIs(t, validateSubmission(req), ErrInvalid)
	}
}
func TestSupplierAmountPrecision(t *testing.T) {
	for _, value := range []string{"1e4", "+10", "-10", "0", "00.10", "0.000000001", "NaN", " 10"} {
		_, err := parseAmount(value)
		require.ErrorIs(t, err, ErrInvalid)
	}
	value, err := parseAmount("10.00000001")
	require.NoError(t, err)
	require.Equal(t, "10.00000001", value.String())
}
