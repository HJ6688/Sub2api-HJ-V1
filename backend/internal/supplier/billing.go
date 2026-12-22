// Package supplier is the isolated HJ hosting and settlement extension.
package supplier

import (
	"context"
	"database/sql"
	"fmt"
	"math"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Accrue runs AFTER the native billing effects and BEFORE the SAME transaction commits.
// Both single-request and batch billing call this hook only for claimed requests.
// Ownership and rates are immutable snapshots in the earned row. A paused/retired
// account can still finish an in-flight request, so its contribution is retained.
func Accrue(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand, result *service.UsageBillingApplyResult) error {
	collected := cmd.BalanceCost
	if math.IsNaN(collected) || math.IsInf(collected, 0) || math.IsNaN(cmd.SubscriptionCost) || math.IsInf(cmd.SubscriptionCost, 0) {
		return fmt.Errorf("supplier billing amount is not finite")
	}
	if result.NewBalance != nil && *result.NewBalance < 0 {
		collected = math.Max(0, collected+*result.NewBalance)
	}
	_, err := tx.ExecContext(ctx, `
        INSERT INTO hj_supplier_earnings
          (supplier_id, hosting_id, account_id, request_id, api_key_id, model,
           input_tokens, output_tokens, cache_tokens, image_count,
           balance_cost, subscription_cost, collected_cost, share_bps, subscription_share_bps,
           amount, exclusion, available_at)
        SELECT h.supplier_id, h.id, $1, $2, $3, $4, $5, $6, $7, $8,
           GREATEST($9::numeric,0), GREATEST($10::numeric,0), GREATEST($11::numeric,0),
           h.share_bps, h.subscription_share_bps,
           CASE WHEN h.supplier_id = $12 THEN 0 ELSE
             trunc((GREATEST($11::numeric,0)*h.share_bps +
                    GREATEST($10::numeric,0)*h.subscription_share_bps)/10000,8) END,
           CASE WHEN h.supplier_id = $12 THEN 'self_usage'
                WHEN $9::numeric > $11::numeric THEN 'uncollected_debt' ELSE '' END,
           NOW() + make_interval(days => h.hold_days)
        FROM hj_supplier_accounts h
        WHERE h.account_id = $1 AND h.activated_at IS NOT NULL
        ON CONFLICT (request_id, api_key_id) DO NOTHING`,
		cmd.AccountID, cmd.RequestID, cmd.APIKeyID, cmd.Model, cmd.InputTokens,
		cmd.OutputTokens, cmd.CacheCreationTokens+cmd.CacheReadTokens, cmd.ImageCount,
		cmd.BalanceCost, cmd.SubscriptionCost, collected, cmd.UserID)
	return err
}
