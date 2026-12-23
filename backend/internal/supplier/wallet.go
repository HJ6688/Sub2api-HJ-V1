package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/google/uuid"
	"strings"

	"github.com/shopspring/decimal"
)

const balanceCTE = `WITH earned AS (
    SELECT COALESCE(sum(e.amount+COALESCE(a.amount,0)) FILTER(WHERE e.available_at<=NOW()),0) AS matured,
           COALESCE(sum(e.amount+COALESCE(a.amount,0)) FILTER(WHERE e.available_at>NOW()),0) AS holding,
           count(*) AS requests,COALESCE(sum(e.input_tokens+e.output_tokens+e.cache_tokens),0) AS tokens
    FROM hj_supplier_earnings e LEFT JOIN hj_supplier_adjustments a ON a.earning_id=e.id WHERE e.supplier_id=$1
), withdrawals AS (
    SELECT COALESCE(sum(amount) FILTER(WHERE state IN ('pending','approved','processing')),0) AS reserved,
           COALESCE(sum(amount) FILTER(WHERE state='paid'),0) AS paid
    FROM hj_supplier_withdrawals WHERE supplier_id=$1
) `

func (s *Service) Summary(ctx context.Context, owner int64) (map[string]any, error) {
	items, err := queryJSON(ctx, s.db, balanceCTE+`SELECT jsonb_build_object(
      'currency','USD','available',(e.matured-w.reserved-w.paid)::text,'holding',e.holding::text,
      'reserved',w.reserved::text,'paid',w.paid::text,'earned',(e.matured+e.holding)::text,
      'requests',e.requests,'tokens',e.tokens,'minimum_withdrawal',(SELECT minimum_withdrawal::text FROM hj_supplier_settings),
      'frozen',COALESCE((SELECT frozen FROM hj_supplier_wallets WHERE user_id=$1),false))
      FROM earned e CROSS JOIN withdrawals w`, owner)
	if err != nil {
		return nil, err
	}
	return items[0], nil
}

func lockWallet(ctx context.Context, tx *sql.Tx, owner int64) (bool, error) {
	var frozen bool
	err := tx.QueryRowContext(ctx, `SELECT frozen FROM hj_supplier_wallets WHERE user_id=$1 FOR UPDATE`, owner).Scan(&frozen)
	if err == sql.ErrNoRows {
		return false, ErrNotFound
	}
	return frozen, err
}

func availableBalance(ctx context.Context, tx *sql.Tx, owner int64) (decimal.Decimal, error) {
	var value string
	err := tx.QueryRowContext(ctx, balanceCTE+`SELECT (e.matured-w.reserved-w.paid)::text FROM earned e CROSS JOIN withdrawals w`, owner).Scan(&value)
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.NewFromString(value)
}

func (s *Service) Withdraw(ctx context.Context, owner int64, in WithdrawalRequest) (int64, error) {
	amount, err := parseAmount(in.Amount)
	in.Payee = strings.TrimSpace(in.Payee)
	in.Name = strings.TrimSpace(in.Name)
	if err != nil || !operationPattern.MatchString(in.OperationID) || (!in.UseBound && len(in.Payee) < 3) || len(in.Payee) > 100 || in.Name == "" || len([]rune(in.Name)) > 64 || strings.ContainsAny(in.Payee+in.Name, "\r\n\x00") || (in.Channel != "alipay" && in.Channel != "wechat") {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	frozen, err := lockWallet(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	if in.UseBound {
		if in.Channel != "wechat" || in.Payee != "" {
			return 0, ErrInvalid
		}
		var encrypted, app string
		if err = tx.QueryRowContext(ctx, `SELECT wechat_openid_encrypted,wechat_app_id FROM hj_supplier_wallets WHERE user_id=$1`, owner).Scan(&encrypted, &app); err != nil {
			return 0, err
		}
		g := s.gateways[in.Channel]
		if g == nil || app == "" || !strings.HasSuffix(g.Identity(), ":"+app) || encrypted == "" {
			return 0, ErrPayoutUnavailable
		}
		in.Payee, err = s.secrets.Decrypt(encrypted)
		if err != nil {
			return 0, err
		}
	}
	details, _ := json.Marshal(Recipient{Payee: in.Payee, Name: in.Name})
	var oldID int64
	var oldAmount, oldPayout, oldChannel string
	err = tx.QueryRowContext(ctx, `SELECT id,amount::text,payout_encrypted,COALESCE(channel,'') FROM hj_supplier_withdrawals WHERE supplier_id=$1 AND operation_id=$2`, owner, in.OperationID).Scan(&oldID, &oldAmount, &oldPayout, &oldChannel)
	if err == nil {
		previous, e := s.secrets.Decrypt(oldPayout)
		if e != nil {
			return 0, e
		}
		prior, e := decimal.NewFromString(oldAmount)
		if e != nil {
			return 0, e
		}
		if !prior.Equal(amount) || previous != string(details) || oldChannel != in.Channel {
			return 0, ErrConflict
		}
		return oldID, tx.Commit()
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	if frozen {
		return 0, ErrFunds
	}
	available, err := availableBalance(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	if available.LessThan(amount) {
		return 0, ErrFunds
	}
	gateway := s.gateways[in.Channel]
	if gateway == nil {
		return 0, ErrPayoutUnavailable
	}
	settings, err := s.settings(ctx, tx, true)
	if err != nil {
		return 0, err
	}
	quote, err := settings.quote(amount)
	if err != nil {
		return 0, err
	}
	if in.Revision != quote.Revision || in.NetCents != quote.NetCents {
		return 0, ErrConflict
	}
	encrypted, err := s.secrets.Encrypt(string(details))
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO hj_supplier_withdrawals(supplier_id,operation_id,amount,payout_encrypted,channel,merchant_order,merchant_identity,usd_cny,fee_mode,fee_value,fee_cents,net_cents)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, owner, in.OperationID, amount.StringFixed(8), encrypted, in.Channel, strings.ReplaceAll(uuid.NewString(), "-", ""), gateway.Identity(), settings.Exchange, settings.FeeMode, settings.FeeValue, quote.FeeCents, quote.NetCents).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err = audit(ctx, tx, owner, owner, "withdrawal.request", id, map[string]any{"amount": amount.StringFixed(8), "channel": in.Channel, "quote": quote}); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Service) Withdrawals(ctx context.Context, owner int64, admin bool, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('id',id,'supplier_id',supplier_id,'amount',amount::text,
      'channel',channel,'usd_cny',usd_cny::text,'fee_cents',fee_cents,'net_cents',net_cents,
 'confirmation_required',confirmation_encrypted<>'' AND state='processing','state',state,'note',note,'payment_reference',payment_reference,'created_at',created_at,'updated_at',updated_at)
      FROM hj_supplier_withdrawals WHERE ($2 OR supplier_id=$1) ORDER BY id DESC LIMIT $3 OFFSET $4`, owner, admin, limit, offset)
}

func (s *Service) PayoutDetails(ctx context.Context, actor, id int64) (string, error) {
	var owner int64
	var encrypted string
	err := s.db.QueryRowContext(ctx, `SELECT supplier_id,payout_encrypted FROM hj_supplier_withdrawals WHERE id=$1`, id).Scan(&owner, &encrypted)
	if err == sql.ErrNoRows {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	details, err := s.secrets.Decrypt(encrypted)
	if err != nil {
		return "", err
	}
	if err = audit(ctx, s.db, actor, owner, "withdrawal.payout_view", id, map[string]any{}); err != nil {
		return "", err
	}
	return details, nil
}

func (s *Service) Freeze(ctx context.Context, actor, owner int64, frozen bool, reason string) error {
	if strings.TrimSpace(reason) == "" || len(reason) > 1000 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = lockWallet(ctx, tx, owner); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE hj_supplier_wallets SET frozen=$2 WHERE user_id=$1`, owner, frozen); err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, owner, "wallet.freeze", owner, map[string]any{"frozen": frozen, "reason": reason}); err != nil {
		return err
	}
	return tx.Commit()
}

// Reverse is an idempotent full reversal; native customer refunds are handled separately.
func (s *Service) Reverse(ctx context.Context, actor, id int64, reason string) error {
	if strings.TrimSpace(reason) == "" || len(reason) > 1000 {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var owner int64
	err = tx.QueryRowContext(ctx, `SELECT supplier_id FROM hj_supplier_earnings WHERE id=$1`, id).Scan(&owner)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err = lockWallet(ctx, tx, owner); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO hj_supplier_adjustments(supplier_id,earning_id,amount,reason,actor_id)
      SELECT supplier_id,id,-amount,$2,$3 FROM hj_supplier_earnings WHERE id=$1 ON CONFLICT(earning_id) DO NOTHING`, id, reason, actor)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		if err = audit(ctx, tx, actor, owner, "earning.reverse", id, map[string]any{"reason": reason}); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) Audit(ctx context.Context, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT to_jsonb(a) FROM hj_supplier_audit a ORDER BY id DESC LIMIT $1 OFFSET $2`, limit, offset)
}
