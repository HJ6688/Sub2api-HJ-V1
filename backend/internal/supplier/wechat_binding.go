package supplier

import (
	"context"
	"strings"
)

// The wallet never returns the full OpenID. Each withdrawal copies its original
// recipient into a separate encrypted snapshot, independent of later rebinding.
func (s *Service) BindWechat(ctx context.Context, owner int64, app, openid string) error {
	if app == "" || len(openid) < 3 || len(openid) > 64 || strings.ContainsAny(openid, "\r\n\x00") {
		return ErrInvalid
	}
	encrypted, err := s.secrets.Encrypt(openid)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO hj_supplier_wallets(user_id,wechat_app_id,wechat_openid_encrypted) VALUES($1,$2,$3)
 ON CONFLICT(user_id) DO UPDATE SET wechat_app_id=EXCLUDED.wechat_app_id,wechat_openid_encrypted=EXCLUDED.wechat_openid_encrypted
 WHERE NOT hj_supplier_wallets.frozen`, owner, app, encrypted)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrFunds
	}
	if err = audit(ctx, tx, owner, owner, "wechat.bind", owner, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) WechatBound(ctx context.Context, owner int64, app string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM hj_supplier_wallets WHERE user_id=$1 AND wechat_app_id=$2 AND wechat_openid_encrypted<>'')`, owner, app).Scan(&ok)
	return ok, err
}

func (s *Service) UnbindWechat(ctx context.Context, owner int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `UPDATE hj_supplier_wallets SET wechat_app_id='',wechat_openid_encrypted='' WHERE user_id=$1`, owner)
	if err != nil {
		return err
	}
	if err = audit(ctx, tx, owner, owner, "wechat.unbind", owner, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit()
}
