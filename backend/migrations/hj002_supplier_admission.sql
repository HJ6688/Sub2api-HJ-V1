-- Existing applications remain in the manual queue until the operator sets rules.
CREATE TABLE IF NOT EXISTS hj_supplier_rules (
    platform VARCHAR(20) PRIMARY KEY CHECK (platform IN ('openai','anthropic','gemini')),
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    terms JSONB NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1,
    updated_by BIGINT NOT NULL REFERENCES users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
ALTER TABLE hj_supplier_accounts
    ADD COLUMN IF NOT EXISTS check_result VARCHAR(32) NOT NULL DEFAULT 'manual',
    ADD COLUMN IF NOT EXISTS admin_paused BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS check_revision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE hj_supplier_accounts DROP CONSTRAINT IF EXISTS hj_supplier_accounts_credential_fingerprint_key;
CREATE UNIQUE INDEX IF NOT EXISTS hj_supplier_live_fingerprint
    ON hj_supplier_accounts(credential_fingerprint) WHERE state NOT IN ('retired','rejected');
ALTER TABLE hj_supplier_withdrawals ADD CONSTRAINT hj_paid_reference_required
    CHECK (state <> 'paid' OR payment_reference IS NOT NULL);
ALTER TABLE hj_supplier_earnings ALTER COLUMN model TYPE TEXT;
