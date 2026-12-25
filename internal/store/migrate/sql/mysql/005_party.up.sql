CREATE TABLE IF NOT EXISTS parties (
  id VARCHAR(64) NOT NULL PRIMARY KEY,
  leader_id VARCHAR(64) NOT NULL,
  room_id VARCHAR(64) NOT NULL DEFAULT '',
  created_at DATETIME(3) NULL,
  KEY idx_parties_leader_id (leader_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS party_members (
  party_id VARCHAR(64) NOT NULL,
  player_id VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NULL,
  PRIMARY KEY (party_id, player_id),
  UNIQUE KEY idx_party_members_player_id (player_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE IF NOT EXISTS party_invites (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  party_id VARCHAR(64) NOT NULL,
  inviter_id VARCHAR(64) NOT NULL,
  invitee_id VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NULL,
  UNIQUE KEY idx_party_invitee (party_id, invitee_id),
  KEY idx_party_invites_invitee_id (invitee_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
