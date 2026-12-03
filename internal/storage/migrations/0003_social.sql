CREATE TABLE friendships (
    title_id integer NOT NULL,
    player_low bigint NOT NULL,
    player_high bigint NOT NULL,
    proposer bigint NOT NULL CHECK (proposer IN (player_low, player_high)),
    accepted boolean NOT NULL DEFAULT false,
    CHECK (player_low < player_high),
    PRIMARY KEY (title_id, player_low, player_high),
    FOREIGN KEY (title_id, player_low) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE,
    FOREIGN KEY (title_id, player_high) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
CREATE INDEX friendships_player_high_idx ON friendships (title_id, player_high);

CREATE TABLE player_social_filters (
    title_id integer NOT NULL,
    owner_id bigint NOT NULL,
    target_id bigint NOT NULL,
    filter smallint NOT NULL CHECK (filter IN (1, 2)),
    CHECK (owner_id <> target_id),
    PRIMARY KEY (title_id, owner_id, filter, target_id),
    FOREIGN KEY (title_id, owner_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE,
    FOREIGN KEY (title_id, target_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
