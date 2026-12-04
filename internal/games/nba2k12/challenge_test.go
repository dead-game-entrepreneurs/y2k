package nba2k12

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"testing"

	"github.com/dead-game-entrepreneurs/y2k/internal/protocol/vc"
)

type challengeClient struct {
	*lobbySession
	frames []vc.Frame
}

func newChallengeLobby(t *testing.T) (*challengeClient, *challengeClient) {
	t.Helper()
	lobby := &lobbyService{
		members: make(map[uint64]*lobbySession),
		matches: make(map[uint64]matchAdvertisement),
		online:  make(map[uint64]*lobbySession),
		offers:  make(map[socialOffer]offerState),
	}
	join := func(id uint64, ip string, probe uint64) *challengeClient {
		client := &challengeClient{}
		client.lobbySession = &lobbySession{
			lobby: lobby, player: vc.Player{ID: id, Name: "Player"}, peerIP: netip.MustParseAddr(ip),
			notify: func(frame vc.Frame) { client.frames = append(client.frames, frame) },
		}
		lobby.members[id] = client.lobbySession
		if got := client.Replies(context.Background(), vc.Frame{Opcode: 0x35, Payload: binary.LittleEndian.AppendUint64(nil, probe)}); got == nil || len(got) != 0 {
			t.Fatalf("0x35 replies = %x", got)
		}
		return client
	}
	return join(1, "198.51.100.1", 0xaaaa0001), join(2, "203.0.113.2", 0xbbbb0002)
}

func challengeMessage(kind uint32, target uint64, body []byte) vc.Frame {
	payload := binary.LittleEndian.AppendUint16(nil, 0) // lobby route
	payload = binary.LittleEndian.AppendUint16(payload, 0)
	payload = binary.LittleEndian.AppendUint32(payload, kind)
	payload = binary.LittleEndian.AppendUint32(payload, publicLobbyID)
	payload = binary.LittleEndian.AppendUint32(payload, 1)
	payload = binary.LittleEndian.AppendUint64(payload, target)
	payload = binary.LittleEndian.AppendUint16(payload, uint16(len(body)))
	return vc.Frame{Opcode: 0x65, Payload: append(payload, body...)}
}

func challengeRecord(sender uint64) []byte {
	record := make([]byte, challengeRecordSize)
	binary.LittleEndian.PutUint64(record[settingsSenderOffset:], sender)
	binary.LittleEndian.PutUint32(record[0xb0:], 0x001e0027) // build word, forwarded unchanged
	return record
}

func (c *challengeClient) take() []vc.Frame {
	frames := c.frames
	c.frames = nil
	return frames
}

func TestPeerRecordReturnsProbeIDAndAddress(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	ctx := context.Background()
	got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, 2)})
	want := binary.LittleEndian.AppendUint32(nil, 0)
	want = binary.LittleEndian.AppendUint64(want, 0xbbbb0002)
	want = append(want, 203, 0, 113, 2)
	want = append(want, make([]byte, 12)...)
	if len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Fatalf("0xb6 = %x, want %x", got, want)
	}
	for _, id := range []uint64{1, 99} {
		got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, id)})
		if len(got) != 1 || !bytes.Equal(got[0], []byte{1, 0, 0, 0}) {
			t.Fatalf("0xb6 for player %d = %x", id, got)
		}
	}

	// The lobby menu then asks the server to introduce its probe.
	probe := binary.LittleEndian.AppendUint32(nil, 1)
	probe = binary.LittleEndian.AppendUint64(probe, 0xbbbb0002)
	got = alice.Replies(ctx, vc.Frame{Opcode: 0x06, Payload: probe})
	if len(got) != 1 || !bytes.Equal(got[0], append(binary.LittleEndian.AppendUint64(nil, 0xbbbb0002), 1, 0, 0, 0)) {
		t.Fatalf("0x86 = %x", got)
	}
	notice := append(binary.LittleEndian.AppendUint64(nil, 0xbbbb0002), 198, 51, 100, 1)
	if frames := bob.take(); len(frames) != 1 || frames[0].Opcode != 0x06 || !bytes.Equal(frames[0].Payload, notice) {
		t.Fatalf("probe notice = %+v", frames)
	}
	if got := alice.Replies(ctx, vc.Frame{Opcode: 0x1e}); got == nil || len(got) != 0 {
		t.Fatalf("0x1e replies = %x", got)
	}
}

func TestChallengeOfferAndAccept(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	ctx := context.Background()
	send := func(from *challengeClient, kind uint32, target uint64, body []byte) {
		t.Helper()
		if got := from.Replies(ctx, challengeMessage(kind, target, body)); got == nil || len(got) != 0 {
			t.Fatalf("kind %d replies = %x", kind, got)
		}
	}
	delivered := func(to *challengeClient, sender *challengeClient, kind uint32, body []byte) {
		t.Helper()
		want := encodeSocialDelivery(sender.player, 0, kind, body)
		frames := to.take()
		if len(frames) != 1 || frames[0].Opcode != 0xe5 || !bytes.Equal(frames[0].Payload, want) {
			t.Fatalf("kind %d delivery = %+v", kind, frames)
		}
	}

	if got := alice.Replies(ctx, challengeMessage(challengeOffer, 2, challengeRecord(7))); got != nil {
		t.Fatalf("offer with a forged sender replied %x", got)
	}
	send(bob, challengeAccept, 1, nil)
	if len(alice.frames) != 0 {
		t.Fatal("accept without an offer was delivered")
	}

	record := challengeRecord(1)
	send(alice, challengeOffer, 2, record)
	delivered(bob, alice, challengeOffer, record)
	send(bob, challengeAccept, 1, nil)
	frames := alice.take()
	notice := append(binary.LittleEndian.AppendUint64(nil, 0xaaaa0001), 203, 0, 113, 2)
	if len(frames) != 2 || frames[0].Opcode != 0x06 || !bytes.Equal(frames[0].Payload, notice) ||
		frames[1].Opcode != 0xe5 || !bytes.Equal(frames[1].Payload, encodeSocialDelivery(bob.player, 0, challengeAccept, nil)) {
		t.Fatalf("accept frames = %+v", frames)
	}
	if _, ok := alice.introductions[bob.lobbySession]; !ok {
		t.Fatal("accepted challenge was not introduced for ranked results")
	}
	send(bob, challengeAccept, 1, nil)
	if len(alice.frames) != 0 {
		t.Fatal("a second accept was delivered")
	}
}

func TestChallengeDeclineAndCancel(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	ctx := context.Background()
	reason := []byte{9, 0, 0, 0}
	alice.Replies(ctx, challengeMessage(challengeOffer, 2, challengeRecord(1)))
	bob.take()
	bob.Replies(ctx, challengeMessage(challengeDecline, 1, reason))
	if frames := alice.take(); len(frames) != 1 || !bytes.Equal(frames[0].Payload, encodeSocialDelivery(bob.player, 0, challengeDecline, reason)) {
		t.Fatalf("decline = %+v", frames)
	}

	alice.Replies(ctx, challengeMessage(challengeOffer, 2, challengeRecord(1)))
	bob.take()
	alice.Replies(ctx, challengeMessage(challengeCancel, 2, nil))
	if frames := bob.take(); len(frames) != 1 || !bytes.Equal(frames[0].Payload, encodeSocialDelivery(alice.player, 0, challengeCancel, nil)) {
		t.Fatalf("cancel = %+v", frames)
	}
	// Leaving the lobby sends a cancel to a cleared target.
	if got := alice.Replies(ctx, challengeMessage(challengeCancel, 0, nil)); got == nil || len(got) != 0 || len(bob.frames) != 0 {
		t.Fatalf("cleared cancel replies %x and delivered %d", got, len(bob.frames))
	}
	delete(alice.lobby.members, 2)
	if got := alice.Replies(ctx, challengeMessage(challengeOffer, 2, challengeRecord(1))); got == nil || len(got) != 0 || len(bob.frames) != 0 {
		t.Fatalf("offer to a player outside the lobby replied %x", got)
	}
}

func TestSameNATPlayersGetLANAddresses(t *testing.T) {
	alice, bob := newChallengeLobby(t)
	ctx := context.Background()
	shared := netip.MustParseAddr("198.51.100.1")
	alice.lanIP, bob.peerIP, bob.lanIP = netip.MustParseAddr("192.168.1.10"), shared, netip.MustParseAddr("192.168.1.20")

	got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, 2)})
	if len(got) != 1 || !bytes.Equal(got[0][12:16], []byte{192, 168, 1, 20}) {
		t.Fatalf("0xb6 = %x, want Bob's LAN address", got)
	}
	probe := binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32(nil, 1), 0xbbbb0002)
	alice.Replies(ctx, vc.Frame{Opcode: 0x06, Payload: probe})
	if frames := bob.take(); len(frames) != 1 || !bytes.Equal(frames[0].Payload[8:], []byte{192, 168, 1, 10}) {
		t.Fatalf("probe notice = %+v, want Alice's LAN address", frames)
	}

	// A public LAN report or a different public address keeps the public IPv4.
	bob.lanIP = netip.MustParseAddr("203.0.113.9")
	if got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, 2)}); !bytes.Equal(got[0][12:16], []byte{198, 51, 100, 1}) {
		t.Fatalf("0xb6 with a public LAN report = %x", got)
	}
	bob.lanIP, bob.peerIP = netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("203.0.113.2")
	if got := alice.Replies(ctx, vc.Frame{Opcode: 0x36, Payload: binary.LittleEndian.AppendUint64(nil, 2)}); !bytes.Equal(got[0][12:16], []byte{203, 0, 113, 2}) {
		t.Fatalf("0xb6 across NATs = %x", got)
	}
}
