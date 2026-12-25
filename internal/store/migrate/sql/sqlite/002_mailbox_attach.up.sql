-- 邮件附件：一封信最多附带一个堆叠道具。已有 SQLite 库（001 / 历史 AutoMigrate）可直接 ALTER。
ALTER TABLE `mailbox_messages` ADD COLUMN `attach_item_id` integer NOT NULL DEFAULT 0;
ALTER TABLE `mailbox_messages` ADD COLUMN `attach_qty` integer NOT NULL DEFAULT 0;
ALTER TABLE `mailbox_messages` ADD COLUMN `attach_claimed` numeric NOT NULL DEFAULT false;
