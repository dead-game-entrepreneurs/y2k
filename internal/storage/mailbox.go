package storage

import (
	"context"
	"errors"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
	"github.com/jackc/pgx/v5"
)

const mailboxCapacity = 125 // the retail inbox holds 125 message headers

func (db *Postgres) SendFriendMessages(ctx context.Context, sender vc.Player, recipients []uint64, lobby bool, content []byte) ([]game.FriendMessage, error) {
	tx, err := db.socialTx(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	messages := make([]game.FriendMessage, 0, len(recipients))
	for _, recipient := range recipients {
		if !validPair(sender.ID, recipient) {
			return nil, game.ErrSocialRejected
		}
		ok, err := db.canContact(ctx, tx, int64(sender.ID), int64(recipient), true)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, game.ErrSocialRejected
		}

		msg := game.FriendMessage{Sender: sender, Recipient: recipient, Lobby: lobby, Size: uint16(len(content))}
		var id int32
		err = tx.QueryRow(ctx, `INSERT INTO friend_messages (title_id, sender_id, recipient_id, lobby_message, content)
			SELECT $1, $2, $3, $4, $5 WHERE NOT EXISTS (
				SELECT 1 FROM friend_message_blocks WHERE title_id = $1 AND recipient_id = $3 AND sender_id = $2
			) AND (SELECT count(*) FROM friend_messages WHERE title_id = $1 AND recipient_id = $3) < $6
			RETURNING message_id, sent_at`,
			db.titleID, int64(sender.ID), int64(recipient), lobby, content, mailboxCapacity).Scan(&id, &msg.SentAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, game.ErrSocialRejected
		}
		if err != nil {
			return nil, err
		}
		msg.ID = uint32(id)
		messages = append(messages, msg)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return messages, nil
}

func (db *Postgres) FriendInbox(ctx context.Context, recipient uint64) ([]game.FriendMessage, error) {
	rows, err := db.pool.Query(ctx, `SELECT m.message_id, m.sender_id, a.name, m.lobby_message, m.sent_at,
			m.read_at IS NOT NULL, octet_length(m.content)
		FROM friend_messages m JOIN accounts a ON a.title_id = m.title_id AND a.player_id = m.sender_id
		WHERE m.title_id = $1 AND m.recipient_id = $2
		ORDER BY m.sent_at DESC, m.message_id DESC LIMIT $3`, db.titleID, int64(recipient), mailboxCapacity)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (game.FriendMessage, error) {
		msg := game.FriendMessage{Recipient: recipient}
		var id, length int32
		var sender int64
		err := row.Scan(&id, &sender, &msg.Sender.Name, &msg.Lobby, &msg.SentAt, &msg.Read, &length)
		msg.ID, msg.Sender.ID, msg.Size = uint32(id), uint64(sender), uint16(length)
		return msg, err
	})
}

func (db *Postgres) ReadFriendMessage(ctx context.Context, recipient uint64, messageID uint32) ([]byte, error) {
	var content []byte
	err := db.pool.QueryRow(ctx, `UPDATE friend_messages SET read_at = coalesce(read_at, now())
		WHERE title_id = $1 AND recipient_id = $2 AND message_id = $3 RETURNING content`,
		db.titleID, int64(recipient), int32(messageID)).Scan(&content)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return content, err
}

func (db *Postgres) DeleteFriendMessage(ctx context.Context, recipient uint64, messageID uint32, blockSender uint64) error {
	tx, err := db.socialTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sender int64
	err = tx.QueryRow(ctx, `DELETE FROM friend_messages WHERE title_id = $1 AND recipient_id = $2 AND message_id = $3
		AND ($4 = 0 OR sender_id = $4) RETURNING sender_id`,
		db.titleID, int64(recipient), int32(messageID), int64(blockSender)).Scan(&sender)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if blockSender != 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO friend_message_blocks (title_id, recipient_id, sender_id)
			VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, db.titleID, int64(recipient), sender); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
