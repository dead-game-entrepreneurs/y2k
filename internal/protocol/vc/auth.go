package vc

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
)

const (
	LoginRequest    byte = 0x01
	RegisterRequest byte = 0x02
	ProofRequest    byte = 0x03
)

type Player struct {
	ID   uint64
	Name string
}

type Account struct {
	Player   Player
	Verifier [20]byte
}

var (
	ErrAccountNotFound      = errors.New("account not found")
	ErrAccountExists        = errors.New("account already exists")
	ErrRegistrationDisabled = errors.New("account registration requires PostgreSQL")
)

type AccountStore interface {
	FindAccount(ctx context.Context, name string) (Account, error)
	CreateAccount(ctx context.Context, name string, verifier [20]byte) (Account, error)
}

func NewTestAccount(id uint64, name, password string, salt [8]byte) (Account, error) {
	for _, field := range [...]struct{ label, value string }{{"account name", name}, {"password", password}} {
		if !validCredential(field.value) {
			return Account{}, fmt.Errorf("%s must be 1–15 printable ASCII characters without spaces", field.label)
		}
	}
	return Account{Player: Player{ID: id, Name: name}, Verifier: passwordKey([]byte(password), salt)}, nil
}

func validCredential(value string) bool {
	if len(value) < 1 || len(value) > 15 {
		return false
	}
	for i := range len(value) {
		if value[i] <= 32 || value[i] >= 127 {
			return false
		}
	}
	return true
}

type Login struct {
	accounts      AccountStore
	account       Account
	salt          [8]byte
	version       uint32
	expectedProof [md5.Size]byte
	awaitingProof bool
	accepted      bool
	localIP       netip.Addr
}

func NewLogin(accounts AccountStore, salt [8]byte, version uint32) *Login {
	return &Login{accounts: accounts, salt: salt, version: version}
}

func (l *Login) Player() (Player, bool) {
	return l.account.Player, l.accepted
}

// LocalIP returns the interface IPv4 the client reported in its login request.
// 0x00509380 stores it as a<<24|b<<16|c<<8|d and the 0x01 and 0x02 builders
// write it as the second-to-last u32 of the request.
func (l *Login) LocalIP() netip.Addr {
	return l.localIP
}

func (l *Login) Handle(ctx context.Context, opcode byte, payload []byte) (byte, []byte, error) {
	if l.accepted {
		return 0, nil, errors.New("login message on an authenticated session")
	}
	if opcode == ProofRequest {
		if !l.awaitingProof || len(payload) != md5.Size {
			return 0, nil, errors.New("unexpected login proof")
		}
		l.awaitingProof = false
		return l.finish(LoginRequest, subtle.ConstantTimeCompare(payload, l.expectedProof[:]) == 1)
	}
	if l.awaitingProof {
		return 0, nil, errors.New("expected login proof")
	}
	tail := 8
	if opcode == RegisterRequest {
		tail = 12 // packed date and two client context words
	}
	if len(payload) < 4+tail+1 || binary.LittleEndian.Uint32(payload) != l.version {
		return 0, nil, errors.New("unexpected client protocol version or length")
	}
	local := binary.LittleEndian.Uint32(payload[len(payload)-8:])
	l.localIP = netip.AddrFrom4([4]byte{byte(local >> 24), byte(local >> 16), byte(local >> 8), byte(local)})
	name, remainder, terminated := bytes.Cut(payload[4:len(payload)-tail], []byte{0})
	if !terminated || !validCredential(string(name)) {
		return reject(opcode, "Use 1-15 printable characters with no spaces for the account name.")
	}
	switch opcode {
	case LoginRequest:
		if len(remainder) != 0 {
			return 0, nil, errors.New("unexpected login fields")
		}
		account, err := l.accounts.FindAccount(ctx, string(name))
		if errors.Is(err, ErrAccountNotFound) {
			return l.finish(LoginRequest, false)
		}
		if err != nil {
			return 0, nil, err
		}
		l.account = account
		var challenge [seedSize]byte
		if _, err := rand.Read(challenge[:]); err != nil {
			return 0, nil, err
		}
		wrapped, err := wrapSeed(l.account.Verifier[:], challenge)
		if err != nil {
			return 0, nil, err
		}
		l.expectedProof = md5.Sum(challenge[:])
		l.awaitingProof = true
		return 0x83, wrapped[:], nil
	case RegisterRequest:
		fields := bytes.Split(remainder, []byte{0})
		if len(fields) != 6 || len(fields[5]) != 0 || !validCredential(string(fields[0])) {
			return reject(RegisterRequest, "Use 1-15 printable characters with no spaces for the password.")
		}
		verifier := passwordKey(fields[0], l.salt)
		return l.register(ctx, string(name), verifier)
	default:
		return 0, nil, errors.New("unsupported auth opcode")
	}
}

func (l *Login) register(ctx context.Context, name string, verifier [20]byte) (byte, []byte, error) {
	account, err := l.accounts.CreateAccount(ctx, name, verifier)
	if errors.Is(err, ErrRegistrationDisabled) {
		return reject(RegisterRequest, "Account creation is unavailable on this server.")
	}
	if errors.Is(err, ErrAccountExists) {
		// Retrying a registration after a dropped reply must keep the same ID.
		account, err = l.accounts.FindAccount(ctx, name)
		if err == nil && subtle.ConstantTimeCompare(verifier[:], account.Verifier[:]) != 1 {
			return reject(RegisterRequest, "That account name is already in use.")
		}
	}
	if err != nil {
		return 0, nil, err
	}
	l.account = account
	return l.finish(RegisterRequest, true)
}

func reject(opcode byte, message string) (byte, []byte, error) {
	return opcode | 0x80, append([]byte{1, 0, 0, 0}, message+"\x00"...), nil
}

func (l *Login) finish(opcode byte, accepted bool) (byte, []byte, error) {
	l.accepted = accepted
	if !accepted {
		return reject(opcode, "Check the account name and password.")
	}
	body := append(make([]byte, 4), l.account.Player.Name...)
	body = append(body, 0)
	return opcode | 0x80, binary.LittleEndian.AppendUint64(body, l.account.Player.ID), nil
}
