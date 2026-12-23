package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type ContributionLimits map[string]string

type LimitUpdate struct {
	Revision int64              `json:"revision"`
	Limits   ContributionLimits `json:"limits"`
}

// Keep exact USD decimals, and disallow accidental fractional request/token
// counts. A zero personal cap removes the override but never the site cap.
func (l ContributionLimits) encode(site ContributionLimits) (string, error) {
	clean := ContributionLimits{}
	for key, v := range l {
		switch key {
		case "day_amount", "month_amount":
		case "day_tokens", "month_tokens", "day_requests", "month_requests":
			if strings.Contains(v, ".") {
				return "", ErrInvalid
			}
		default:
			return "", ErrInvalid
		}
		if v == "" {
			continue
		}
		if !amountPattern.MatchString(v) {
			return "", ErrInvalid
		}
		n, err := decimal.NewFromString(v)
		if err != nil {
			return "", ErrInvalid
		}
		if n.IsZero() {
			continue
		}
		if maximum := site[key]; maximum != "" {
			bound, err := decimal.NewFromString(maximum)
			if err != nil || (bound.IsPositive() && n.GreaterThan(bound)) {
				return "", ErrInvalid
			}
		}
		clean[key] = n.String()
	}
	raw, err := json.Marshal(clean)
	return string(raw), err
}

func (s *Service) SaveLimits(ctx context.Context, owner, id int64, change LimitUpdate) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var siteJSON []byte
	if err = tx.QueryRowContext(ctx, "SELECT contribution_limits FROM hj_supplier_settings WHERE singleton FOR SHARE").Scan(&siteJSON); err != nil {
		return err
	}
	var site ContributionLimits
	if err = json.Unmarshal(siteJSON, &site); err != nil {
		return err
	}
	raw, err := change.Limits.encode(site)
	if err != nil {
		return err
	}
	var accountID int64
	err = tx.QueryRowContext(ctx, `UPDATE hj_supplier_accounts SET contribution_limits=$1::jsonb,
        limit_revision=limit_revision+1,updated_at=now()
        WHERE id=$2 AND supplier_id=$3 AND limit_revision=$4 AND state IN ('active','paused')
        RETURNING account_id`, raw, id, owner, change.Revision).Scan(&accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if err = syncLimits(ctx, tx, []int64{id}); err != nil {
		return err
	}
	if err = audit(ctx, tx, owner, owner, "account.limits", id, change); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx, accountID, false)
	return nil
}

func periodEnds(now time.Time) (time.Time, time.Time) {
	return timezone.StartOfDay(now).AddDate(0, 0, 1), timezone.StartOfMonth(now).AddDate(0, 1, 0)
}

// Append to the earnings INSERT: only newly inserted earnings advance
// counters. Lock counters in hosting order, including mixed-account batches.
const countPostedUsage = `
 RETURNING hosting_id,balance_cost+subscription_cost AS charged,
    input_tokens+output_tokens+cache_tokens AS tokens
 ), grouped AS (
 SELECT hosting_id,sum(charged) amount,count(*) requests,sum(tokens)::bigint tokens
 FROM posted GROUP BY hosting_id
 )
 INSERT INTO hj_supplier_period_usage AS u
 (hosting_id,day_end,month_end,day_amount,day_requests,day_tokens,month_amount,month_requests,month_tokens)
 SELECT hosting_id,$3,$4,amount,requests,tokens,amount,requests,tokens FROM grouped ORDER BY hosting_id
 ON CONFLICT(hosting_id) DO UPDATE SET
    day_amount=EXCLUDED.day_amount+CASE WHEN u.day_end=EXCLUDED.day_end THEN u.day_amount ELSE 0 END,
    day_requests=EXCLUDED.day_requests+CASE WHEN u.day_end=EXCLUDED.day_end THEN u.day_requests ELSE 0 END,
    day_tokens=EXCLUDED.day_tokens+CASE WHEN u.day_end=EXCLUDED.day_end THEN u.day_tokens ELSE 0 END,
    month_amount=EXCLUDED.month_amount+CASE WHEN u.month_end=EXCLUDED.month_end THEN u.month_amount ELSE 0 END,
    month_requests=EXCLUDED.month_requests+CASE WHEN u.month_end=EXCLUDED.month_end THEN u.month_requests ELSE 0 END,
    month_tokens=EXCLUDED.month_tokens+CASE WHEN u.month_end=EXCLUDED.month_end THEN u.month_tokens ELSE 0 END,
    day_end=EXCLUDED.day_end,month_end=EXCLUDED.month_end
 RETURNING hosting_id`

// Independent time gate: never toggle schedulable, reset a provider cooldown,
// or reactivate an account on a timer. The scheduler compares the timestamp
// at read time, so a manual suspension survives either period boundary.
func syncLimits(ctx context.Context, tx *sql.Tx, ids []int64) error {
	if ids != nil && len(ids) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `WITH target AS (
        SELECT h.account_id,extract(epoch FROM hj_supplier_limit_end(u,s.contribution_limits,h.contribution_limits))::bigint AS until_sec
        FROM hj_supplier_period_usage u JOIN hj_supplier_accounts h ON h.id=u.hosting_id
        CROSS JOIN hj_supplier_settings s
        WHERE ($1::bigint[] IS NULL OR h.id=ANY($1)) AND h.account_id IS NOT NULL AND h.state<>'retired'
    ), changed AS (
        UPDATE accounts a SET extra=CASE WHEN t.until_sec IS NULL THEN a.extra-'hj_supplier_limit_until'
            ELSE jsonb_set(COALESCE(a.extra,'{}'::jsonb),'{hj_supplier_limit_until}',to_jsonb(t.until_sec)) END,
            updated_at=now()
        FROM target t WHERE a.id=t.account_id AND a.deleted_at IS NULL
            AND (a.extra->>'hj_supplier_limit_until') IS DISTINCT FROM t.until_sec::text
        RETURNING a.id
    )
    INSERT INTO scheduler_outbox(event_type,account_id) SELECT 'account_changed',id FROM changed`, pq.Array(ids))
	return err
}
