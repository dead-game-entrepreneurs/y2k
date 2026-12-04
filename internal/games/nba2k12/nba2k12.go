// Package nba2k12 implements the US PS2 title adapter.
package nba2k12

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"time"
	"unicode/utf16"

	"github.com/dead-game-entrepreneurs/y2k/internal/game"
	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

const (
	executableSHA256 = "e9adcd621893add90d1716c9324741049d7de1efc8d90359e4fb4492894d66de"
	vipSize          = 0x8078
	chunkSize        = 1024
	titleID          = 21950
)

func Definition() game.Definition {
	lobby := lobbyService{
		members: make(map[uint64]*lobbySession),
		matches: make(map[uint64]matchAdvertisement),
		online:  make(map[uint64]*lobbySession),
		offers:  make(map[socialOffer]offerState),
	}
	return game.Definition{
		Key: "nba2k12", Hostname: "nba2k9.games.2ksports.com",
		TitleID: titleID, Version: 0x20040615, Port: 3659,
		DefaultELF: "disc/nba2k12/SLUS_219.50", LoadMaterial: loadMaterial,
		OpenSession: func(player vc.Player, endpoint game.Endpoint, notify func(vc.Frame), services game.Services) game.Session {
			return &lobbySession{lobby: &lobby, player: player, peerIP: endpoint.Public, lanIP: endpoint.LAN, notify: notify, services: services}
		},
		OpenRelay: func(config game.RelayConfig) (func(context.Context) error, error) {
			relay := newGameRelay(config.Public, config.Log, relayConfig{MaskSync: config.MaskSync, CaptureDir: config.CaptureDir})
			serve, err := relay.open(netip.AddrPortFrom(config.Bind, relayPort))
			if err != nil {
				return nil, err
			}
			lobby.relay = relay
			return serve, nil
		},
	}
}

func loadMaterial(path string) (game.Material, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return game.Material{}, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != executableSHA256 {
		return game.Material{}, fmt.Errorf("%s: expected the US SLUS_219.50 executable", path)
	}
	var material game.Material
	// The file-backed PT_LOAD maps virtual address 0x100000 to file offset 0x1000.
	for i := range material.GreetingKey {
		material.GreetingKey[i] = data[0x916792-0xff000+2*i]
	}
	for i := range material.PasswordSalt {
		material.PasswordSalt[i] = data[0x9166fc-0xff000+2*i]
	}
	return material, nil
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
	case 0x0c, 0x49, 0x3c, 0x3e:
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
