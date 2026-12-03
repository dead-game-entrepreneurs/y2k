package nba2k12

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"time"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

const (
	friendMailFlag = 0x40000001
	lobbyMailFlag  = 0x80000001
	mailReadFlag   = 0x10
)

type mailRequest struct {
	recipients []uint64
	lobby      bool
	cookie     uint32
	content    []byte
}

func decodeMailRequest(data []byte) (mailRequest, bool) {
	const header = 21 // kind, reference, flags, reserved, size, completion cookie
	if len(data) < 4+header {
		return mailRequest{}, false
	}
	count := binary.LittleEndian.Uint32(data)
	if count == 0 || count > 30 || uint32(len(data)-4-header)/8 < count {
		return mailRequest{}, false
	}
	var request mailRequest
	seen := make(map[uint64]bool, count)
	offset := 4 + int(count)*8
	for pos := 4; pos < offset; pos += 8 {
		id := binary.LittleEndian.Uint64(data[pos:])
		if seen[id] || id == 0 {
			return mailRequest{}, false
		}
		seen[id] = true
		request.recipients = append(request.recipients, id)
	}
	data = data[offset:]
	flags := binary.LittleEndian.Uint32(data[9:])
	request.lobby = flags == lobbyMailFlag
	request.cookie = binary.LittleEndian.Uint32(data[17:])
	if data[0] != 0 || binary.LittleEndian.Uint64(data[1:]) != 0 ||
		(flags != friendMailFlag && flags != lobbyMailFlag) ||
		binary.LittleEndian.Uint16(data[13:]) != 0 || request.cookie == 0 ||
		int(binary.LittleEndian.Uint16(data[15:])) != len(data)-header {
		return request, false
	}
	request.content = data[header:]
	return request, validMailContent(request.content)
}

func validMailContent(data []byte) bool {
	// Message text fields are length-prefixed, terminated UTF-16LE.
	// The retail view has space for 48 units of subject and 256 of text.
	seen := make(map[uint16]bool, 2)
	for len(data) >= 4 {
		tag, size := binary.LittleEndian.Uint16(data), int(binary.LittleEndian.Uint16(data[2:]))
		data = data[4:]
		limit := 0
		switch tag {
		case 0x602:
			limit = 48 * 2
		case 0x6c4:
			limit = 256 * 2
		}
		if seen[tag] || size < 2 || size > limit || size%2 != 0 || size > len(data) ||
			binary.LittleEndian.Uint16(data[size-2:]) != 0 {
			return false
		}
		for i := 0; i < size-2; i += 2 {
			if binary.LittleEndian.Uint16(data[i:]) == 0 {
				return false
			}
		}
		seen[tag] = true
		data = data[size:]
	}
	return len(seen) > 0 && len(data) == 0
}

func (s *lobbySession) mailbox(ctx context.Context, frame vc.Frame) [][]byte {
	data := frame.Payload
	store := s.services.Mailbox
	switch frame.Opcode {
	case 0x10:
		request, ok := decodeMailRequest(data)
		if request.cookie == 0 {
			return nil
		}
		id := uint32(0)
		if ok && store != nil {
			id = s.sendMail(ctx, request)
		}
		status := uint32(1)
		if id != 0 {
			status = 0
		}
		body := binary.LittleEndian.AppendUint32(nil, status)
		body = binary.LittleEndian.AppendUint32(body, request.cookie)
		return [][]byte{binary.LittleEndian.AppendUint32(body, id)}
	case 0x11:
		if len(data) != 4 {
			return nil
		}
		id := binary.LittleEndian.Uint32(data)
		var content []byte
		if store != nil {
			var err error
			content, err = store.ReadFriendMessage(ctx, s.player.ID, id)
			if err != nil {
				slog.WarnContext(ctx, "read friend message", "err", err)
			}
		}
		body := binary.LittleEndian.AppendUint32(nil, id)
		body = binary.LittleEndian.AppendUint32(body, uint32(len(content)))
		return [][]byte{append(body, content...)}
	case 0x12:
		if len(data) != 0 {
			return nil
		}
		if store == nil {
			return [][]byte{make([]byte, 4)}
		}
		return s.listMail(ctx, frame.Token)
	case 0x13:
		if len(data) < 8 {
			return nil
		}
		id, action := binary.LittleEndian.Uint32(data), binary.LittleEndian.Uint32(data[4:])
		var sender uint64
		switch {
		case action == 0 && len(data) == 8:
		case action == 1 && len(data) == 16:
			sender = binary.LittleEndian.Uint64(data[8:])
			if sender == 0 {
				return nil
			}
		default:
			return nil
		}
		if store != nil {
			if err := store.DeleteFriendMessage(ctx, s.player.ID, id, sender); err != nil {
				slog.WarnContext(ctx, "delete friend message", "err", err)
			}
		}
		return [][]byte{} // retail deletes its cached header immediately
	}
	return nil
}

func (s *lobbySession) listMail(ctx context.Context, token byte) [][]byte {
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	if s.mailboxReady {
		return [][]byte{make([]byte, 4)}
	}
	messages, err := s.services.Mailbox.FriendInbox(ctx, s.player.ID)
	if err != nil {
		slog.WarnContext(ctx, "load friend inbox", "err", err)
		return [][]byte{make([]byte, 4)}
	}
	s.mailboxReady = true
	// Serialize the login snapshot and live deliveries in the same queue.
	s.notify(vc.Frame{Opcode: 0x92, Token: token, Payload: inboxReply(messages)})
	return [][]byte{}
}

func (s *lobbySession) sendMail(ctx context.Context, request mailRequest) uint32 {
	lobby := s.lobby
	lobby.socialMu.Lock()
	defer lobby.socialMu.Unlock()
	messages, err := s.services.Mailbox.SendFriendMessages(ctx, s.player, request.recipients, request.lobby, request.content)
	if err != nil {
		if !errors.Is(err, game.ErrSocialRejected) {
			slog.WarnContext(ctx, "store friend message", "err", err)
		}
		return 0
	}
	for _, message := range messages {
		peer := lobby.online[message.Recipient]
		if peer != nil && peer.mailboxReady {
			peer.notify(vc.Frame{Opcode: 0x92, Payload: inboxReply([]game.FriendMessage{message})})
		}
	}
	return messages[0].ID
}

func inboxReply(messages []game.FriendMessage) []byte {
	body := binary.LittleEndian.AppendUint32(nil, uint32(len(messages)))
	for _, message := range messages {
		body = binary.LittleEndian.AppendUint64(body, message.Sender.ID)
		body = binary.LittleEndian.AppendUint64(body, 0) // no message reference
		body = binary.LittleEndian.AppendUint64(body, mailboxDate(message.SentAt))
		body = binary.LittleEndian.AppendUint32(body, message.ID)
		flags := uint32(friendMailFlag)
		if message.Lobby {
			flags = lobbyMailFlag
		}
		if message.Read {
			flags |= mailReadFlag
		}
		body = binary.LittleEndian.AppendUint32(body, flags)
		body = binary.LittleEndian.AppendUint32(body, titleID)
		body = binary.LittleEndian.AppendUint16(body, 0)
		body = binary.LittleEndian.AppendUint16(body, message.Size)
		body = append(body, message.Sender.Name...)
		body = append(body, 0, 0) // narrow name terminator and text message kind
	}
	return body
}

func mailboxDate(sent time.Time) uint64 {
	sent = sent.UTC()
	return uint64(sent.Minute())<<8 | uint64(sent.Hour())<<16 | uint64(sent.Day())<<24 |
		uint64(sent.Month())<<32 | uint64(sent.Year())<<40 | uint64(sent.Weekday())<<56
}
