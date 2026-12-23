package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Rates are site-wide. Neither a supplier nor an operator can change them for
// a particular group or account. 7000 basis points represents 70% of profit.
const SupplierBPS = 7000

type Rule struct {
	Platform string `json:"platform"`
	Enabled  bool   `json:"enabled"`
	Terms    Review `json:"terms"`
}

func (s *Service) Rules(ctx context.Context) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object('platform',platform,'enabled',enabled,'terms',terms,'revision',revision)
 FROM hj_supplier_rules ORDER BY platform`)
}
func (s *Service) SaveRule(ctx context.Context, actor int64, r Rule) error {
	if r.Platform != "openai" && r.Platform != "anthropic" && r.Platform != "gemini" {
		return ErrInvalid
	}
	r.Terms.Action = "approve"
	r.Terms.Note = ""
	r.Terms.ShareBPS = SupplierBPS
	r.Terms.SubscriptionShareBPS = SupplierBPS
	if r.Enabled {
		if !validTerms(r.Terms) {
			return ErrInvalid
		}
		for _, gid := range r.Terms.GroupIDs {
			if gid <= 0 {
				return ErrInvalid
			}
			g, err := s.admin.GetGroup(ctx, gid)
			if err != nil {
				return err
			}
			if g == nil || !g.IsActive() || g.Platform != r.Platform {
				return ErrInvalid
			}
		}
	}
	raw, err := json.Marshal(r.Terms)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `INSERT INTO hj_supplier_rules(platform,enabled,terms,updated_by) VALUES($1,$2,$3::jsonb,$4)
 ON CONFLICT(platform) DO UPDATE SET enabled=EXCLUDED.enabled,terms=EXCLUDED.terms,
 updated_by=EXCLUDED.updated_by,updated_at=NOW(),revision=hj_supplier_rules.revision+1`, r.Platform, r.Enabled, string(raw), actor)
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, actor, 0, "rules.update", 0, r); err != nil {
		return err
	}
	return tx.Commit()
}

type accountProbe interface {
	RunTestBackground(context.Context, int64, string) (*service.ScheduledTestResult, error)
}

func (s *Service) WithProbe(probe accountProbe) *Service { s.probe = probe; return s }

type admission struct {
	owner, version, ruleVersion int64
	encrypted                   string
}

func (a admission) current(ctx context.Context, q executor, platform string) error {
	rows, err := q.QueryContext(ctx, `SELECT 1 FROM hj_supplier_rules r JOIN hj_supplier_wallets w ON w.user_id=$1
 WHERE r.platform=$2 AND r.enabled AND r.revision=$3 AND NOT w.frozen FOR SHARE OF r,w`, a.owner, platform, a.ruleVersion)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

// Submission is durably pending before a probe begins. No remote response,
// error string or provider token is ever sent back to a supplier or audit log.
func (s *Service) tryAdmission(ctx context.Context, owner, id int64) {
	if s.probe == nil {
		return
	}
	check := admission{owner: owner}
	var platform, kind string
	var native sql.NullInt64
	err := s.db.QueryRowContext(ctx, `UPDATE hj_supplier_accounts SET check_result='checking',check_revision=check_revision+1
 WHERE id=$1 AND supplier_id=$2 AND state='pending' AND NOT admin_paused AND check_result='manual'
 RETURNING platform,account_type,credentials_encrypted,check_revision,account_id`, id, owner).Scan(&platform, &kind, &check.encrypted, &check.version, &native)
	if err != nil {
		return
	}
	reason := "failed"
	defer func() {
		if reason == "" {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = s.db.ExecContext(cleanup, `UPDATE hj_supplier_accounts SET check_result=$3,updated_at=NOW() WHERE id=$1 AND state='pending' AND check_revision=$2`, id, check.version, reason)
	}()
	var actor int64
	var raw []byte
	err = s.db.QueryRowContext(ctx, `SELECT terms,updated_by,revision FROM hj_supplier_rules WHERE platform=$1 AND enabled`, platform).Scan(&raw, &actor, &check.ruleVersion)
	if err == sql.ErrNoRows {
		reason = "unconfigured"
		return
	}
	var terms Review
	if err != nil || json.Unmarshal(raw, &terms) != nil || !validTerms(terms) {
		return
	}
	// A credential refresh may never undo a native suspension or an operator hold.
	if native.Valid {
		var ok bool
		if s.db.QueryRowContext(ctx, `SELECT status='disabled' AND NOT schedulable AND deleted_at IS NULL FROM accounts WHERE id=$1`, native.Int64).Scan(&ok) != nil || !ok {
			return
		}
	}
	var recent int
	if s.db.QueryRowContext(ctx, `SELECT count(*) FROM hj_supplier_audit WHERE supplier_id=$1 AND action IN ('account.submit','account.credentials_replace') AND created_at>NOW()-INTERVAL '1 minute'`, owner).Scan(&recent) != nil || recent > 6 {
		reason = "limited"
		return
	}
	plaintext, err := s.secrets.Decrypt(check.encrypted)
	if err != nil {
		return
	}
	creds := make(map[string]any)
	if json.Unmarshal([]byte(plaintext), &creds) != nil {
		return
	}
	if !s.probeCredential(ctx, platform, kind, creds, terms) {
		return
	}
	if err = s.reviewAccount(ctx, actor, id, terms, &check); err != nil {
		reason = "activation_failed"
		return
	}
	reason = ""
}

// The native tester expects a stored ID. Give it an uncommitted, disabled
// account with no groups and always roll back the probe and outbox events.
// Only reviewAccount creates or updates the actual account after success.
func (s *Service) probeCredential(ctx context.Context, platform, kind string, credentials map[string]any, terms Review) bool {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	tx, err := s.ent.Tx(ctx)
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback() }()
	scoped := dbent.NewTxContext(ctx, tx)
	a := &service.Account{Name: "supplier-check", Platform: platform, Type: kind, Credentials: credentials,
		Status: service.StatusDisabled, Schedulable: false, Concurrency: 1, ProxyID: terms.ProxyID}
	if s.accounts.Create(scoped, a) != nil {
		return false
	}
	result, err := s.probe.RunTestBackground(scoped, a.ID, "")
	return err == nil && ctx.Err() == nil && result != nil && result.Status == "success" && result.ErrorMessage == ""
}
