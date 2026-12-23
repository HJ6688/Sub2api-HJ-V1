package supplier

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

var (
	ErrInvalid  = errors.New("invalid supplier request")
	ErrNotFound = errors.New("supplier resource not found")
	ErrConflict = errors.New("supplier state or idempotency conflict")
	ErrFunds    = errors.New("insufficient available supplier funds or wallet frozen")
)

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

type Authorization struct {
	SessionID string `json:"session_id"`
	Code      string `json:"code"`
	State     string `json:"state"`
}

type Submission struct {
	Authorization *Authorization `json:"authorization,omitempty"`
	Name          string         `json:"name"`
	Platform      string         `json:"platform"`
	Type          string         `json:"type"`
	Credentials   map[string]any `json:"credentials"`
	OperationID   string         `json:"operation_id"`
	Consent       bool           `json:"consent"`
}

type Review struct {
	Action               string  `json:"action"`
	ShareBPS             int     `json:"share_bps"`
	SubscriptionShareBPS int     `json:"subscription_share_bps"`
	HoldDays             int     `json:"hold_days"`
	GroupIDs             []int64 `json:"group_ids"`
	ProxyID              *int64  `json:"proxy_id"`
	Concurrency          int     `json:"concurrency"`
	Priority             int     `json:"priority"`
	Note                 string  `json:"note"`
}

type WithdrawalRequest struct {
	UseBound    bool   `json:"use_bound"`
	Amount      string `json:"amount"`
	OperationID string `json:"operation_id"`
	Channel     string `json:"channel"`
	Payee       string `json:"payee"`
	Name        string `json:"name"`
	Revision    int64  `json:"revision"`
	NetCents    int64  `json:"net_cents"`
}

var operationPattern = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{8,100}$`)
var amountPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?$`)

func parseAmount(value string) (decimal.Decimal, error) {
	if !amountPattern.MatchString(value) {
		return decimal.Zero, ErrInvalid
	}
	amount, err := decimal.NewFromString(value)
	if err != nil || !amount.IsPositive() {
		return decimal.Zero, ErrInvalid
	}
	return amount, nil
}

// Explicit whitelist: suppliers cannot inject base_url, headers, proxy settings,
// model mappings or arbitrary native account options through credentials.
func validateSubmission(in Submission) error {
	if strings.TrimSpace(in.Name) == "" || len([]rune(in.Name)) > 100 || !in.Consent || !operationPattern.MatchString(in.OperationID) {
		return ErrInvalid
	}
	if in.Platform != "openai" && in.Platform != "anthropic" && in.Platform != "gemini" {
		return ErrInvalid
	}
	claudeSetup := in.Type == "setup-token" && in.Platform == "anthropic"
	if in.Type != "oauth" && in.Type != "apikey" && !claudeSetup {
		return ErrInvalid
	}
	allowed := map[string]bool{"access_token": true, "refresh_token": true, "expires_at": true, "token_type": true, "scope": true, "account_id": true, "email": true, "project_id": true, "client_id": true, "id_token": true, "chatgpt_account_id": true, "chatgpt_user_id": true, "organization_id": true, "plan_type": true, "subscription_expires_at": true, "org_uuid": true, "account_uuid": true, "email_address": true, "tier_id": true, "oauth_type": true, "chatgpt_account_is_fedramp": true}
	required := "access_token"
	if in.Type == "apikey" {
		allowed = map[string]bool{"api_key": true}
		required = "api_key"
	}
	token, ok := in.Credentials[required].(string)
	if !ok || len(strings.TrimSpace(token)) < 8 || len(token) > 32768 || strings.TrimSpace(token) != token {
		return ErrInvalid
	}
	for key, value := range in.Credentials {
		if !allowed[key] {
			return ErrInvalid
		}
		switch v := value.(type) {
		case string:
			if len(v) > 32768 || strings.ContainsAny(v, "\r\n\x00") {
				return ErrInvalid
			}
		case bool:
			if key != "chatgpt_account_is_fedramp" || in.Platform != "openai" {
				return ErrInvalid
			}
		case int64, float64:
			if key != "expires_at" {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
	}
	raw, _ := json.Marshal(in.Credentials)
	if len(raw) > 65536 {
		return ErrInvalid
	}
	return nil
}

func audit(ctx context.Context, q executor, actor, owner int64, action string, id int64, details any) error {
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO hj_supplier_audit(actor_id,supplier_id,action,resource_id,details) VALUES($1,$2,$3,$4,$5::jsonb)`, actor, owner, action, id, string(raw))
	return err
}

func queryJSON(ctx context.Context, q executor, query string, args ...any) ([]map[string]any, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]map[string]any, 0)
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		var item map[string]any
		if err = json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
