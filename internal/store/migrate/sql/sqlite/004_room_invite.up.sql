-- 实例房好友邀请。已有 SQLite 库（001–003）可直接建表。
CREATE TABLE IF NOT EXISTS `room_invites` (
  `id` integer PRIMARY KEY AUTOINCREMENT,
  `room_id` text NOT NULL,
  `inviter_id` text NOT NULL,
  `invitee_id` text NOT NULL,
  `created_at` datetime
);
CREATE UNIQUE INDEX IF NOT EXISTS `idx_room_invitee` ON `room_invites`(`room_id`,`invitee_id`);
CREATE INDEX IF NOT EXISTS `idx_room_invites_invitee_id` ON `room_invites`(`invitee_id`);
