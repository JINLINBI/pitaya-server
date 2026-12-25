CREATE TABLE IF NOT EXISTS room_invites (
  id BIGSERIAL PRIMARY KEY,
  room_id VARCHAR(64) NOT NULL,
  inviter_id VARCHAR(64) NOT NULL,
  invitee_id VARCHAR(64) NOT NULL,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_room_invitee ON room_invites (room_id, invitee_id);
CREATE INDEX IF NOT EXISTS idx_room_invites_invitee_id ON room_invites (invitee_id);
