-- HJ extension namespace: do not renumber upstream migrations.
CREATE TABLE IF NOT EXISTS hj_supplier_wallets (
    user_id BIGINT PRIMARY KEY REFERENCES users(id),
    frozen BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS hj_supplier_accounts (
    id BIGSERIAL PRIMARY KEY,
    supplier_id BIGINT NOT NULL REFERENCES hj_supplier_wallets(user_id),
    account_id BIGINT UNIQUE REFERENCES accounts(id),
    name VARCHAR(100) NOT NULL,
    platform VARCHAR(20) NOT NULL CHECK (platform IN ('openai','anthropic','gemini')),
    account_type VARCHAR(20) NOT NULL CHECK (account_type IN ('oauth','apikey','setup-token')),
    state VARCHAR(20) NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','active','paused','retired','rejected')),
    credentials_encrypted TEXT NOT NULL DEFAULT '',
    credential_fingerprint VARCHAR(64) NOT NULL UNIQUE,
    operation_id VARCHAR(100) NOT NULL,
    share_bps INTEGER NOT NULL DEFAULT 0 CHECK (share_bps BETWEEN 0 AND 10000),
    subscription_share_bps INTEGER NOT NULL DEFAULT 0 CHECK (subscription_share_bps BETWEEN 0 AND 10000),
    hold_days INTEGER NOT NULL DEFAULT 7 CHECK (hold_days BETWEEN 0 AND 90),
    review_note VARCHAR(1000) NOT NULL DEFAULT '',
    reviewed_by BIGINT REFERENCES users(id),
    activated_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (supplier_id, operation_id)
);
CREATE INDEX IF NOT EXISTS hj_supplier_accounts_owner ON hj_supplier_accounts(supplier_id, id DESC);

-- Append-only earned amounts. No FK to usage logs: log retention must not destroy payable evidence.
CREATE TABLE IF NOT EXISTS hj_supplier_earnings (
    id BIGSERIAL PRIMARY KEY,
    supplier_id BIGINT NOT NULL REFERENCES hj_supplier_wallets(user_id),
    hosting_id BIGINT NOT NULL REFERENCES hj_supplier_accounts(id),
    account_id BIGINT NOT NULL,
    request_id VARCHAR(255) NOT NULL,
    api_key_id BIGINT NOT NULL,
    model VARCHAR(255) NOT NULL,
    input_tokens BIGINT NOT NULL,
    output_tokens BIGINT NOT NULL,
    cache_tokens BIGINT NOT NULL,
    image_count INTEGER NOT NULL,
    balance_cost NUMERIC(20,8) NOT NULL,
    subscription_cost NUMERIC(20,8) NOT NULL,
    collected_cost NUMERIC(20,8) NOT NULL,
    share_bps INTEGER NOT NULL,
    subscription_share_bps INTEGER NOT NULL,
    amount NUMERIC(20,8) NOT NULL CHECK (amount >= 0),
    exclusion VARCHAR(30) NOT NULL DEFAULT '',
    available_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (request_id, api_key_id)
);
CREATE INDEX IF NOT EXISTS hj_supplier_earnings_owner ON hj_supplier_earnings(supplier_id, available_at, id);
CREATE INDEX IF NOT EXISTS hj_supplier_earnings_account ON hj_supplier_earnings(hosting_id, id DESC);

CREATE TABLE IF NOT EXISTS hj_supplier_withdrawals (
    id BIGSERIAL PRIMARY KEY,
    supplier_id BIGINT NOT NULL REFERENCES hj_supplier_wallets(user_id),
    operation_id VARCHAR(100) NOT NULL,
    amount NUMERIC(20,8) NOT NULL CHECK (amount > 0),
    payout_encrypted TEXT NOT NULL,
    state VARCHAR(20) NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','approved','paid','rejected','cancelled')),
    payment_reference VARCHAR(200),
    note VARCHAR(1000) NOT NULL DEFAULT '',
    reviewed_by BIGINT REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (supplier_id, operation_id),
    CHECK (state <> 'paid' OR length(trim(payment_reference)) > 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS hj_supplier_payout_reference ON hj_supplier_withdrawals(payment_reference)
    WHERE payment_reference IS NOT NULL;
CREATE INDEX IF NOT EXISTS hj_supplier_withdrawals_owner ON hj_supplier_withdrawals(supplier_id, id DESC);

-- Compensating entries for refunds/corrections; never overwrite the earned evidence.
CREATE TABLE IF NOT EXISTS hj_supplier_adjustments (
    id BIGSERIAL PRIMARY KEY,
    supplier_id BIGINT NOT NULL REFERENCES hj_supplier_wallets(user_id),
    earning_id BIGINT NOT NULL UNIQUE REFERENCES hj_supplier_earnings(id),
    amount NUMERIC(20,8) NOT NULL CHECK (amount <= 0),
    reason VARCHAR(1000) NOT NULL,
    actor_id BIGINT NOT NULL REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS hj_supplier_adjustments_owner ON hj_supplier_adjustments(supplier_id);

CREATE TABLE IF NOT EXISTS hj_supplier_audit (
    id BIGSERIAL PRIMARY KEY,
    actor_id BIGINT NOT NULL,
    supplier_id BIGINT NOT NULL,
    action VARCHAR(60) NOT NULL,
    resource_id BIGINT NOT NULL,
    details JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS hj_supplier_audit_owner ON hj_supplier_audit(supplier_id, id DESC);
