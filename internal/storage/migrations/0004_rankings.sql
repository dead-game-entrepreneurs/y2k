CREATE TABLE ranked_matches (
    title_id integer NOT NULL,
    match_id uuid NOT NULL,
    wire_id bigint NOT NULL,
    player_low bigint NOT NULL,
    player_high bigint NOT NULL,
    winner_id bigint CHECK (winner_id IN (player_low, player_high)),
    scope integer,
    finished_at timestamptz,
    CHECK (player_low < player_high),
    PRIMARY KEY (title_id, match_id)
);
CREATE INDEX ranked_matches_low_idx ON ranked_matches (title_id, player_low, finished_at DESC) WHERE winner_id IS NOT NULL;
CREATE INDEX ranked_matches_high_idx ON ranked_matches (title_id, player_high, finished_at DESC) WHERE winner_id IS NOT NULL;
CREATE INDEX ranked_matches_scope_idx ON ranked_matches (title_id, scope) WHERE winner_id IS NOT NULL;

CREATE TABLE ranked_reports (
    title_id integer NOT NULL,
    match_id uuid NOT NULL,
    reporter_id bigint NOT NULL,
    part smallint NOT NULL CHECK (part BETWEEN 1 AND 3),
    body bytea NOT NULL,
    PRIMARY KEY (title_id, match_id, reporter_id, part),
    FOREIGN KEY (title_id, match_id) REFERENCES ranked_matches (title_id, match_id) ON DELETE CASCADE
);

CREATE TABLE player_record_fields (
    title_id integer NOT NULL,
    player_id bigint NOT NULL,
    scope integer NOT NULL,
    field_id integer NOT NULL,
    field_type integer NOT NULL,
    value bigint NOT NULL,
    snapshot_at timestamptz,
    PRIMARY KEY (title_id, player_id, scope, field_id, field_type),
    FOREIGN KEY (title_id, player_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
