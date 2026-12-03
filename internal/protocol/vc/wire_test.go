package vc

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"io"
	"reflect"
	"testing"
	"testing/iotest"
)

func TestRetailCryptoVectors(t *testing.T) {
	var seed [seedSize]byte
	for i := range seed {
		seed[i] = byte(i)
	}
	s := newStream(seed)
	var streamBytes [32]byte
	s.apply(streamBytes[:7])
	s.apply(streamBytes[7:])
	if got := hex.EncodeToString(streamBytes[:]); got != "cf836c5c9ee786547740766e5d7ead6fd6e09e2678a3c8bf6e2675f141346a0a" {
		t.Fatalf("stream = %s", got)
	}
	digest := passwordKey([]byte("fixture-password"), [8]byte{'S', 'a', 'l', 't', '1', '2', '3', '4'})
	if got := hex.EncodeToString(digest[:]); got != "8553b8a511a91b993e30209a73519ef9d4fd8fe1" {
		t.Fatalf("password key = %s", got)
	}
	var key [32]byte
	for i := range key {
		key[i] = byte(i)
	}
	wrapped, err := wrapSeed(key[:], seed)
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(wrapped[:]); got != "6104728732e5cfdd0b46b9f1c7cdadff" {
		t.Fatalf("wrapped greeting = %s", got)
	}
}

func TestControlReadsFragmentedFrames(t *testing.T) {
	var wire bytes.Buffer
	send := Control{conn: &wire, out: newStream([seedSize]byte{})}
	receive := Control{
		conn: struct {
			io.Reader
			io.Writer
		}{iotest.HalfReader(&wire), &wire},
		in: newStream([seedSize]byte{}),
	}
	frames := []Frame{
		{Opcode: 0x22, Title: 21950, Token: 9, Flags: 4, Payload: []byte{7, 0, 0, 0}},
		{Opcode: 0x7e, Title: 21950, Token: 11, Payload: []byte{}},
	}
	for _, frame := range frames {
		if err := send.WriteFrame(frame); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range frames {
		got, err := receive.ReadFrame()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("frame = %#v, %v; want %#v", got, err, want)
		}
	}
}

func TestControlReadsRetailProfileUpload(t *testing.T) {
	payload := make([]byte, 12+0x8078)
	binary.LittleEndian.PutUint32(payload, 0x10000)
	copy(payload[4:], "VIP\x00")
	binary.LittleEndian.PutUint32(payload[8:], 0x8078)
	var header [headerSize]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(payload))<<8|0x4a)
	binary.LittleEndian.PutUint16(header[4:], 21950)
	header[6], header[7] = 9, checksum(payload)
	data := append(header[:], payload...)
	stream := newStream([seedSize]byte{})
	stream.apply(data)
	wire := bytes.NewBuffer(data)
	control := Control{conn: wire, in: newStream([seedSize]byte{})}
	frame, err := control.ReadFrame()
	if err != nil || frame.Opcode != 0x4a || !bytes.Equal(frame.Payload, payload) {
		t.Fatalf("reading V.I.P. upload: opcode 0x%02x, %d bytes, %v", frame.Opcode, len(frame.Payload), err)
	}
	if err := control.WriteFrame(frame); err == nil {
		t.Fatal("allowed an oversized reply to the retail client")
	}
}
