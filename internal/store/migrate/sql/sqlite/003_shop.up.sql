-- 商店：玩家货币、全服已售、每玩家已购。已有 SQLite 库（001/002）可直接建表。
CREATE TABLE IF NOT EXISTS `shop_wallets` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `player_id` text NOT NULL,
  `balance` integer NOT NULL DEFAULT 0,
  `updated_at` datetime,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_shop_wallets_player` ON `shop_wallets`(`player_id`);

CREATE TABLE IF NOT EXISTS `shop_stock_sold` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `sku` text NOT NULL,
  `sold` integer NOT NULL DEFAULT 0,
  `updated_at` datetime,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_shop_stock_sold_sku` ON `shop_stock_sold`(`sku`);

CREATE TABLE IF NOT EXISTS `shop_purchases` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `player_id` text NOT NULL,
  `sku` text NOT NULL,
  `quantity` integer NOT NULL DEFAULT 0,
  `updated_at` datetime,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_shop_player_sku` ON `shop_purchases`(`player_id`,`sku`);
