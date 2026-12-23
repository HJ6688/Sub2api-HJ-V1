-- Zero means unlimited at site level and inherit at account level.
ALTER TABLE hj_supplier_settings ADD COLUMN IF NOT EXISTS contribution_limits JSONB NOT NULL DEFAULT '{}';
ALTER TABLE hj_supplier_accounts
    ADD COLUMN IF NOT EXISTS contribution_limits JSONB NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS limit_revision BIGINT NOT NULL DEFAULT 1;

-- A single row per hosting, even for a paused account. Replacing credentials,
-- changing limits and reversing a payout must not reset consumed resources.
CREATE TABLE IF NOT EXISTS hj_supplier_period_usage (
    hosting_id BIGINT PRIMARY KEY REFERENCES hj_supplier_accounts(id),
    day_end TIMESTAMPTZ NOT NULL,
    month_end TIMESTAMPTZ NOT NULL,
    day_amount NUMERIC NOT NULL,
    day_requests BIGINT NOT NULL,
    day_tokens BIGINT NOT NULL,
    month_amount NUMERIC NOT NULL,
    month_requests BIGINT NOT NULL,
    month_tokens BIGINT NOT NULL
);

CREATE OR REPLACE FUNCTION hj_supplier_at_limit(caps JSONB, period_key TEXT, usd NUMERIC, requests BIGINT, tokens BIGINT)
RETURNS BOOLEAN LANGUAGE sql IMMUTABLE AS $$
    SELECT COALESCE(usd >= NULLIF((caps->>(period_key||'_amount'))::numeric,0),false)
        OR COALESCE(requests >= NULLIF((caps->>(period_key||'_requests'))::bigint,0),false)
        OR COALESCE(tokens >= NULLIF((caps->>(period_key||'_tokens'))::bigint,0),false)
$$;

-- Always take the stricter bound. A monthly stop outlives a daily one.
CREATE OR REPLACE FUNCTION hj_supplier_limit_end(u hj_supplier_period_usage, site JSONB, own_cap JSONB)
RETURNS TIMESTAMPTZ LANGUAGE sql STABLE AS $$
    SELECT CASE
    WHEN u.month_end>now() AND (
        hj_supplier_at_limit(site,'month',u.month_amount,u.month_requests,u.month_tokens)
        OR hj_supplier_at_limit(own_cap,'month',u.month_amount,u.month_requests,u.month_tokens))
    THEN u.month_end
    WHEN u.day_end>now() AND (
        hj_supplier_at_limit(site,'day',u.day_amount,u.day_requests,u.day_tokens)
        OR hj_supplier_at_limit(own_cap,'day',u.day_amount,u.day_requests,u.day_tokens))
    THEN u.day_end END
$$;
