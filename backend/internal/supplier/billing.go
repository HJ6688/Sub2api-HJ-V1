// Package supplier is the isolated HJ hosting and settlement extension.
package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

// Use one SQL statement per native billing transaction, including batch lanes.
// No user ID, customer key or request content is returned by supplier views.
type billingRow struct {
	Account      int64    `json:"account"`
	Request      string   `json:"request"`
	Key          int64    `json:"key_id"`
	Customer     int64    `json:"customer"`
	Model        string   `json:"model"`
	Input        int      `json:"inputs"`
	Output       int      `json:"outputs"`
	CacheRead    int      `json:"cache_read"`
	CacheWrite   int      `json:"cache_write"`
	Images       int      `json:"images"`
	Balance      float64  `json:"balance"`
	Collected    float64  `json:"collected"`
	Subscription float64  `json:"subscription"`
	Cost         *float64 `json:"cost"`
}

// Accrue is called after native billing effects, before committing the same
// transaction. An in-flight request may complete after hosting is paused.
func Accrue(ctx context.Context, tx *sql.Tx, cmds []*service.UsageBillingCommand, outcomes []service.UsageBillingBatchOutcome) error {
	rows := make([]billingRow, 0, len(cmds))
	for i, c := range cmds {
		result := outcomes[i].Result
		if result == nil || !result.Applied || outcomes[i].Err != nil {
			continue
		}
		r := billingRow{Account: c.AccountID, Request: c.RequestID, Key: c.APIKeyID, Customer: c.UserID, Model: c.Model, Input: max(0, c.InputTokens),
			Output: max(0, c.OutputTokens), CacheRead: max(0, c.CacheReadTokens), CacheWrite: max(0, c.CacheCreationTokens), Images: max(0, c.ImageCount), Balance: math.Max(0, c.BalanceCost)}
		if c.AccountStatsCostUSD != nil {
			cost := *c.AccountStatsCostUSD
			if cost >= 0 && !math.IsInf(cost, 0) && !math.IsNaN(cost) {
				r.Cost = &cost
			}
		}
		if result.NewBalance != nil {
			r.Collected = r.Balance
			if *result.NewBalance < 0 {
				paid := decimal.NewFromFloat(r.Balance).Add(decimal.NewFromFloat(*result.NewBalance)).Round(service.UsageBillingMonetaryScale)
				r.Collected = math.Max(0, paid.InexactFloat64())
			}
		}
		if c.SubscriptionID != nil {
			r.Subscription = math.Max(0, c.SubscriptionCost)
		}
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return nil
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `WITH priced AS (
 SELECT x.*,h.supplier_id,h.id hosting_id,s.hold_days,r.id rule_id,
 CASE WHEN r.mode='native' THEN x.cost
      WHEN r.mode='operating' THEN round(CASE r.method
        WHEN 'usage' THEN x.images*r.image_each + CASE
          WHEN x.images>0 AND r.image_policy='images_only' THEN 0
          ELSE (x.inputs*r.input_per_million + x.outputs*r.output_per_million
          + x.cache_read*r.cache_read_per_million + x.cache_write*r.cache_write_per_million) * 0.000001
          END
        WHEN 'fixed' THEN r.value
        WHEN 'percent' THEN (x.collected+x.subscription)*r.value*0.01
      END,8)
      ELSE 0 END AS deduction
 FROM jsonb_to_recordset($1::jsonb) AS x(account bigint, request text,key_id bigint,customer bigint,
 model text,inputs bigint,outputs bigint,cache_read bigint,cache_write bigint,images integer,
 balance numeric,collected numeric,subscription numeric,cost numeric)
 JOIN hj_supplier_accounts h ON h.account_id=x.account AND h.activated_at IS NOT NULL
 LEFT JOIN hj_supplier_model_costs r ON r.platform=h.platform AND r.model=btrim(x.model) AND r.active
 CROSS JOIN hj_supplier_settings s
 ), bill AS (
 SELECT *,round(collected+subscription-deduction,8) AS profit FROM priced
 ), split AS (
 SELECT *,CASE WHEN supplier_id=customer OR profit IS NULL OR profit<=0 THEN 0
 ELSE trunc(profit*$2::numeric/10000,8) END AS earned FROM bill
 )
 INSERT INTO hj_supplier_earnings
 (supplier_id,hosting_id,account_id,request_id,api_key_id,model,input_tokens,output_tokens,cache_tokens,image_count,
 balance_cost,subscription_cost,collected_cost,share_bps,subscription_share_bps,platform_cost,profit,platform_share,basis,
 amount,exclusion,available_at,cost_rule_id,native_cost,cache_read_tokens,cache_write_tokens)
 SELECT supplier_id,hosting_id,account,request,key_id,model,inputs,outputs,cache_read+cache_write,images,balance,subscription,collected,
 $2,$2,deduction,profit,profit-earned,'model_v2',earned,
 CASE WHEN supplier_id=customer THEN 'self_usage' WHEN deduction IS NULL THEN 'missing_cost'
 WHEN balance>collected THEN 'uncollected_debt' WHEN profit<=0 THEN 'no_profit' ELSE '' END,
 NOW()+make_interval(days=>hold_days),rule_id,cost,cache_read,cache_write
 FROM split ON CONFLICT (request_id,api_key_id) DO NOTHING`, string(raw), SupplierBPS)
	return err
}
