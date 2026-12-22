// Package archive handles encrypted Hoptern backups entirely in memory.
package archive

import (
	"bytes"
	"io"
	"unicode/utf8"

	"filippo.io/age"
)

const (
	// Limit is the maximum size of a binary age file, including framing.
	Limit      = 33 << 20
	workFactor = 18
)

// Encode returns a complete age file. A caller may publish it only on success.
func Encode(p Payload, password string) ([]byte, error) {
	if !utf8.ValidString(password) || utf8.RuneCountInString(password) < 12 {
		return nil, errArchive
	}
	plain, err := marshalPayload(p)
	if err != nil {
		return nil, errArchive
	}
	defer clear(plain)
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return nil, errArchive
	}
	recipient.SetWorkFactor(workFactor)
	var out bytes.Buffer
	w, err := age.Encrypt(&out, recipient)
	if err != nil {
		return nil, errArchive
	}
	_, err = w.Write(plain)
	if closeErr := w.Close(); err != nil || closeErr != nil || out.Len() > Limit {
		return nil, errArchive
	}
	return out.Bytes(), nil
}

// Decode never opens paths in the backup. Authentication must finish before
// interpreting even the first record, including when the JSON ends early.
func Decode(raw []byte, password string) (Payload, error) {
	if len(raw) > Limit || password == "" || !utf8.ValidString(password) {
		return Payload{}, errArchive
	}
	// A single scrypt stanza fits comfortably in 1 KiB. Bound the header
	// before age parses any unauthenticated recipient list.
	header := raw[:min(len(raw), 1024)]
	_, footer, ok := bytes.Cut(header, []byte("\n--- "))
	if !bytes.HasPrefix(header, []byte("age-encryption.org/v1\n-> scrypt ")) || !ok || !bytes.ContainsRune(footer, '\n') {
		return Payload{}, errArchive
	}
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return Payload{}, errArchive
	}
	identity.SetMaxWorkFactor(workFactor)
	r, err := age.Decrypt(bytes.NewReader(raw), identity)
	if err != nil {
		return Payload{}, errArchive
	}
	plain, err := io.ReadAll(io.LimitReader(r, plainLimit+1))
	defer clear(plain)
	if err != nil || len(plain) > plainLimit {
		return Payload{}, errArchive
	}
	return unmarshalPayload(plain)
}
