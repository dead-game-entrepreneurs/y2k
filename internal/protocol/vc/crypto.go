// Package vc implements the legacy Visual Concepts control protocol.
package vc

import (
	"encoding/binary"
	"math/bits"

	"golang.org/x/crypto/blowfish"
)

const seedSize = 16

// wrapSeed encrypts two Blowfish blocks, each loaded as two little-endian
// words by the retail client.
func wrapSeed(key []byte, seed [seedSize]byte) ([seedSize]byte, error) {
	block, err := blowfish.NewCipher(key)
	if err != nil {
		return [seedSize]byte{}, err
	}
	for i := 0; i < len(seed); i += 4 {
		binary.BigEndian.PutUint32(seed[i:], binary.LittleEndian.Uint32(seed[i:]))
	}
	for i := 0; i < len(seed); i += blowfish.BlockSize {
		block.Encrypt(seed[i:], seed[i:])
	}
	for i := 0; i < len(seed); i += 4 {
		binary.LittleEndian.PutUint32(seed[i:], binary.BigEndian.Uint32(seed[i:]))
	}
	return seed, nil
}

// passwordKey reproduces the EE client's SHA-1 variant. Callers constrain
// passwords to 15 bytes. Together with the eight-byte salt they fit one block.
func passwordKey(password []byte, salt [8]byte) [20]byte {
	var block [64]byte
	n := copy(block[:], password)
	n += copy(block[n:], salt[:])
	block[n] = 0x80
	binary.LittleEndian.PutUint32(block[60:], uint32(n*8))

	var words [80]uint32
	for i := range 16 {
		words[i] = binary.LittleEndian.Uint32(block[4*i:])
	}
	for i := 16; i < len(words); i++ {
		words[i] = bits.RotateLeft32(words[i-3]^words[i-8]^words[i-14]^words[i-16], 1)
	}
	initial := [...]uint32{0x67452301, 0xefcdab89, 0x98badcfe, 0x10325476, 0xc3d2e1f0}
	a, b, c, d, e := initial[0], initial[1], initial[2], initial[3], initial[4]
	for i, word := range words {
		var f, k uint32
		switch {
		case i < 20:
			f, k = b&c|^b&d, 0x5a827999
		case i < 40:
			f, k = b^c^d, 0x6ed9eba1
		case i < 60:
			f, k = b&c|b&d|c&d, 0x8f1bbcdc
		default:
			f, k = b^c^d, 0xca62c1d6
		}
		a, b, c, d, e = bits.RotateLeft32(a, 5)+f+e+k+word, a, bits.RotateLeft32(b, 30), c, d
	}
	var digest [20]byte
	for i, word := range [...]uint32{a, b, c, d, e} {
		binary.LittleEndian.PutUint32(digest[4*i:], initial[i]+word)
	}
	return digest
}

type stream struct {
	words       [55]uint32
	left, right int
}

func newStream(seed [seedSize]byte) stream {
	state := binary.LittleEndian.Uint32(seed[:])
	mix := binary.LittleEndian.Uint32(seed[8:])
	warmup := binary.LittleEndian.Uint32(seed[12:])
	nextWord := func() uint32 {
		state = state*0x19660d + 0x3c6ef35f
		return state
	}

	var table [32]uint32
	for i := range table {
		table[i] = nextWord()
	}
	indexWord := nextWord()
	s := stream{left: 54, right: 23}
	for i := range s.words {
		index := indexWord >> 27
		first := table[index]
		table[index] = nextWord()
		index = first >> 27
		indexWord = table[index]
		table[index] = nextWord()
		// The retail generator returns only the low word of each sum.
		s.words[i] = indexWord ^ mix
	}
	s.words[table[indexWord>>27]%55] |= 1
	for range warmup%255 + 255 {
		s.next()
	}
	return s
}

func (s *stream) next() byte {
	value := s.words[s.left] + s.words[s.right]
	s.words[s.left] = value
	s.left = (s.left + 54) % 55
	s.right = (s.right + 54) % 55
	return byte(value%255 + 1)
}

func (s *stream) apply(data []byte) {
	for i := range data {
		data[i] ^= s.next()
	}
}
