CREATE TABLE friend_messages (
    message_id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title_id integer NOT NULL,
    sender_id bigint NOT NULL,
    recipient_id bigint NOT NULL,
    lobby_message boolean NOT NULL,
    content bytea NOT NULL CHECK (octet_length(content) BETWEEN 4 AND 4096),
    sent_at timestamptz NOT NULL DEFAULT now(),
    read_at timestamptz,
    CHECK (sender_id <> recipient_id),
    FOREIGN KEY (title_id, sender_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE,
    FOREIGN KEY (title_id, recipient_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
CREATE INDEX friend_messages_recipient_idx ON friend_messages (title_id, recipient_id, sent_at DESC, message_id DESC);

CREATE TABLE friend_message_blocks (
    title_id integer NOT NULL,
    recipient_id bigint NOT NULL,
    sender_id bigint NOT NULL,
    CHECK (sender_id <> recipient_id),
    PRIMARY KEY (title_id, recipient_id, sender_id),
    FOREIGN KEY (title_id, sender_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE,
    FOREIGN KEY (title_id, recipient_id) REFERENCES accounts (title_id, player_id) ON DELETE CASCADE
);
