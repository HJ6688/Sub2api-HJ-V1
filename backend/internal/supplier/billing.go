// Package supplier is the isolated HJ hosting and settlement extension.
package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

// Price the entire batch together, without changing native customer charges.
// No user ID, customer key or request content is returned by supplier views.
type billingRow struct {
	Seq          int      `json:"seq"`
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
		r := billingRow{Seq: i, Account: c.AccountID, Request: c.RequestID, Key: c.APIKeyID, Customer: c.UserID, Model: c.Model, Input: max(0, c.InputTokens),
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
	dayEnd, monthEnd := periodEnds(time.Now())
	posted, err := tx.QueryContext(ctx, `WITH usage_rows AS (
 SELECT x.*,COALESCE(g.debit_gift,0) AS debit,
 sum(x.collected) OVER (PARTITION BY x.customer ORDER BY x.seq ROWS UNBOUNDED PRECEDING) running,
 sum(x.collected) OVER (PARTITION BY x.customer) total
 FROM jsonb_to_recordset($1::jsonb) AS x(seq integer,account bigint, request text,key_id bigint,customer bigint,
 model text,inputs bigint,outputs bigint,cache_read bigint,cache_write bigint,images integer,
 balance numeric,collected numeric,subscription numeric,cost numeric)
 LEFT JOIN hj_supplier_gifts g ON g.user_id=x.customer AND g.debit_tx=txid_current()
 ), allocated AS (
 SELECT u.*,CASE WHEN total>0 AND debit>0 THEN
   round(debit*running/total,8)-round(debit*(running-collected)/total,8)
 ELSE 0 END gift FROM usage_rows u
 ), priced AS (
 SELECT x.*,h.supplier_id,h.id hosting_id,s.hold_days,s.gift_percent,r.id rule_id,
 x.collected+x.subscription-x.gift+round(x.gift*s.gift_percent*0.01,8) AS eligible,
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
 FROM allocated x
 JOIN hj_supplier_accounts h ON h.account_id=x.account AND h.activated_at IS NOT NULL
 LEFT JOIN hj_supplier_model_costs r ON r.platform=h.platform AND r.model=btrim(x.model) AND r.active
 CROSS JOIN hj_supplier_settings s
 ), bill AS (
 SELECT *,round(eligible-deduction,8) AS profit FROM priced
 ), split AS (
 SELECT *,CASE WHEN supplier_id=customer OR profit IS NULL OR profit<=0 THEN 0
 ELSE trunc(profit*$2::numeric/10000,8) END AS earned FROM bill
 ), posted AS (
 INSERT INTO hj_supplier_earnings
 (supplier_id,hosting_id,account_id,request_id,api_key_id,model,input_tokens,output_tokens,cache_tokens,image_count,
 balance_cost,subscription_cost,collected_cost,share_bps,subscription_share_bps,platform_cost,profit,platform_share,basis,
 amount,exclusion,available_at,cost_rule_id,native_cost,cache_read_tokens,cache_write_tokens,gift_cost,gift_percent,eligible_income)
 SELECT supplier_id,hosting_id,account,request,key_id,model,inputs,outputs,cache_read+cache_write,images,balance,subscription,collected,
 $2,$2,deduction,profit,profit-earned,'model_v2',earned,
 CASE WHEN supplier_id=customer THEN 'self_usage' WHEN deduction IS NULL THEN 'missing_cost'
 WHEN balance>collected THEN 'uncollected_debt'
 WHEN gift>0 AND eligible=0 THEN 'gift_only' WHEN profit<=0 THEN 'no_profit' ELSE '' END,
 NOW()+make_interval(days=>hold_days),rule_id,cost,cache_read,cache_write,gift,gift_percent,eligible
 FROM split ON CONFLICT (request_id,api_key_id) DO NOTHING`+countPostedUsage, string(raw), SupplierBPS, dayEnd, monthEnd)
	if err != nil {
		return err
	}
	defer func() { _ = posted.Close() }()
	ids := make([]int64, 0, len(rows))
	for posted.Next() {
		var id int64
		if err = posted.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err = posted.Err(); err != nil {
		return err
	}
	return syncLimits(ctx, tx, ids)
}
