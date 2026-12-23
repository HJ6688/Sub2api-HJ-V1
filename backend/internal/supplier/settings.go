package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"

	"github.com/shopspring/decimal"
)

type Settings struct {
	Limits      ContributionLimits `json:"limits"`
	GiftPercent string             `json:"gift_percent"`
	WechatOAuth bool               `json:"wechat_oauth"`
	WechatBound bool               `json:"wechat_bound"`
	HoldDays    int                `json:"hold_days"`
	Minimum     string             `json:"minimum_withdrawal"`
	Exchange    string             `json:"usd_cny"`
	FeeMode     string             `json:"fee_mode"`
	FeeValue    string             `json:"fee_value"`
	Revision    int64              `json:"revision"`
	Channels    []string           `json:"channels"`
}
type Quote struct {
	Revision int64  `json:"revision"`
	Rate     string `json:"usd_cny"`
	FeeCents int64  `json:"fee_cents"`
	NetCents int64  `json:"net_cents"`
}
type settingsReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Service) settings(ctx context.Context, q settingsReader, lock bool) (Settings, error) {
	var v Settings
	var limits []byte
	query := `SELECT hold_days,minimum_withdrawal::text,COALESCE(usd_cny::text,''),fee_mode,fee_value::text,revision,gift_percent::text,contribution_limits FROM hj_supplier_settings WHERE singleton`
	if lock {
		query += " FOR SHARE"
	}
	err := q.QueryRowContext(ctx, query).Scan(&v.HoldDays, &v.Minimum, &v.Exchange, &v.FeeMode, &v.FeeValue, &v.Revision, &v.GiftPercent, &limits)
	if err == nil {
		err = json.Unmarshal(limits, &v.Limits)
	}
	v.Channels = []string{}
	for name := range s.gateways {
		v.Channels = append(v.Channels, name)
	}
	sort.Strings(v.Channels)
	return v, err
}
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	return s.settings(ctx, s.db, false)
}
func (s *Service) SaveSettings(ctx context.Context, actor int64, v Settings) error {
	limits, err := v.Limits.encode(nil)
	if err != nil {
		return err
	}
	if v.GiftPercent == "" {
		v.GiftPercent = "0"
	}
	if !amountPattern.MatchString(v.GiftPercent) {
		return ErrInvalid
	}
	gift, err := decimal.NewFromString(v.GiftPercent)
	if err != nil || gift.GreaterThan(decimal.NewFromInt(100)) {
		return ErrInvalid
	}
	if v.HoldDays < 0 || v.HoldDays > 90 || (v.FeeMode != "fixed" && v.FeeMode != "percent") || !amountPattern.MatchString(v.FeeValue) {
		return ErrInvalid
	}
	if _, err := parseAmount(v.Minimum); err != nil {
		return err
	}
	if v.Exchange != "" {
		rate, err := parseAmount(v.Exchange)
		if err != nil || rate.GreaterThanOrEqual(decimal.NewFromInt(100000000)) {
			return ErrInvalid
		}
	}
	fee, err := decimal.NewFromString(v.FeeValue)
	if err != nil || (v.FeeMode == "percent" && fee.GreaterThanOrEqual(decimal.NewFromInt(100))) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE hj_supplier_settings SET hold_days=$1,minimum_withdrawal=$2,usd_cny=NULLIF($3,'')::numeric,fee_mode=$4,fee_value=$5,gift_percent=$7,contribution_limits=$8::jsonb,revision=revision+1,updated_at=NOW() WHERE singleton AND revision=$6`, v.HoldDays, v.Minimum, v.Exchange, v.FeeMode, v.FeeValue, v.Revision, v.GiftPercent, limits)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	if err = syncLimits(ctx, tx, nil); err != nil {
		return err
	}
	v.Channels = nil
	if err = audit(ctx, tx, actor, 0, "settings.update", 0, v); err != nil {
		return err
	}
	return tx.Commit()
}
func (v Settings) quote(amount decimal.Decimal) (Quote, error) {
	minimum, err := parseAmount(v.Minimum)
	if err != nil || amount.LessThan(minimum) {
		return Quote{}, ErrInvalid
	}
	rate, err := parseAmount(v.Exchange)
	if err != nil {
		return Quote{}, ErrInvalid
	}
	fee, err := decimal.NewFromString(v.FeeValue)
	if err != nil || fee.IsNegative() {
		return Quote{}, ErrInvalid
	}
	// Gross and fee are rounded separately to whole CNY cents.
	gross := amount.Mul(rate).Shift(2).Round(0)
	cents := fee.Shift(2).Round(0)
	if v.FeeMode == "percent" {
		cents = gross.Mul(fee).Shift(-2).Round(0)
	}
	net := gross.Sub(cents)
	if !net.IsPositive() || gross.GreaterThan(decimal.NewFromInt(2147483647)) {
		return Quote{}, ErrInvalid
	}
	return Quote{Revision: v.Revision, Rate: v.Exchange, FeeCents: cents.IntPart(), NetCents: net.IntPart()}, nil
}
func (s *Service) Quote(ctx context.Context, value string) (Quote, error) {
	amount, err := parseAmount(value)
	if err != nil {
		return Quote{}, err
	}
	v, err := s.Settings(ctx)
	if err != nil {
		return Quote{}, err
	}
	return v.quote(amount)
}
