-- 基线：与历史 GORM AutoMigrate 表结构对齐。IF NOT EXISTS 让已有 SQLite 库可直接启动。
CREATE TABLE IF NOT EXISTS `accounts` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `username` text NOT NULL,
  `password_hash` text NOT NULL,
  `status` integer NOT NULL DEFAULT 1,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_accounts_username` ON `accounts`(`username`);

CREATE TABLE IF NOT EXISTS `mailbox_messages` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `player_id` text NOT NULL,
  `title` text NOT NULL,
  `body` text NOT NULL,
  `read` numeric NOT NULL DEFAULT false,
  `created_at` datetime
);
CREATE INDEX IF NOT EXISTS `idx_mailbox_messages_player_id` ON `mailbox_messages`(`player_id`);

CREATE TABLE IF NOT EXISTS `friends_friendships` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `player_id` text NOT NULL,
  `friend_id` text NOT NULL,
  `status` text NOT NULL DEFAULT 'pending',
  `created_at` datetime
);
CREATE INDEX IF NOT EXISTS `idx_friends_friendships_friend_id` ON `friends_friendships`(`friend_id`);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_friends_pair` ON `friends_friendships`(`player_id`,`friend_id`);

CREATE TABLE IF NOT EXISTS `inventory_stacks` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `player_id` text NOT NULL,
  `item_id` integer NOT NULL,
  `quantity` integer NOT NULL DEFAULT 0,
  `updated_at` datetime,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_inv_player_item` ON `inventory_stacks`(`player_id`,`item_id`);
