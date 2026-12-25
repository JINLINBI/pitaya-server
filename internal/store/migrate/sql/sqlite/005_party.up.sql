-- 组队。已有 SQLite 库（001–004）可直接建表。
CREATE TABLE IF NOT EXISTS `parties` (
  `id` text PRIMARY KEY,
  `leader_id` text NOT NULL,
  `room_id` text NOT NULL DEFAULT '',
  `created_at` datetime
);
CREATE INDEX IF NOT EXISTS `idx_parties_leader_id` ON `parties`(`leader_id`);
CREATE TABLE IF NOT EXISTS `party_members` (
  `party_id` text NOT NULL,
  `player_id` text NOT NULL,
  `created_at` datetime,
  PRIMARY KEY (`party_id`, `player_id`)
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_party_members_player_id` ON `party_members`(`player_id`);
CREATE TABLE IF NOT EXISTS `party_invites` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `party_id` text NOT NULL,
  `inviter_id` text NOT NULL,
  `invitee_id` text NOT NULL,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_party_invitee` ON `party_invites`(`party_id`,`invitee_id`);
CREATE INDEX IF NOT EXISTS `idx_party_invites_invitee_id` ON `party_invites`(`invitee_id`);
