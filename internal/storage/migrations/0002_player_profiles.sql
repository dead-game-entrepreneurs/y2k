CREATE TABLE player_profiles (
    title_id integer NOT NULL,
    player_id bigint NOT NULL,
    profile bytea NOT NULL,
    PRIMARY KEY (title_id, player_id),
    FOREIGN KEY (title_id, player_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
