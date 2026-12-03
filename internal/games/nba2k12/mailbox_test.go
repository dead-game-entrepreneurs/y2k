package nba2k12

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestDecodeRetailFriendMessage(t *testing.T) {
	wire, err := hex.DecodeString(
		"010000000200000000000000000000000000000000010000400000180000008301" +
			"02060600680069000000c4060a0074006500730074000000",
	)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := decodeMailRequest(wire)
	if !ok || got.cookie != 0x1830000 || len(got.recipients) != 1 || got.recipients[0] != 2 ||
		!bytes.Equal(got.content, wire[33:]) {
		t.Fatalf("invalid decoded friend message: %+v, %v", got, ok)
	}
	for length := range len(wire) {
		if _, ok := decodeMailRequest(wire[:length]); ok {
			t.Fatalf("accepted %d-byte truncated request", length)
		}
	}
	wire[len(wire)-1] = 1
	if _, ok := decodeMailRequest(wire); ok {
		t.Fatal("accepted unterminated message text")
	}
}
