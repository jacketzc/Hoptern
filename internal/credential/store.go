// Package credential stores explicitly saved passwords and passphrases in
// the operating system credential store. It never falls back to plain text.
package credential

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

var (
	ErrInvalid        = errors.New("invalid credential identity or reference")
	ErrUnavailable    = errors.New("credential store unavailable")
	ErrLocked         = errors.New("credential store locked or interaction required")
	ErrNotFound       = errors.New("saved credential not found")
	ErrMismatch       = errors.New("ambiguous or mismatched credential")
	ErrCleanupPending = errors.New("credential cleanup not yet confirmed")
)

const (
	timeout = 5 * time.Second
	// Carry the distinction across Store instances and persisted retry queues.
	// Only Delete accepts this wrapper. It is never a service attribute.
	pendingPrefix = "pending:"
)

func validHex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func newReference() string {
	var random [32]byte
	rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

// Keep user-supplied text and secrets out of searchable account metadata.
func profileHash(id, binding, ref string) (string, error) {
	if id == "" || !validHex(binding) || !validHex(ref) {
		return "", ErrInvalid
	}
	profile := sha256.Sum256([]byte(id))
	return hex.EncodeToString(profile[:]), nil
}
