package service

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestSupplierSnapshotDoesNotChangeNativeBill(t *testing.T) {
	p := &postUsageBillingParams{Cost: &CostBreakdown{TotalCost: 8, ActualCost: 10}, User: &User{ID: 1}, Account: &Account{ID: 2}, APIKey: &APIKey{ID: 3}, AccountRateMultiplier: 0.5}
	cmd := buildUsageBillingCommand("example", &UsageLog{}, p)
	require.NotNil(t, cmd.AccountStatsCostUSD)
	require.Equal(t, 4.0, *cmd.AccountStatsCostUSD)
	require.Equal(t, 10.0, cmd.BalanceCost)
	override := 3.0
	updated := buildUsageBillingCommand("example", &UsageLog{AccountStatsCost: &override}, p)
	require.Equal(t, 1.5, *updated.AccountStatsCostUSD)
	require.Equal(t, 10.0, updated.BalanceCost)
	require.Equal(t, cmd.RequestFingerprint, updated.RequestFingerprint)
}
