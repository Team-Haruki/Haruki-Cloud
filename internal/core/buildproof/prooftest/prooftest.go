// Package prooftest has a proof module for tests. It is no secret: its proofs
// are a checksum.
package prooftest

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// The first byte of a proof says what the module does with it.
const (
	Good     = 0xA0 // passes when the second byte is the checksum
	Tampered = 0xA2
	Flagged  = 0xA5 // returns Signals as ABI 2 does
	Unsigned = 0xA6 // returns signals that are 0, which has no meaning
	Seven    = 0xA7 // returns a value without a meaning
	Trap     = 0xAE
	Endless  = 0xAF
)

// Signals is what the client reports in a Flagged proof.
const Signals = 5

// Proof returns a proof for message that starts with kind.
func Proof(kind byte, message []byte) []byte {
	proof := make([]byte, 32)
	proof[0] = kind
	for _, b := range message {
		proof[1] += b
	}
	return proof
}

// Module returns the code of the module. abi is what its hp_abi returns.
func Module(abi byte) []byte {
	const buffer = 1024
	leb := []byte{buffer&0x7f | 0x80, buffer >> 7} // the address, in LEB128
	first := func(offset byte) []byte {            // load the byte at msg_len+offset of the buffer
		return join([]byte{0x20, 0, 0x2d, 0}, []byte{leb[0] + offset, leb[1]})
	}
	// when returns result if the first byte of the proof is kind.
	when := func(kind byte, body ...byte) []byte {
		return join(first(0), []byte{0x41, kind | 0x80, 0x01, 0x46, 0x04, 0x40}, body, []byte{0x0b})
	}
	verify := join(
		[]byte{1, 2, 0x7f}, // locals: 2 = index, 3 = sum
		when(Tampered, 0x41, 2, 0x0f),
		when(Flagged, 0x41, 0x80|Signals, 0x02, 0x0f), // 0x100 + Signals
		when(Unsigned, 0x41, 0x80, 0x02, 0x0f),        // 0x100
		when(Seven, 0x41, 7, 0x0f),
		when(Trap, 0x00),
		when(Endless, 0x03, 0x40, 0x0c, 0, 0x0b),
		// if the first byte is Good: sum the message, compare with the second byte
		when(Good, join(
			[]byte{0x03, 0x40},
			[]byte{0x20, 3, 0x20, 2, 0x2d, 0}, leb, []byte{0x6a, 0x21, 3}, // sum += buffer[index]
			[]byte{0x20, 2, 0x41, 1, 0x6a, 0x22, 2, 0x20, 0, 0x49, 0x0d, 0, 0x0b}, // while ++index < msg_len
			[]byte{0x20, 3, 0x41, 0xff, 0x01, 0x71}, first(1), []byte{0x46, 0x04, 0x40, 0x41, 0, 0x0f, 0x0b},
		)...),
		[]byte{0x41, 1, 0x0b}, // return 1
	)
	exports := join([]byte{4},
		text("memory"), []byte{2, 0}, text("hp_abi"), []byte{0, 0}, text("hp_buffer"), []byte{0, 1}, text("hp_verify"), []byte{0, 2})
	code := join([]byte{3},
		sized([]byte{0, 0x41, abi, 0x0b}), sized(join([]byte{0, 0x41}, leb, []byte{0x0b})), sized(verify))
	return join([]byte{0, 'a', 's', 'm', 1, 0, 0, 0},
		section(1, []byte{2, 0x60, 0, 1, 0x7f, 0x60, 2, 0x7f, 0x7f, 1, 0x7f}), // types
		section(3, []byte{3, 0, 0, 1}), section(5, []byte{1, 0, 1}), section(7, exports), section(10, code))
}

// Install writes code to dir under its hash, which it returns.
func Install(t testing.TB, dir string, code []byte) string {
	t.Helper()
	sum := sha256.Sum256(code)
	name := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(dir, name+".wasm"), code, 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func join(parts ...[]byte) (all []byte) {
	for _, part := range parts {
		all = append(all, part...)
	}
	return all
}

// sized puts the length, in LEB128, before body.
func sized(body []byte) []byte {
	var length []byte
	for n := len(body); ; n >>= 7 {
		if n < 0x80 {
			return join(length, []byte{byte(n)}, body)
		}
		length = append(length, byte(n)|0x80)
	}
}

func text(s string) []byte { return sized([]byte(s)) }

func section(id byte, body []byte) []byte { return join([]byte{id}, sized(body)) }
