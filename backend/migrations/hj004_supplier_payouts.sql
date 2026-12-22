ALTER TABLE hj_supplier_settings
 ADD COLUMN usd_cny NUMERIC(16,8) CHECK(usd_cny>0),
 ADD COLUMN fee_mode VARCHAR(10) NOT NULL DEFAULT 'fixed' CHECK (fee_mode IN ('fixed','percent')),
 ADD COLUMN fee_value NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (fee_value>=0),
 ADD COLUMN revision BIGINT NOT NULL DEFAULT 1;

ALTER TABLE hj_supplier_withdrawals DROP CONSTRAINT IF EXISTS hj_supplier_withdrawals_state_check;
ALTER TABLE hj_supplier_withdrawals
 ADD CONSTRAINT hj_supplier_payout_state CHECK(state IN ('pending','approved','processing','paid','failed','rejected','cancelled')),
 ADD COLUMN channel VARCHAR(12) CHECK(channel IN ('alipay','wechat')),
 ADD COLUMN merchant_order VARCHAR(32) UNIQUE,
 ADD COLUMN merchant_identity TEXT,
 ADD COLUMN usd_cny NUMERIC(16,8),
 ADD COLUMN fee_mode VARCHAR(10),
 ADD COLUMN fee_value NUMERIC(20,8),
 ADD COLUMN fee_cents BIGINT CHECK(fee_cents>=0),
 ADD COLUMN net_cents BIGINT CHECK(net_cents>0),
 ADD COLUMN confirmation_encrypted TEXT NOT NULL DEFAULT '',
 ADD COLUMN next_query_at TIMESTAMPTZ;
CREATE INDEX hj_supplier_query_due ON hj_supplier_withdrawals(next_query_at) WHERE state='processing';
