ALTER TABLE shops ADD COLUMN shop_type TEXT NOT NULL DEFAULT 'local' CHECK (shop_type IN ('local', 'foreign'));
