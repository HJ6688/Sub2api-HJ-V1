-- Each edit retires the old version. Existing earnings retain their original
-- amounts, basis and (from model_v2 on) the exact rule that priced the request.
CREATE TABLE IF NOT EXISTS hj_supplier_model_costs (
    id BIGSERIAL PRIMARY KEY,
    platform VARCHAR(20) NOT NULL CHECK (platform IN ('openai','anthropic','gemini')),
    model VARCHAR(255) NOT NULL CHECK (model <> '' AND model = btrim(model)),
    active BOOLEAN NOT NULL DEFAULT TRUE,
    mode TEXT NOT NULL CHECK (mode IN ('native','operating','gross')),
    method TEXT NOT NULL DEFAULT '',
    value NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (value >= 0),
    input_per_million NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (input_per_million >= 0),
    output_per_million NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (output_per_million >= 0),
    cache_read_per_million NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (cache_read_per_million >= 0),
    cache_write_per_million NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (cache_write_per_million >= 0),
    image_each NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (image_each >= 0),
    created_by BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK ((mode = 'operating' AND method IN ('usage','fixed','percent'))
        OR (mode <> 'operating' AND method = '')),
    CHECK (method <> 'percent' OR value <= 100),
    CHECK (method IN ('fixed','percent') OR value = 0),
    CHECK (method = 'usage' OR (input_per_million = 0 AND output_per_million = 0
        AND cache_read_per_million = 0 AND cache_write_per_million = 0 AND image_each = 0))
);
CREATE UNIQUE INDEX IF NOT EXISTS hj_supplier_model_costs_current
    ON hj_supplier_model_costs(platform, model) WHERE active;

ALTER TABLE hj_supplier_earnings
    ADD COLUMN IF NOT EXISTS cost_rule_id BIGINT REFERENCES hj_supplier_model_costs(id),
    ADD COLUMN IF NOT EXISTS native_cost NUMERIC,
    ADD COLUMN IF NOT EXISTS cache_read_tokens BIGINT,
    ADD COLUMN IF NOT EXISTS cache_write_tokens BIGINT;
