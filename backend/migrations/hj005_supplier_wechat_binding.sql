ALTER TABLE hj_supplier_wallets
    ADD COLUMN wechat_app_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN wechat_openid_encrypted TEXT NOT NULL DEFAULT '';
