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

func validTerms(in Review) bool {
	return in.ShareBPS >= 0 && in.ShareBPS <= 10000 &&
		in.SubscriptionShareBPS >= 0 && in.SubscriptionShareBPS <= 10000 &&
		in.HoldDays >= 0 && in.HoldDays <= 90 &&
		len(in.GroupIDs) > 0 && len(in.GroupIDs) <= 100 &&
		in.Concurrency >= 1 && in.Concurrency <= 100 &&
		in.Priority >= 0 && in.Priority <= 10000 &&
		(in.ProxyID == nil || *in.ProxyID >= 1)
}

type Service struct {
	db       *sql.DB
	ent      *dbent.Client
	admin    service.AdminService
	accounts service.AccountRepository
	secrets  service.SecretEncryptor
	probe    accountProbe
	gateways map[string]Gateway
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
	token, ok := in.Credentials[tokenKey].(string)
	if !ok {
		return 0, ErrInvalid
	}
	sum := sha256.Sum256([]byte(in.Platform + "|" + token))
	fingerprint := hex.EncodeToString(sum[:])
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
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
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.tryAdmission(ctx, owner, id)
	return id, nil
}

// Native creation, group binding, ownership and audit either all commit or all roll back.
func (s *Service) ReviewAccount(ctx context.Context, actor, id int64, in Review) error {
	return s.reviewAccount(ctx, actor, id, in, nil)
}

func (s *Service) reviewAccount(ctx context.Context, actor, id int64, in Review, check *admission) error {
	if len(in.Note) > 1000 || (in.Action != "approve" && in.Action != "reject") {
		return ErrInvalid
	}
	in.ShareBPS = SupplierBPS
	in.SubscriptionShareBPS = SupplierBPS
	if in.Action == "approve" && !validTerms(in) {
		return ErrInvalid
	}
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txctx := dbent.NewTxContext(ctx, tx)
	rows, err := tx.Client().QueryContext(txctx, `SELECT supplier_id,name,platform,account_type,state,credentials_encrypted,account_id,check_revision FROM hj_supplier_accounts WHERE id=$1 FOR UPDATE`, id)
	if err != nil {
		return err
	}
	var owner int64
	var existingNative sql.NullInt64
	var revision int64
	var name, platform, kind, state, encrypted string
	if !rows.Next() {
		_ = rows.Close()
		if e := rows.Err(); e != nil {
			return e
		}
		return ErrNotFound
	}
	err = rows.Scan(&owner, &name, &platform, &kind, &state, &encrypted, &existingNative, &revision)
	_ = rows.Close()
	if err != nil {
		return err
	}
	if state != "pending" {
		return ErrConflict
	}
	mode := "manual"
	if check != nil {
		if check.version != revision || check.owner != owner || check.encrypted != encrypted {
			return ErrConflict
		}
		if err = check.current(txctx, tx.Client(), platform); err != nil {
			return err
		}
		mode = "passed"
	}
	var nativeID int64
	if in.Action == "approve" {
		// The group list and proxy are exclusively administrator supplied.
		for _, gid := range in.GroupIDs {
			if gid <= 0 {
				return ErrInvalid
			}
			group, e := s.admin.GetGroup(txctx, gid)
			if e != nil {
				return e
			}
			if group == nil || !group.IsActive() || group.Platform != platform {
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
		_, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET account_id=$2,state='active',check_result=$8,admin_paused=false,credentials_encrypted='',share_bps=$3,
          subscription_share_bps=$4,hold_days=$5,review_note=$6,reviewed_by=$7,activated_at=NOW(),updated_at=NOW() WHERE id=$1`,
			id, nativeID, in.ShareBPS, in.SubscriptionShareBPS, in.HoldDays, in.Note, actor, mode)
		if err == nil {
			err = s.accounts.SetSchedulable(txctx, nativeID, true)
		}
	} else {
		if strings.TrimSpace(in.Note) == "" {
			return ErrInvalid
		}
		_, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET admin_paused=(account_id IS NOT NULL),check_result='manual',state=CASE WHEN account_id IS NULL THEN 'rejected' ELSE 'paused' END,credentials_encrypted='',review_note=$2,reviewed_by=$3,updated_at=NOW() WHERE id=$1`, id, in.Note, actor)
	}
	if err != nil {
		return err
	}
	if err = audit(txctx, tx.Client(), actor, owner, "account."+in.Action, id, map[string]any{"admission": mode, "group_ids": in.GroupIDs, "native_account_id": nativeID, "share_bps": in.ShareBPS, "subscription_share_bps": in.SubscriptionShareBPS, "hold_days": in.HoldDays, "note": in.Note}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx, nativeID, false)
	return nil
}

func (s *Service) publish(ctx context.Context, id int64, deleted bool) {
	if id <= 0 {
		return
	}
	if repo, ok := s.accounts.(interface {
		ScopedAdminCommitted(context.Context, int64, bool)
	}); ok {
		repo.ScopedAdminCommitted(ctx, id, deleted)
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
	defer func() { _ = tx.Rollback() }()
	txctx := dbent.NewTxContext(ctx, tx)
	rows, err := tx.Client().QueryContext(txctx, `SELECT supplier_id,account_id,state,admin_paused FROM hj_supplier_accounts WHERE id=$1 AND ($2 OR supplier_id=$3) FOR UPDATE`, id, admin, actor)
	if err != nil {
		return err
	}
	var owner int64
	var native sql.NullInt64
	var state string
	var blocked bool
	if !rows.Next() {
		_ = rows.Close()
		if e := rows.Err(); e != nil {
			return e
		}
		return ErrNotFound
	}
	err = rows.Scan(&owner, &native, &state, &blocked)
	_ = rows.Close()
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
	if blocked && !admin && action == "resume" {
		return ErrConflict
	}
	// A supplier pause may still need to be escalated to an administrative hold.
	addAdminHold := action == "pause" && admin && !blocked
	if state == target && !addAdminHold {
		return nil
	}
	if state == "retired" || state == "rejected" || (state == "pending" && action != "retire") {
		return ErrConflict
	}
	if _, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET state=$2,admin_paused=$3,credentials_encrypted='',updated_at=NOW() WHERE id=$1`, id, target, admin && action == "pause"); err != nil {
		return err
	}
	if native.Valid {
		if !admin && action != "retire" {
			a, e := s.accounts.GetByID(txctx, native.Int64)
			if e != nil {
				return e
			}
			if (action == "pause" && (a.Status != service.StatusActive || !a.Schedulable)) || (action == "resume" && a.Status != service.StatusDisabled) {
				return ErrConflict
			}
		}
		// Set both fields so token refresh cannot silently reactivate a withdrawn account.
		status := service.StatusDisabled
		if target == "active" {
			status = service.StatusActive
		}
		if _, err = s.admin.UpdateAccount(txctx, native.Int64, &service.UpdateAccountInput{Status: status}); err != nil {
			return err
		}
		if action == "retire" {
			if _, err = tx.Client().ExecContext(txctx, `UPDATE accounts SET credentials='{}'::jsonb WHERE id=$1`, native.Int64); err != nil {
				return err
			}
			if err = s.admin.DeleteAccount(txctx, native.Int64); err != nil {
				return err
			}
		} else if err = s.accounts.SetSchedulable(txctx, native.Int64, target == "active"); err != nil {
			return err
		}
	}
	if err = audit(txctx, tx.Client(), actor, owner, "account."+action, id, map[string]any{"before": state, "after": target}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.publish(ctx, native.Int64, action == "retire")
	return nil
}

// Lists expose only supplier-safe fields, never native credentials or customer identities.
func (s *Service) Accounts(ctx context.Context, owner int64, admin bool, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('id',h.id,'supplier_id',h.supplier_id,'account_id',h.account_id,
      'name',h.name,'platform',h.platform,'type',h.account_type,'state',h.state,'share_bps',h.share_bps,
      'subscription_share_bps',h.subscription_share_bps,'hold_days',s.hold_days,'review_note',h.review_note,
      'admin_paused',h.admin_paused,'check_result',h.check_result,
 'requests',stats.requests,'tokens',stats.tokens,'earned',stats.earned::text,
 'limits',h.contribution_limits,'site_limits',s.contribution_limits,'limit_revision',h.limit_revision,
 'limited_until',hj_supplier_limit_end(u,s.contribution_limits,h.contribution_limits),
 'usage',jsonb_build_object(
    'day_amount',CASE WHEN u.day_end>now() THEN u.day_amount::text ELSE '0' END,
    'day_requests',CASE WHEN u.day_end>now() THEN u.day_requests::text ELSE '0' END,
    'day_tokens',CASE WHEN u.day_end>now() THEN u.day_tokens::text ELSE '0' END,
    'month_amount',CASE WHEN u.month_end>now() THEN u.month_amount::text ELSE '0' END,
    'month_requests',CASE WHEN u.month_end>now() THEN u.month_requests::text ELSE '0' END,
    'month_tokens',CASE WHEN u.month_end>now() THEN u.month_tokens::text ELSE '0' END),
 'native_status',a.status,'schedulable',a.schedulable,'created_at',h.created_at)
      FROM hj_supplier_accounts h LEFT JOIN accounts a ON a.id=h.account_id
 CROSS JOIN hj_supplier_settings s
 LEFT JOIN hj_supplier_period_usage u ON u.hosting_id=h.id
 LEFT JOIN LATERAL (
 SELECT count(*) requests,COALESCE(sum(e.input_tokens+e.output_tokens+e.cache_tokens),0) tokens,
 COALESCE(sum(e.amount+COALESCE(r.amount,0)),0) earned
 FROM hj_supplier_earnings e LEFT JOIN hj_supplier_adjustments r ON r.earning_id=e.id WHERE e.hosting_id=h.id
 ) stats ON TRUE
      WHERE ($2 OR h.supplier_id=$1) ORDER BY h.id DESC LIMIT $3 OFFSET $4`, owner, admin, limit, offset)
}

func (s *Service) Earnings(ctx context.Context, owner int64, admin bool, limit, offset int) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('id',e.id,'supplier_id',e.supplier_id,'hosting_id',e.hosting_id,
      'account_name',h.name,'platform',h.platform,'model',e.model,
      'cost_rule_id',e.cost_rule_id,'cost_method',r.method,'image_policy',r.image_policy,
      'cost_mode',CASE e.basis WHEN 'model_v2' THEN COALESCE(r.mode,'gross')
          WHEN 'profit_v1' THEN 'native' ELSE 'legacy' END,
      'cache_read_tokens',e.cache_read_tokens,'cache_write_tokens',e.cache_write_tokens,
      'input_tokens',e.input_tokens,'output_tokens',e.output_tokens,
      'cache_tokens',e.cache_tokens,'image_count',e.image_count,'balance_cost',e.balance_cost::text,
      'gift_cost',e.gift_cost::text,'gift_percent',e.gift_percent::text,'eligible_income',e.eligible_income::text,
      'platform_cost',e.platform_cost::text,'profit',e.profit::text,'platform_share',e.platform_share::text,'basis',e.basis,'subscription_cost',e.subscription_cost::text,'collected_cost',e.collected_cost::text,'share_bps',e.share_bps,
      'subscription_share_bps',e.subscription_share_bps,'amount',e.amount::text,'exclusion',e.exclusion,
      'reversed',EXISTS(SELECT 1 FROM hj_supplier_adjustments r WHERE r.earning_id=e.id),
      'available_at',e.available_at,'created_at',e.created_at)
      FROM hj_supplier_earnings e JOIN hj_supplier_accounts h ON h.id=e.hosting_id
      LEFT JOIN hj_supplier_model_costs r ON r.id=e.cost_rule_id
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
	token, ok := in.Credentials[key].(string)
	if !ok {
		return ErrInvalid
	}
	sum := sha256.Sum256([]byte(in.Platform + "|" + token))
	fp := hex.EncodeToString(sum[:])
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	txctx := dbent.NewTxContext(ctx, tx)
	rows, err := tx.Client().QueryContext(txctx, `SELECT account_id,state,platform,account_type,credential_fingerprint,credentials_encrypted,admin_paused FROM hj_supplier_accounts WHERE id=$1 AND supplier_id=$2 FOR UPDATE`, id, owner)
	if err != nil {
		return err
	}
	var native sql.NullInt64
	var state, platform, kind, oldFP, oldEncrypted string
	var blocked bool
	if !rows.Next() {
		_ = rows.Close()
		if e := rows.Err(); e != nil {
			return e
		}
		return ErrNotFound
	}
	err = rows.Scan(&native, &state, &platform, &kind, &oldFP, &oldEncrypted, &blocked)
	_ = rows.Close()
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
	if blocked || !native.Valid || (state != "active" && state != "paused") {
		return ErrConflict
	}
	a, e := s.accounts.GetByID(txctx, native.Int64)
	if e != nil {
		return e
	}
	if (state == "active" && (a.Status != service.StatusActive || !a.Schedulable)) || (state == "paused" && a.Status != service.StatusDisabled) {
		return ErrConflict
	}
	_, err = tx.Client().ExecContext(txctx, `UPDATE hj_supplier_accounts SET state='pending',check_result='manual',check_revision=check_revision+1,credentials_encrypted=$2,credential_fingerprint=$3,updated_at=NOW() WHERE id=$1`, id, encrypted, fp)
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
	s.publish(ctx, native.Int64, false)
	s.tryAdmission(ctx, owner, id)
	return nil
}
