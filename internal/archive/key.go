package archive

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"
)

const keyLimit = 1 << 20

var errKey = errors.New("cannot read or validate selected SSH private key")

// KeyID identifies the original bytes, including their passphrase protection.
func KeyID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ReadKey is for a local path explicitly selected and confirmed by the user.
// Never call it on an imported path. Neither codec operation selects files.
func ReadKey(path string) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errKey
	}
	f, err := openKey(path)
	if err != nil {
		return nil, errKey
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > keyLimit || !singleLink(f, before) {
		return nil, errKey
	}
	raw, err := io.ReadAll(io.LimitReader(f, keyLimit+1))
	if err != nil || int64(len(raw)) != before.Size() || !unchanged(path, before) || !validKey(raw) {
		clear(raw)
		return nil, errKey
	}
	return raw, nil
}

func unchanged(path string, before os.FileInfo) bool {
	f, err := openKey(path)
	if err != nil {
		return false
	}
	defer f.Close()
	after, err := f.Stat()
	return err == nil && singleLink(f, after) && os.SameFile(before, after) &&
		before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

// pem.Decode and ssh.ParsePrivateKey can skip leading text or trailing
// blocks. Only package a single private key with no unrelated data.
func validKey(raw []byte) bool {
	if len(raw) > keyLimit || !bytes.HasPrefix(raw, []byte("-----BEGIN ")) || bytes.Count(raw, []byte("-----BEGIN ")) != 1 {
		return false
	}
	block, rest := pem.Decode(raw)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 || len(block.Headers) != 0 {
		return false
	}
	defer clear(block.Bytes)
	signer, err := ssh.ParsePrivateKey(raw)
	if block.Type != "OPENSSH PRIVATE KEY" {
		return err == nil
	}
	// A missing passphrase alone does not establish that the cipher, KDF
	// or key type is usable. Inspect the public envelope without unlocking it.
	body, ok := bytes.CutPrefix(block.Bytes, []byte("openssh-key-v1\x00"))
	var k struct {
		Cipher, KDF     string
		Options         []byte
		Count           uint32
		Public, Private []byte
	}
	if !ok || ssh.Unmarshal(body, &k) != nil || k.Count != 1 {
		return false
	}
	if err == nil {
		return bytes.Equal(k.Public, signer.PublicKey().Marshal())
	}
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) || missing.PublicKey == nil {
		return false
	}
	switch missing.PublicKey.Type() {
	case ssh.KeyAlgoRSA, ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
	default:
		return false
	}
	var opts struct {
		Salt   []byte
		Rounds uint32
	}
	return (k.Cipher == "aes256-ctr" || k.Cipher == "aes256-cbc") && len(k.Private) >= 64 && len(k.Private)%16 == 0 &&
		k.KDF == "bcrypt" && ssh.Unmarshal(k.Options, &opts) == nil && len(opts.Salt) > 0 &&
		opts.Rounds > 0 && opts.Rounds <= 2048
}
