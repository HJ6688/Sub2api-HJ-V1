package supplier

import (
	"context"
	"database/sql"
	"strings"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const balanceCTE = `WITH earned AS (
    SELECT COALESCE(sum(e.amount+COALESCE(a.amount,0)) FILTER(WHERE e.available_at<=NOW()),0) AS matured,
           COALESCE(sum(e.amount+COALESCE(a.amount,0)) FILTER(WHERE e.available_at>NOW()),0) AS holding,
           count(*) AS requests,COALESCE(sum(e.input_tokens+e.output_tokens+e.cache_tokens),0) AS tokens
    FROM hj_supplier_earnings e LEFT JOIN hj_supplier_adjustments a ON a.earning_id=e.id WHERE e.supplier_id=$1
), withdrawals AS (
    SELECT COALESCE(sum(amount) FILTER(WHERE state IN ('pending','approved')),0) AS reserved,
           COALESCE(sum(amount) FILTER(WHERE state='paid'),0) AS paid
    FROM hj_supplier_withdrawals WHERE supplier_id=$1
) `

func (s *Service) Summary(ctx context.Context, owner int64) (map[string]any, error) {
	items, err := queryJSON(ctx, s.db, balanceCTE+`SELECT jsonb_build_object(
      'currency','USD','available',(e.matured-w.reserved-w.paid)::text,'holding',e.holding::text,
      'reserved',w.reserved::text,'paid',w.paid::text,'earned',(e.matured+e.holding)::text,
      'requests',e.requests,'tokens',e.tokens,'minimum_withdrawal','10.00000000',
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
	if err != nil || amount.LessThan(decimal.NewFromInt(10)) || !operationPattern.MatchString(in.OperationID) || len(strings.TrimSpace(in.PayoutDetails)) < 5 || len(in.PayoutDetails) > 2000 {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	frozen, err := lockWallet(ctx, tx, owner)
	if err != nil {
		return 0, err
	}
	var oldID int64
	var oldAmount, oldPayout string
	err = tx.QueryRowContext(ctx, `SELECT id,amount::text,payout_encrypted FROM hj_supplier_withdrawals WHERE supplier_id=$1 AND operation_id=$2`, owner, in.OperationID).Scan(&oldID, &oldAmount, &oldPayout)
	if err == nil {
		previous, e := s.secrets.Decrypt(oldPayout)
		if e != nil {
			return 0, e
		}
		prior, e := decimal.NewFromString(oldAmount)
		if e != nil {
			return 0, e
		}
		if !prior.Equal(amount) || previous != in.PayoutDetails {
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
	encrypted, err := s.secrets.Encrypt(in.PayoutDetails)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO hj_supplier_withdrawals(supplier_id,operation_id,amount,payout_encrypted) VALUES($1,$2,$3,$4) RETURNING id`, owner, in.OperationID, amount.StringFixed(8), encrypted).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err = audit(ctx, tx, owner, owner, "withdrawal.request", id, map[string]any{"amount": amount.StringFixed(8)}); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (s *Service) ChangeWithdrawal(ctx context.Context, actor, id int64, action, note, reference string, admin bool) error {
	if len(note) > 1000 || len(reference) > 200 {
		return ErrInvalid
	}
	reference = strings.TrimSpace(reference)
	if action != "cancel" && !admin {
		return ErrNotFound
	}
	if action != "cancel" && action != "approve" && action != "reject" && action != "paid" {
		return ErrInvalid
	}
	if (action == "reject" && strings.TrimSpace(note) == "") || (action == "paid" && reference == "") {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner int64
	err = tx.QueryRowContext(ctx, `SELECT supplier_id FROM hj_supplier_withdrawals WHERE id=$1 AND ($2 OR supplier_id=$3)`, id, admin, actor).Scan(&owner)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	// Every wallet debit, release and correction takes this lock first.
	frozen, err := lockWallet(ctx, tx, owner)
	if err != nil {
		return err
	}
	var state string
	var oldReference sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT state,payment_reference FROM hj_supplier_withdrawals WHERE id=$1 FOR UPDATE`, id).Scan(&state, &oldReference)
	if err != nil {
		return err
	}
	target := map[string]string{"cancel": "cancelled", "approve": "approved", "reject": "rejected", "paid": "paid"}[action]
	if state == target {
		if action == "paid" && oldReference.String != reference {
			return ErrConflict
		}
		return nil
	}
	if (action == "cancel" || action == "approve") && state != "pending" {
		return ErrConflict
	}
	if action == "paid" && state != "approved" {
		return ErrConflict
	}
	if action == "reject" && state != "pending" && state != "approved" {
		return ErrConflict
	}
	if action == "approve" || action == "paid" {
		if frozen {
			return ErrFunds
		}
		available, e := availableBalance(ctx, tx, owner)
		if e != nil {
			return e
		}
		// A later reversal may make the reserved payout unfunded.
		if available.IsNegative() {
			return ErrFunds
		}
	}
	var ref any
	if action == "paid" {
		ref = reference
	}
	_, err = tx.ExecContext(ctx, `UPDATE hj_supplier_withdrawals SET state=$2,note=$3,payment_reference=$4,reviewed_by=$5,updated_at=NOW() WHERE id=$1`, id, target, note, ref, actor)
	if err != nil {
		if p, ok := err.(*pq.Error); ok && p.Code == "23505" {
			return ErrConflict
		}
		return err
	}
	if err = audit(ctx, tx, actor, owner, "withdrawal."+action, id, map[string]any{"before": state, "after": target, "reference": reference, "note": note}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) Withdrawals(ctx context.Context, owner int64, admin bool, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('id',id,'supplier_id',supplier_id,'amount',amount::text,
      'state',state,'note',note,'payment_reference',payment_reference,'created_at',created_at,'updated_at',updated_at)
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
	defer tx.Rollback()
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
	defer tx.Rollback()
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
