package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var ErrPayoutUnavailable = errors.New("payout channel not configured")

type Recipient struct {
	Payee string `json:"payee"`
	Name  string `json:"name"`
}
type Order struct {
	Number string
	Cents  int64
	Recipient
}
type Confirmation struct {
	AppID    string `json:"appId"`
	Merchant string `json:"mchId"`
	Package  string `json:"package"`
}
type TransferResult struct {
	State     string
	Reference string
	Confirm   *Confirmation
}
type Gateway interface {
	Identity() string
	Transfer(context.Context, Order) (TransferResult, error)
	Query(context.Context, Order) (TransferResult, error)
}

func (s *Service) WithGateways(g map[string]Gateway) *Service { s.gateways = g; return s }

func (s *Service) order(ctx context.Context, tx *sql.Tx, id int64) (Gateway, Order, error) {
	var ch, identity, encrypted string
	var o Order
	err := tx.QueryRowContext(ctx, `SELECT channel,merchant_identity,merchant_order,net_cents,payout_encrypted FROM hj_supplier_withdrawals WHERE id=$1`, id).Scan(&ch, &identity, &o.Number, &o.Cents, &encrypted)
	if err != nil {
		return nil, o, err
	}
	g := s.gateways[ch]
	if g == nil || g.Identity() != identity {
		return nil, o, ErrPayoutUnavailable
	}
	details, err := s.secrets.Decrypt(encrypted)
	if err != nil {
		return nil, o, err
	}
	if json.Unmarshal([]byte(details), &o.Recipient) != nil || o.Name == "" || o.Payee == "" || o.Cents <= 0 {
		return nil, o, ErrInvalid
	}
	return g, o, nil
}

// Reserve before sending. Only the transaction that changes pending to
// processing may initiate a payment. Retries and the worker only query it.
func (s *Service) ChangeWithdrawal(ctx context.Context, actor, id int64, action, note string, admin bool) error {
	if len(note) > 1000 || (!admin && action != "cancel") || (admin && action != "reject" && action != "approve") || (action == "reject" && strings.TrimSpace(note) == "") {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var owner int64
	err = tx.QueryRowContext(ctx, `SELECT supplier_id FROM hj_supplier_withdrawals WHERE id=$1 AND ($2 OR supplier_id=$3)`, id, admin, actor).Scan(&owner)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	frozen, err := lockWallet(ctx, tx, owner)
	if err != nil {
		return err
	}
	var state string
	if err = tx.QueryRowContext(ctx, `SELECT state FROM hj_supplier_withdrawals WHERE id=$1 FOR UPDATE`, id).Scan(&state); err != nil {
		return err
	}
	target := map[string]string{"approve": "processing", "reject": "rejected", "cancel": "cancelled"}[action]
	if state == target || (action == "approve" && state == "paid") {
		return nil
	}
	if state != "pending" {
		return ErrConflict
	}
	var gateway Gateway
	var o Order
	if action == "approve" {
		if frozen {
			return ErrFunds
		}
		if actor == owner {
			return ErrConflict
		}
		available, e := availableBalance(ctx, tx, owner)
		if e != nil {
			return e
		}
		if available.IsNegative() {
			return ErrFunds
		}
		gateway, o, err = s.order(ctx, tx, id)
		if err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE hj_supplier_withdrawals SET state=$2,note=$3,reviewed_by=$4,updated_at=NOW(),next_query_at=NOW()+INTERVAL '1 minute' WHERE id=$1`, id, target, note, actor)
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, owner, "withdrawal."+action, id, map[string]any{"state": target, "note": note}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil || gateway == nil {
		return err
	}
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	result, e := gateway.Transfer(sendCtx, o)
	if e != nil {
		return nil
	} // Unknown outcome stays reserved for reconciliation.
	return s.recordTransfer(sendCtx, id, owner, result)
}

func (s *Service) recordTransfer(ctx context.Context, id, owner int64, result TransferResult) error {
	if result.State != "paid" && result.State != "failed" && result.Confirm == nil {
		return nil
	}
	var ref any
	var encrypted string
	switch result.State {
	case "paid":
		if strings.TrimSpace(result.Reference) == "" {
			return ErrInvalid
		}
		ref = result.Reference
	case "failed":
	case "processing":
		if result.Confirm == nil || result.Confirm.Package == "" {
			return nil
		}
		raw, _ := json.Marshal(result.Confirm)
		var err error
		encrypted, err = s.secrets.Encrypt(string(raw))
		if err != nil {
			return err
		}
	default:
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
	res, err := tx.ExecContext(ctx, `UPDATE hj_supplier_withdrawals SET state=$2,payment_reference=$3,
 confirmation_encrypted=$4,updated_at=NOW() WHERE id=$1 AND state='processing' AND supplier_id=$5`, id, result.State, ref, encrypted, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	if err = audit(ctx, tx, 0, owner, "payout."+result.State, id, map[string]any{"reference": ref}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) Confirmation(ctx context.Context, owner, id int64) (Confirmation, error) {
	var c Confirmation
	var encrypted string
	err := s.db.QueryRowContext(ctx, `SELECT confirmation_encrypted FROM hj_supplier_withdrawals WHERE supplier_id=$1 AND id=$2 AND state='processing' AND channel='wechat' AND confirmation_encrypted<>''`, owner, id).Scan(&encrypted)
	if err == sql.ErrNoRows {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	raw, err := s.secrets.Decrypt(encrypted)
	if err != nil {
		return c, err
	}
	err = json.Unmarshal([]byte(raw), &c)
	return c, err
}

// Multiple application replicas can reconcile the same queue without double
// processing. No payer credentials or upstream error strings leave this package.
func (s *Service) ReconcileNext(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var id, owner int64
	err = tx.QueryRowContext(ctx, `WITH candidate AS (
 SELECT id FROM hj_supplier_withdrawals WHERE state='processing' AND next_query_at<=NOW()
 ORDER BY next_query_at LIMIT 1 FOR UPDATE SKIP LOCKED
 ) UPDATE hj_supplier_withdrawals w SET next_query_at=NOW()+INTERVAL '2 minutes'
 FROM candidate c WHERE w.id=c.id RETURNING w.id,w.supplier_id`).Scan(&id, &owner)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	g, o, readErr := s.order(ctx, tx, id)
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if readErr != nil {
		return true, readErr
	}
	result, err := g.Query(ctx, o)
	if err != nil {
		return true, err
	}
	return true, s.recordTransfer(ctx, id, owner, result)
}

func (s *Service) StartReconciliation() func() {
	if len(s.gateways) == 0 {
		return func() {}
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				for n := 0; n < 50 && ctx.Err() == nil; n++ {
					q, cancel := context.WithTimeout(ctx, 12*time.Second)
					found, _ := s.ReconcileNext(q)
					cancel()
					if !found {
						break
					}
				}
			}
		}
	}()
	return func() { stop(); <-done }
}
