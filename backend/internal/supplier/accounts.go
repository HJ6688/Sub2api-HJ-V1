package supplier

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type Service struct {
	db       *sql.DB
	ent      *dbent.Client
	admin    service.AdminService
	accounts service.AccountRepository
	secrets  service.SecretEncryptor
}

func New(db *sql.DB, ent *dbent.Client, admin service.AdminService, accounts service.AccountRepository, secrets service.SecretEncryptor) *Service {
	return &Service{db: db, ent: ent, admin: admin, accounts: accounts, secrets: secrets}
}

func (s *Service) Submit(ctx context.Context, owner int64, in Submission) (int64, error) {
	if err := validateSubmission(in); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(in.Credentials)
	if err != nil {
		return 0, err
	}
	encrypted, err := s.secrets.Encrypt(string(raw))
	if err != nil {
		return 0, err
	}
	tokenKey := "access_token"
	if in.Type == "apikey" {
		tokenKey = "api_key"
	}
	sum := sha256.Sum256([]byte(in.Platform + "|" + in.Credentials[tokenKey].(string)))
	fingerprint := hex.EncodeToString(sum[:])
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO hj_supplier_wallets(user_id) VALUES($1) ON CONFLICT DO NOTHING`, owner); err != nil {
		return 0, err
	}
	var frozen bool
	if err = tx.QueryRowContext(ctx, `SELECT frozen FROM hj_supplier_wallets WHERE user_id=$1 FOR UPDATE`, owner).Scan(&frozen); err != nil {
		return 0, err
	}
	if frozen {
		return 0, ErrFunds
	}
	var oldID int64
	var oldFP, oldName, oldType string
	err = tx.QueryRowContext(ctx, `SELECT id,credential_fingerprint,name,account_type FROM hj_supplier_accounts WHERE supplier_id=$1 AND operation_id=$2`, owner, in.OperationID).Scan(&oldID, &oldFP, &oldName, &oldType)
	if err == nil {
		if oldFP != fingerprint || oldName != in.Name || oldType != in.Type {
			return 0, ErrConflict
		}
		return oldID, tx.Commit()
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM hj_supplier_accounts WHERE supplier_id=$1 AND state NOT IN ('retired','rejected')`, owner).Scan(&count); err != nil {
		return 0, err
	}
	if count >= 100 {
		return 0, fmt.Errorf("%w: at most 100 hosted accounts per supplier", ErrInvalid)
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO hj_supplier_accounts(supplier_id,name,platform,account_type,credentials_encrypted,credential_fingerprint,operation_id)
      VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id`, owner, in.Name, in.Platform, in.Type, encrypted, fingerprint, in.OperationID).Scan(&id)
	if err != nil {
		if p, ok := err.(*pq.Error); ok && p.Code == "23505" {
			return 0, ErrConflict
		}
		return 0, err
	}
	if err = audit(ctx, tx, owner, owner, "account.submit", id, map[string]any{"platform": in.Platform}); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// Native creation, group binding, ownership and audit either all commit or all roll back.
func (s *Service) ReviewAccount(ctx context.Context, actor, id int64, in Review) error {
	if len(in.Note) > 1000 || (in.Action != "approve" && in.Action != "reject") {
		return ErrInvalid
	}
	if in.Action == "approve" && (in.ShareBPS < 0 || in.ShareBPS > 10000 || in.SubscriptionShareBPS < 0 || in.SubscriptionShareBPS > 10000 || in.HoldDays < 0 || in.HoldDays > 90 || len(in.GroupIDs) == 0 || len(in.GroupIDs) > 100 || in.Concurrency < 1 || in.Concurrency > 100 || in.Priority < 0 || in.Priority > 10000) {
		return ErrInvalid
	}
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	txctx := dbent.NewTxContext(ctx, tx)
	rows, err := tx.Client().QueryContext(txctx, `SELECT supplier_id,name,platform,account_type,state,credentials_encrypted,account_id FROM hj_supplier_accounts WHERE id=$1 FOR UPDATE`, id)
	if err != nil {
		return err
	}
	var owner int64
	var existingNative sql.NullInt64
	var name, platform, kind, state, encrypted string
	if !rows.Next() {
		rows.Close()
		return ErrNotFound
	}
	err = rows.Scan(&owner, &name, &platform, &kind, &state, &encrypted, &existingNative)
	rows.Close()
	if err != nil {
		return err
	}
	if state != "pending" {
		return ErrConflict
	}
	var nativeID int64
	if in.Action == "approve" {
		// The group list and proxy are exclusively administrator supplied.
		for _, gid := range in.GroupIDs {
			if gid <= 0 {
				return ErrInvalid
			}
		}
		raw, e := s.secrets.Decrypt(encrypted)
		if e != nil {
			return e
		}
		credentials := map[string]any{}
		if e = json.Unmarshal([]byte(raw), &credentials); e != nil {
			return e
		}
		var native *service.Account
		if existingNative.Valid {
			native, e = s.admin.UpdateAccount(txctx, existingNative.Int64, &service.UpdateAccountInput{
				Credentials: credentials, Status: service.StatusActive, GroupIDs: &in.GroupIDs,
				ProxyID: in.ProxyID, Concurrency: &in.Concurrency, Priority: &in.Priority,
			})
		} else {
			native, e = s.admin.CreateAccount(txctx, &service.CreateAccountInput{
				Name: name, Platform: platform, Type: kind, Credentials: credentials,
				Concurrency: in.Concurrency, Priority: in.Priority, GroupIDs: in.GroupIDs,
				ProxyID: in.ProxyID, SkipDefaultGroupBind: true,
			})
		}
		if e != nil {
			return e
		}
		nativeID = native.ID
		_, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET account_id=$2,state='active',credentials_encrypted='',share_bps=$3,
          subscription_share_bps=$4,hold_days=$5,review_note=$6,reviewed_by=$7,activated_at=NOW(),updated_at=NOW() WHERE id=$1`,
			id, nativeID, in.ShareBPS, in.SubscriptionShareBPS, in.HoldDays, in.Note, actor)
		if err == nil {
			err = s.accounts.SetSchedulable(txctx, nativeID, true)
		}
	} else {
		if strings.TrimSpace(in.Note) == "" {
			return ErrInvalid
		}
		_, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET state=CASE WHEN account_id IS NULL THEN 'rejected' ELSE 'paused' END,credentials_encrypted='',review_note=$2,reviewed_by=$3,updated_at=NOW() WHERE id=$1`, id, in.Note, actor)
	}
	if err != nil {
		return err
	}
	if err = audit(txctx, tx.Client(), actor, owner, "account."+in.Action, id, map[string]any{"native_account_id": nativeID, "share_bps": in.ShareBPS, "subscription_share_bps": in.SubscriptionShareBPS, "hold_days": in.HoldDays, "note": in.Note}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx, nativeID)
	return nil
}

func (s *Service) publish(ctx context.Context, id int64) {
	if id <= 0 {
		return
	}
	if repo, ok := s.accounts.(interface {
		ScopedAdminCommitted(context.Context, int64, bool)
	}); ok {
		repo.ScopedAdminCommitted(ctx, id, false)
	}
}

func (s *Service) ChangeAccountState(ctx context.Context, actor, id int64, action string, admin bool) error {
	if action != "pause" && action != "resume" && action != "retire" {
		return ErrInvalid
	}
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	txctx := dbent.NewTxContext(ctx, tx)
	rows, err := tx.Client().QueryContext(txctx, `SELECT supplier_id,account_id,state FROM hj_supplier_accounts WHERE id=$1 AND ($2 OR supplier_id=$3) FOR UPDATE`, id, admin, actor)
	if err != nil {
		return err
	}
	var owner int64
	var native sql.NullInt64
	var state string
	if !rows.Next() {
		rows.Close()
		return ErrNotFound
	}
	err = rows.Scan(&owner, &native, &state)
	rows.Close()
	if err != nil {
		return err
	}
	target := "paused"
	if action == "resume" {
		target = "active"
	}
	if action == "retire" {
		target = "retired"
	}
	if state == target {
		return nil
	}
	if state == "retired" || state == "rejected" || (state == "pending" && action != "retire") {
		return ErrConflict
	}
	if _, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET state=$2,credentials_encrypted='',updated_at=NOW() WHERE id=$1`, id, target); err != nil {
		return err
	}
	if native.Valid {
		// Set both fields so token refresh cannot silently reactivate a withdrawn account.
		status := service.StatusDisabled
		if target == "active" {
			status = service.StatusActive
		}
		if _, err = s.admin.UpdateAccount(txctx, native.Int64, &service.UpdateAccountInput{Status: status}); err != nil {
			return err
		}
		if err = s.accounts.SetSchedulable(txctx, native.Int64, target == "active"); err != nil {
			return err
		}
	}
	if err = audit(txctx, tx.Client(), actor, owner, "account."+action, id, map[string]any{"before": state, "after": target}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx, native.Int64)
	return nil
}

// Lists expose only supplier-safe fields, never native credentials or customer identities.
func (s *Service) Accounts(ctx context.Context, owner int64, admin bool, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('id',h.id,'supplier_id',h.supplier_id,'account_id',h.account_id,
      'name',h.name,'platform',h.platform,'type',h.account_type,'state',h.state,'share_bps',h.share_bps,
      'subscription_share_bps',h.subscription_share_bps,'hold_days',h.hold_days,'review_note',h.review_note,
      'native_status',a.status,'schedulable',a.schedulable,'created_at',h.created_at)
      FROM hj_supplier_accounts h LEFT JOIN accounts a ON a.id=h.account_id
      WHERE ($2 OR h.supplier_id=$1) ORDER BY h.id DESC LIMIT $3 OFFSET $4`, owner, admin, limit, offset)
}

func (s *Service) Earnings(ctx context.Context, owner int64, admin bool, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('id',e.id,'supplier_id',e.supplier_id,'hosting_id',e.hosting_id,
      'account_name',h.name,'model',e.model,'input_tokens',e.input_tokens,'output_tokens',e.output_tokens,
      'cache_tokens',e.cache_tokens,'image_count',e.image_count,'balance_cost',e.balance_cost::text,
      'subscription_cost',e.subscription_cost::text,'collected_cost',e.collected_cost::text,'share_bps',e.share_bps,
      'subscription_share_bps',e.subscription_share_bps,'amount',e.amount::text,'exclusion',e.exclusion,
      'reversed',EXISTS(SELECT 1 FROM hj_supplier_adjustments r WHERE r.earning_id=e.id),
      'available_at',e.available_at,'created_at',e.created_at)
      FROM hj_supplier_earnings e JOIN hj_supplier_accounts h ON h.id=e.hosting_id
      WHERE ($2 OR e.supplier_id=$1) ORDER BY e.id DESC LIMIT $3 OFFSET $4`, owner, admin, limit, offset)
}

// ReplaceCredentials pauses the native account and stages a new encrypted
// credential set for review. It never exposes or directly activates credentials.
func (s *Service) ReplaceCredentials(ctx context.Context, owner, id int64, in Submission) error {
	if err := validateSubmission(in); err != nil {
		return err
	}
	raw, err := json.Marshal(in.Credentials)
	if err != nil {
		return err
	}
	encrypted, err := s.secrets.Encrypt(string(raw))
	if err != nil {
		return err
	}
	key := "access_token"
	if in.Type == "apikey" {
		key = "api_key"
	}
	sum := sha256.Sum256([]byte(in.Platform + "|" + in.Credentials[key].(string)))
	fp := hex.EncodeToString(sum[:])
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	txctx := dbent.NewTxContext(ctx, tx)
	rows, err := tx.Client().QueryContext(txctx, `SELECT account_id,state,platform,account_type,credential_fingerprint,credentials_encrypted FROM hj_supplier_accounts WHERE id=$1 AND supplier_id=$2 FOR UPDATE`, id, owner)
	if err != nil {
		return err
	}
	var native sql.NullInt64
	var state, platform, kind, oldFP, oldEncrypted string
	if !rows.Next() {
		rows.Close()
		return ErrNotFound
	}
	err = rows.Scan(&native, &state, &platform, &kind, &oldFP, &oldEncrypted)
	rows.Close()
	if err != nil {
		return err
	}
	if platform != in.Platform || kind != in.Type {
		return ErrInvalid
	}
	if state == "pending" && oldFP == fp {
		previous, e := s.secrets.Decrypt(oldEncrypted)
		if e != nil {
			return e
		}
		if previous == string(raw) {
			return nil
		}
		return ErrConflict
	}
	if !native.Valid || (state != "active" && state != "paused") {
		return ErrConflict
	}
	_, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET state='pending',credentials_encrypted=$2,credential_fingerprint=$3,updated_at=NOW() WHERE id=$1`, id, encrypted, fp)
	if err != nil {
		if p, ok := err.(*pq.Error); ok && p.Code == "23505" {
			return ErrConflict
		}
		return err
	}
	if _, err = s.admin.UpdateAccount(txctx, native.Int64, &service.UpdateAccountInput{Status: service.StatusDisabled}); err != nil {
		return err
	}
	if err = s.accounts.SetSchedulable(txctx, native.Int64, false); err != nil {
		return err
	}
	if err = audit(txctx, tx.Client(), owner, owner, "account.credentials_replace", id, map[string]any{}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx, native.Int64)
	return nil
}
