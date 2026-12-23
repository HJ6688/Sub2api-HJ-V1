-- Preserve the additive behavior of already posted mixed requests.
ALTER TABLE hj_supplier_model_costs
    ADD COLUMN IF NOT EXISTS image_policy TEXT NOT NULL DEFAULT 'add'
    CHECK (image_policy = 'add' OR (method = 'usage' AND image_policy = 'images_only'));
