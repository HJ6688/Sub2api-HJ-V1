-- Track the promotional portion only. Never change users.balance or backfill
-- balances whose sources cannot be reconstructed at upgrade time.
ALTER TABLE hj_supplier_settings ADD COLUMN IF NOT EXISTS gift_percent NUMERIC(11,8)
    NOT NULL DEFAULT 0 CHECK (gift_percent BETWEEN 0 AND 100);
ALTER TABLE hj_supplier_earnings
    ADD COLUMN IF NOT EXISTS gift_cost NUMERIC(20,8),
    ADD COLUMN IF NOT EXISTS gift_percent NUMERIC(11,8),
    ADD COLUMN IF NOT EXISTS eligible_income NUMERIC(20,8);

CREATE TABLE IF NOT EXISTS hj_supplier_gifts (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    available NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (available >= 0),
    debit_tx BIGINT,
    debit_gift NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK (debit_gift >= 0)
);
CREATE TABLE IF NOT EXISTS hj_supplier_gift_holds (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    batch_id TEXT NOT NULL,
    hold_amount NUMERIC(20,8) NOT NULL CHECK (hold_amount > 0),
    gift NUMERIC(20,8) NOT NULL CHECK (gift > 0 AND gift <= hold_amount),
    PRIMARY KEY (user_id,batch_id)
);

CREATE OR REPLACE FUNCTION hj_supplier_add_gift(uid BIGINT, grant_amount NUMERIC, after_balance NUMERIC)
RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF grant_amount <= 0 OR after_balance <= 0 THEN RETURN; END IF;
    INSERT INTO hj_supplier_gifts(user_id,available)
    VALUES (uid,LEAST(grant_amount,after_balance))
    ON CONFLICT (user_id) DO UPDATE
        SET available=LEAST(after_balance,hj_supplier_gifts.available+EXCLUDED.available);
END $$;

-- The native user row serializes changes. Normal recharges, affiliate
-- transfers and paid codes increment total_recharged. Admin/first-bind
-- credits do not. A release of frozen funds is handled via its own batch.
CREATE OR REPLACE FUNCTION hj_supplier_balance_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        PERFORM hj_supplier_add_gift(NEW.id,NEW.balance,NEW.balance);
    ELSIF NEW.balance > OLD.balance THEN
        IF NEW.total_recharged=OLD.total_recharged
            AND COALESCE(NEW.frozen_balance,0)=COALESCE(OLD.frozen_balance,0) THEN
            PERFORM hj_supplier_add_gift(NEW.id,NEW.balance-OLD.balance,NEW.balance);
        END IF;
    ELSIF NEW.balance < OLD.balance AND OLD.balance > 0 THEN
        -- Keep the debit only for the current transaction. The native batch
        -- lane performs a single UPDATE per customer, including self-owned use.
        UPDATE hj_supplier_gifts SET
            debit_tx=txid_current(),
            debit_gift=round(available*(OLD.balance-GREATEST(NEW.balance,0))/OLD.balance,8),
            available=available-round(available*(OLD.balance-GREATEST(NEW.balance,0))/OLD.balance,8)
        WHERE user_id=NEW.id AND available>0;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS hj_supplier_balance_change ON users;
CREATE TRIGGER hj_supplier_balance_change AFTER INSERT OR UPDATE OF balance ON users
FOR EACH ROW EXECUTE FUNCTION hj_supplier_balance_change();

-- The native promo ledger is written after the credit. Payment fulfillment
-- claims the code before crediting its face value, in the same transaction.
CREATE OR REPLACE FUNCTION hj_supplier_bonus_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    post_balance NUMERIC;
    bonus NUMERIC;
BEGIN
    IF TG_TABLE_NAME='promo_code_usages' THEN
        SELECT balance INTO post_balance FROM users WHERE id=NEW.user_id FOR UPDATE;
        PERFORM hj_supplier_add_gift(NEW.user_id,NEW.bonus_amount,post_balance);
    ELSIF NEW.type='balance' AND NEW.status='used' AND OLD.status IS DISTINCT FROM 'used' AND NEW.used_by IS NOT NULL THEN
        SELECT LEAST(bonus_amount,NEW.value) INTO bonus FROM payment_orders
        WHERE user_id=NEW.used_by AND recharge_code=NEW.code AND bonus_amount>0
            AND paid_at IS NOT NULL AND amount=NEW.value AND order_type='balance' LIMIT 1;
        IF bonus>0 THEN
            SELECT balance+NEW.value INTO post_balance FROM users WHERE id=NEW.used_by FOR UPDATE;
            PERFORM hj_supplier_add_gift(NEW.used_by,bonus,post_balance);
        END IF;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS hj_supplier_promo_bonus ON promo_code_usages;
CREATE TRIGGER hj_supplier_promo_bonus AFTER INSERT ON promo_code_usages
FOR EACH ROW EXECUTE FUNCTION hj_supplier_bonus_change();
DROP TRIGGER IF EXISTS hj_supplier_paid_bonus ON redeem_codes;
CREATE TRIGGER hj_supplier_paid_bonus AFTER UPDATE OF status ON redeem_codes
FOR EACH ROW EXECUTE FUNCTION hj_supplier_bonus_change();
