CREATE TABLE IF NOT EXISTS room_invites (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  room_id VARCHAR(64) NOT NULL,
  inviter_id VARCHAR(64) NOT NULL,
  invitee_id VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NULL,
  UNIQUE KEY idx_room_invitee (room_id, invitee_id),
  KEY idx_room_invites_invitee_id (invitee_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
