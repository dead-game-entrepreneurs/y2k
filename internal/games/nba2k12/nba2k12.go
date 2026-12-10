// Package nba2k12 implements the US PS2 title adapter.
package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"time"
	"unicode/utf16"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

// The retail client's login key material, stored as UTF-16 strings in
// SLUS_219.50: the greeting key at 0x00916792 and the password salt at
// 0x009166fc. Both are placeholder text, not secrets.
var material = game.Material{
	GreetingKey:  [32]byte([]byte("12345678901234567890123456789012")),
	PasswordSalt: [8]byte([]byte("NETMARE2")),
}

const (
	vipSize   = 0x8078
	chunkSize = 1024
	titleID   = 21950
)

func Definition() game.Definition {
	lobby := lobbyService{
		members: make(map[uint64]*lobbySession),
		matches: make(map[uint64]matchAdvertisement),
		online:  make(map[uint64]*lobbySession),
		players: make(map[uint64]*lobbySession),
		offers:  make(map[socialOffer]offerState),
	}
	return game.Definition{
		Key: "nba2k12", Name: "NBA 2K12", Platform: "PS2", Hostname: "nba2k9.games.2ksports.com",
		TitleID: titleID, Version: 0x20040615, Port: 3659,
		Material: material,
		OpenSession: func(player vc.Player, endpoint game.Endpoint, notify func(vc.Frame), services game.Services) game.Session {
			session := &lobbySession{lobby: &lobby, player: player, peerIP: endpoint.Public, lanIP: endpoint.LAN, notify: notify, services: services}
			lobby.join(session)
			return session
		},
		OpenRelay: func(config game.RelayConfig) (func(context.Context) error, error) {
			relay := newGameRelay(config.Public, config.Log, relayConfig{MaskSync: config.MaskSync, CaptureDir: config.CaptureDir})
			serve, err := relay.open(netip.AddrPortFrom(config.Bind, relayPort))
			if err != nil {
				return nil, err
			}
			lobby.relay = relay
			lobby.policy = newRelayPolicy(!config.Adaptive, config.Log)
			return serve, nil
		},
		Activity: lobby.activity,
	}
}

func replies(frame vc.Frame) [][]byte {
	var body []byte
	switch frame.Opcode {
	case 0x44:
		if len(frame.Payload) != 2 || binary.LittleEndian.Uint16(frame.Payload) != titleID {
			return nil
		}
		body = append(bytes.Clone(frame.Payload), "NBA 2K12\x00"...)
	case 0x48:
		body = make([]byte, 1)
	case 0x49, 0x3c, 0x3e:
		body = make([]byte, 2)
	case 0x15, 0x1b, 0x4b:
		body = make([]byte, 4)
	case 0x22:
		if len(frame.Payload) != 4 || binary.LittleEndian.Uint32(frame.Payload) != 7 {
			return nil
		}
		body = []byte{7, 0, 0, 0, 0, 0, 0, 0} // subtype 7, zero entries
	case 0x3d, 0x3f:
		body = append([]byte{1, 0, 0, 0}, "Content unavailable\x00"...)
	default:
		return nil
	}
	return [][]byte{body}
}

func (s *lobbySession) uploadVIP(ctx context.Context, request []byte) [][]byte {
	const headerSize = 12
	failed := [][]byte{{1, 0, 0, 0}}
	if len(request) != headerSize+vipSize || binary.LittleEndian.Uint32(request) != 0x10000 ||
		!bytes.Equal(request[4:8], []byte("VIP\x00")) || binary.LittleEndian.Uint32(request[8:]) != vipSize {
		return failed
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.services.Profiles.SaveProfile(ctx, s.player.ID, request[headerSize:]); err != nil {
		return failed
	}
	return [][]byte{make([]byte, 4)}
}

func (s *lobbySession) downloadVIP(ctx context.Context, request []byte) [][]byte {
	missing := [][]byte{make([]byte, 8)} // zero offset and size mean no file
	if len(request) != 16 || binary.LittleEndian.Uint32(request) != 0x10000 ||
		binary.LittleEndian.Uint64(request[4:]) != s.player.ID || !bytes.Equal(request[12:], []byte("VIP\x00")) {
		return missing
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	profile, err := s.services.Profiles.LoadProfile(ctx, s.player.ID)
	if err != nil {
		return missing
	}
	if profile == nil {
		// Match the fresh profile created by the retail client at 0x001a8d08.
		profile = make([]byte, vipSize)
		binary.LittleEndian.PutUint32(profile, vipSize)
		for i, unit := range utf16.Encode([]rune(s.player.Name)) {
			binary.LittleEndian.PutUint16(profile[4+2*i:], unit)
		}
	}
	var chunks [][]byte
	for offset := 0; offset < len(profile); offset += chunkSize {
		end := min(offset+chunkSize, len(profile))
		chunk := binary.LittleEndian.AppendUint32(nil, uint32(offset))
		chunk = binary.LittleEndian.AppendUint32(chunk, uint32(end-offset))
		chunks = append(chunks, append(chunk, profile[offset:end]...))
	}
	// The exact expected byte count completes the fixed-size download.
	return chunks
}
