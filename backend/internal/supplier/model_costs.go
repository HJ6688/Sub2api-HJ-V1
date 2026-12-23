package supplier

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// ID is the active version being edited, or zero for a new rule. Monetary
// fields travel as decimal strings to avoid rounding in the browser.
type ModelCostRule struct {
	ImagePolicy          string `json:"image_policy"`
	ID                   int64  `json:"id"`
	Platform             string `json:"platform"`
	Model                string `json:"model"`
	Mode                 string `json:"mode"`
	Method               string `json:"method"`
	Value                string `json:"value"`
	InputPerMillion      string `json:"input_per_million"`
	OutputPerMillion     string `json:"output_per_million"`
	CacheReadPerMillion  string `json:"cache_read_per_million"`
	CacheWritePerMillion string `json:"cache_write_per_million"`
	ImageEach            string `json:"image_each"`
}

func (r *ModelCostRule) normalize() error {
	r.Model = strings.TrimSpace(r.Model)
	if r.ID < 0 || r.Model == "" || utf8.RuneCountInString(r.Model) > 255 ||
		strings.ContainsAny(r.Model, "*?") || strings.IndexFunc(r.Model, unicode.IsControl) >= 0 {
		return ErrInvalid
	}
	if r.Platform != "openai" && r.Platform != "anthropic" && r.Platform != "gemini" {
		return ErrInvalid
	}
	switch r.Mode {
	case "default":
		if r.ID == 0 {
			return ErrInvalid
		}
		fallthrough
	case "native", "gross":
		r.Method = ""
	case "operating":
		if r.Method != "fixed" && r.Method != "percent" && r.Method != "usage" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if r.Method != "usage" || r.ImagePolicy == "" {
		r.ImagePolicy = "add"
	}
	if r.ImagePolicy != "add" && r.ImagePolicy != "images_only" {
		return ErrInvalid
	}
	if r.Method == "usage" {
		if r.InputPerMillion == "" || r.OutputPerMillion == "" || r.ImageEach == "" {
			return ErrInvalid
		}
	} else {
		r.InputPerMillion, r.OutputPerMillion, r.ImageEach = "0", "0", "0"
		r.CacheReadPerMillion, r.CacheWritePerMillion = "0", "0"
	}
	if r.CacheReadPerMillion == "" {
		r.CacheReadPerMillion = "0"
	}
	if r.CacheWritePerMillion == "" {
		r.CacheWritePerMillion = "0"
	}
	if r.Method != "fixed" && r.Method != "percent" {
		r.Value = "0"
	}
	for _, rate := range []string{r.Value, r.InputPerMillion, r.OutputPerMillion, r.ImageEach, r.CacheReadPerMillion, r.CacheWritePerMillion} {
		if !amountPattern.MatchString(rate) {
			return ErrInvalid
		}
	}
	if r.Method == "percent" {
		p, err := decimal.NewFromString(r.Value)
		if err != nil || p.GreaterThan(decimal.NewFromInt(100)) {
			return ErrInvalid
		}
	}
	return nil
}

func (s *Service) ModelCosts(ctx context.Context) ([]map[string]any, error) {
	return queryJSON(ctx, s.db, `SELECT jsonb_build_object(
        'id',id,'platform',platform,'model',model,'mode',mode,'method',method,
        'image_policy',image_policy,'value',value::text,'input_per_million',input_per_million::text,
        'output_per_million',output_per_million::text,'image_each',image_each::text,
        'cache_read_per_million',cache_read_per_million::text,
        'cache_write_per_million',cache_write_per_million::text)
        FROM hj_supplier_model_costs WHERE active ORDER BY platform,model`)
}

// SaveModelCost retires and replaces a version in one transaction. A stale
// editor cannot override a newer rule or accidentally reset it to the default.
func (s *Service) SaveModelCost(ctx context.Context, actor int64, r ModelCostRule) error {
	if err := r.normalize(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if r.ID > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE hj_supplier_model_costs SET active=FALSE
            WHERE id=$1 AND platform=$2 AND model=$3 AND active`, r.ID, r.Platform, r.Model)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
	}
	id, action := r.ID, "model_cost.reset"
	if r.Mode != "default" {
		action = "model_cost.save"
		err = tx.QueryRowContext(ctx, `INSERT INTO hj_supplier_model_costs
            (platform,model,mode,method,value,input_per_million,output_per_million,cache_read_per_million,cache_write_per_million,image_each,created_by,image_policy)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
            ON CONFLICT DO NOTHING RETURNING id`, r.Platform, r.Model, r.Mode, r.Method, r.Value, r.InputPerMillion,
			r.OutputPerMillion, r.CacheReadPerMillion, r.CacheWritePerMillion, r.ImageEach, actor, r.ImagePolicy).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
	}
	if err = audit(ctx, tx, actor, 0, action, id, r); err != nil {
		return err
	}
	return tx.Commit()
}
