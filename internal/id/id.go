// Package id makes herald's public ids: a type prefix and a 26-character
// body in Crockford base32 holding a 48-bit millisecond timestamp and 80
// random bits (the ULID layout). Ids of one type sort by creation time, so
// a list can page with the last id it returned.
package id

import (
	"crypto/rand"
	"encoding/binary"
	"time"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// New returns a fresh id such as "em_01JE6X2M8QF3V9T0B2W5K7N4CD".
func New(prefix string) string { return at(prefix, time.Now()) }

func at(prefix string, t time.Time) string {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], uint64(t.UnixMilli())<<16)
	_, _ = rand.Read(b[6:]) // never fails on supported platforms (crypto/rand panics instead)

	// 26 characters carry 130 bits: shift the 128-bit value right five bits
	// at a time, filling from the end; the top two bits stay zero.
	hi, lo := binary.BigEndian.Uint64(b[:8]), binary.BigEndian.Uint64(b[8:])
	var out [26]byte
	for i := len(out) - 1; i >= 0; i-- {
		out[i] = alphabet[lo&31]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return prefix + "_" + string(out[:])
}
