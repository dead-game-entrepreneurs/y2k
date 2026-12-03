package vc

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
)

const (
	headerSize = 8
	// The retail client can build uploads and reports with a larger buffer
	// than it reserves for receiving replies.
	maxRequestPayload = 0xf000
	MaxReplyPayload   = 0x5400 - headerSize
)

type Frame struct {
	Opcode  byte
	Title   uint16
	Token   byte
	Flags   byte
	Payload []byte
}

func (f Frame) ReplyOpcode() byte {
	switch f.Opcode {
	case 0x0f: // Player-card rating
		return 0x8e
	case 0x1c: // Detailed rating and history
		return 0x8f
	case 0x55: // Match report
		return 0x56
	case 0x61: // Lobby leave uses the join/leave acknowledgement.
		return 0xe0
	default:
		return f.Opcode | 0x80
	}
}

func checksum(payload []byte) byte {
	value := byte(0xff)
	for _, b := range payload {
		value = b * (value ^ b)
	}
	return value
}

type Control struct {
	conn    io.ReadWriter
	in, out stream
}

// AcceptControl sends the server greeting before processing any frames.
func AcceptControl(conn io.ReadWriter, key [32]byte) (*Control, error) {
	var seed [seedSize]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	greeting, err := wrapSeed(key[:], seed)
	if err != nil {
		return nil, err
	}
	if err := writeFull(conn, greeting[:]); err != nil {
		return nil, err
	}
	s := newStream(seed)
	return &Control{conn: conn, in: s, out: s}, nil
}

func (c *Control) ReadFrame() (Frame, error) {
	var header [headerSize]byte
	if _, err := io.ReadFull(c.conn, header[:]); err != nil {
		return Frame{}, err
	}
	c.in.apply(header[:])
	word := binary.LittleEndian.Uint32(header[:])
	size := (word >> 8) & 0xfffff
	if size > maxRequestPayload {
		return Frame{}, errors.New("control request exceeds payload limit")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(c.conn, payload); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	c.in.apply(payload)
	if checksum(payload) != header[7] {
		return Frame{}, errors.New("payload checksum mismatch")
	}
	return Frame{
		Opcode: byte(word), Title: binary.LittleEndian.Uint16(header[4:]),
		Token: header[6], Flags: byte(word >> 28), Payload: payload,
	}, nil
}

func (c *Control) WriteFrame(f Frame) error {
	if len(f.Payload) > MaxReplyPayload || f.Flags > 0xf {
		return errors.New("invalid control frame size or flags")
	}
	data := make([]byte, headerSize+len(f.Payload))
	word := uint32(f.Opcode) | uint32(len(f.Payload))<<8 | uint32(f.Flags)<<28
	binary.LittleEndian.PutUint32(data, word)
	binary.LittleEndian.PutUint16(data[4:], f.Title)
	data[6], data[7] = f.Token, checksum(f.Payload)
	copy(data[headerSize:], f.Payload)
	c.out.apply(data)
	return writeFull(c.conn, data)
}

func writeFull(w io.Writer, data []byte) error {
	n, err := w.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
