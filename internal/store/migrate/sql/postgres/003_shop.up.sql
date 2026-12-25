CREATE TABLE IF NOT EXISTS shop_wallets (
  id BIGSERIAL PRIMARY KEY,
  player_id VARCHAR(64) NOT NULL,
  balance INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_shop_wallets_player ON shop_wallets (player_id);

CREATE TABLE IF NOT EXISTS shop_stock_sold (
  id BIGSERIAL PRIMARY KEY,
  sku VARCHAR(64) NOT NULL,
  sold INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_shop_stock_sold_sku ON shop_stock_sold (sku);

CREATE TABLE IF NOT EXISTS shop_purchases (
  id BIGSERIAL PRIMARY KEY,
  player_id VARCHAR(64) NOT NULL,
  sku VARCHAR(64) NOT NULL,
  quantity INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_shop_player_sku ON shop_purchases (player_id, sku);
