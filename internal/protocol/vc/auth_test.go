package vc

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
)

type missingAccounts struct{}

func (missingAccounts) FindAccount(context.Context, string) (Account, error) {
	return Account{}, ErrAccountNotFound
}

func (missingAccounts) CreateAccount(context.Context, string, [20]byte) (Account, error) {
	return Account{}, ErrRegistrationDisabled
}

func TestLoginRecordsReportedLANAddress(t *testing.T) {
	const version = 0x20040615
	payload := binary.LittleEndian.AppendUint32(nil, version)
	payload = append(payload, "Player\x00"...)
	// 0x00509380 packs 192.168.2.10 as a<<24|b<<16|c<<8|d.
	payload = binary.LittleEndian.AppendUint32(payload, 0xc0a8020a)
	payload = binary.LittleEndian.AppendUint32(payload, 0x12345678)
	login := NewLogin(missingAccounts{}, [8]byte{}, version)
	if _, _, err := login.Handle(context.Background(), LoginRequest, payload); err != nil {
		t.Fatal(err)
	}
	if got := login.LocalIP(); got != netip.MustParseAddr("192.168.2.10") {
		t.Fatalf("LocalIP = %v", got)
	}
}
