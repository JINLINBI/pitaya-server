CREATE TABLE IF NOT EXISTS parties (
  id VARCHAR(64) PRIMARY KEY,
  leader_id VARCHAR(64) NOT NULL,
  room_id VARCHAR(64) NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_parties_leader_id ON parties (leader_id);
CREATE TABLE IF NOT EXISTS party_members (
  party_id VARCHAR(64) NOT NULL,
  player_id VARCHAR(64) NOT NULL,
  created_at TIMESTAMPTZ,
  PRIMARY KEY (party_id, player_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_party_members_player_id ON party_members (player_id);
CREATE TABLE IF NOT EXISTS party_invites (
  id BIGSERIAL PRIMARY KEY,
  party_id VARCHAR(64) NOT NULL,
  inviter_id VARCHAR(64) NOT NULL,
  invitee_id VARCHAR(64) NOT NULL,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_party_invitee ON party_invites (party_id, invitee_id);
CREATE INDEX IF NOT EXISTS idx_party_invites_invitee_id ON party_invites (invitee_id);
