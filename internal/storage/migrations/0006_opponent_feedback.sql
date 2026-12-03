CREATE TABLE opponent_feedback (
    title_id integer NOT NULL,
    reporter_id bigint NOT NULL,
    opponent_id bigint NOT NULL,
    sentiment smallint NOT NULL CHECK (sentiment BETWEEN 0 AND 2),
    detail smallint NOT NULL CHECK (detail BETWEEN 0 AND 3),
    submitted_at timestamptz NOT NULL DEFAULT now(),
    CHECK (reporter_id <> opponent_id),
    PRIMARY KEY (title_id, reporter_id, opponent_id),
    FOREIGN KEY (title_id, reporter_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE,
    FOREIGN KEY (title_id, opponent_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
