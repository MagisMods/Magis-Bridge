package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
)

// Only public share IDs use this encoding. Session and transport tokens
// retain their existing format.
func shortShareKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("secure random source unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func validShareKey(s string) bool {
	if len(s) == 48 {
		b, e := hex.DecodeString(s)
		return e == nil && len(b) == 24
	}
	if len(s) != 22 {
		return false
	}
	b, e := base64.RawURLEncoding.Strict().DecodeString(s)
	return e == nil && len(b) == 16
}
