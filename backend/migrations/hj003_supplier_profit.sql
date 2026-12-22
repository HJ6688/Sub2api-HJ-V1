CREATE TABLE IF NOT EXISTS hj_supplier_settings (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK(singleton),
    hold_days INTEGER NOT NULL DEFAULT 7 CHECK(hold_days BETWEEN 0 AND 90),
    minimum_withdrawal NUMERIC(20,8) NOT NULL DEFAULT 10 CHECK(minimum_withdrawal>0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO hj_supplier_settings(singleton) VALUES(TRUE) ON CONFLICT DO NOTHING;
ALTER TABLE hj_supplier_earnings
    ADD COLUMN IF NOT EXISTS platform_cost NUMERIC,
    ADD COLUMN IF NOT EXISTS profit NUMERIC,
    ADD COLUMN IF NOT EXISTS platform_share NUMERIC,
    ADD COLUMN IF NOT EXISTS basis VARCHAR(20) NOT NULL DEFAULT 'legacy';
-- Earlier transactions retain their original amounts and rates.
UPDATE hj_supplier_accounts SET share_bps=7000,subscription_share_bps=7000
 WHERE state IN ('active','paused');
