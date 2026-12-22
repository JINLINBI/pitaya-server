CREATE TABLE IF NOT EXISTS accounts (
  id BIGSERIAL PRIMARY KEY,
  username VARCHAR(64) NOT NULL,
  password_hash VARCHAR(255) NOT NULL,
  status SMALLINT NOT NULL DEFAULT 1,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_accounts_username ON accounts (username);

CREATE TABLE IF NOT EXISTS mailbox_messages (
  id BIGSERIAL PRIMARY KEY,
  player_id VARCHAR(64) NOT NULL,
  title VARCHAR(128) NOT NULL,
  body VARCHAR(2048) NOT NULL,
  read BOOLEAN NOT NULL DEFAULT FALSE,
  created_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_mailbox_messages_player_id ON mailbox_messages (player_id);

CREATE TABLE IF NOT EXISTS friends_friendships (
  id BIGSERIAL PRIMARY KEY,
  player_id VARCHAR(64) NOT NULL,
  friend_id VARCHAR(64) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'pending',
  created_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS idx_friends_friendships_friend_id ON friends_friendships (friend_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_friends_pair ON friends_friendships (player_id, friend_id);

CREATE TABLE IF NOT EXISTS inventory_stacks (
  id BIGSERIAL PRIMARY KEY,
  player_id VARCHAR(64) NOT NULL,
  item_id INTEGER NOT NULL,
  quantity INTEGER NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_inv_player_item ON inventory_stacks (player_id, item_id);
