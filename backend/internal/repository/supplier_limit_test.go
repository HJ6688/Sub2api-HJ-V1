package repository

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSupplierLimitSurvivesSchedulerProjection(t *testing.T) {
	now := time.Now()
	a := service.Account{Status: service.StatusActive, Schedulable: true}
	marker := "hj_supplier_limit_until"
	a.Extra = filterSchedulerExtra(map[string]any{marker: float64(now.Add(time.Hour).Unix())})
	require.False(t, a.IsSchedulable())
	require.False(t, a.IsCredentialUsableForShadow())
	a.Extra[marker] = float64(now.Add(-time.Hour).Unix())
	require.True(t, a.IsSchedulable())
	require.True(t, a.IsCredentialUsableForShadow())
	providerCooldown := now.Add(time.Hour)
	a.TempUnschedulableUntil = &providerCooldown
	require.False(t, a.IsSchedulable())
	require.False(t, a.IsCredentialUsableForShadow())
	a.TempUnschedulableUntil = nil
	a.Schedulable = false
	require.False(t, a.IsSchedulable())
}
