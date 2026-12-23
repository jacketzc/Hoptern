package archive

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rsa"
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
	key, err := ssh.ParseRawPrivateKey(raw)
	var signer ssh.Signer
	if err == nil {
		signer, err = ssh.NewSignerFromKey(key)
	}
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
		if len(k.Private) < 8 || len(k.Private)%8 != 0 || !bytes.Equal(k.Public, signer.PublicKey().Marshal()) {
			return false
		}
		if signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
			return true
		}
		// The OpenSSH parser copies the Ed25519 public suffix verbatim.
		// Derive it from the seed and check the separate public field
		// following the two check words in the private record as well.
		ed, ok := key.(*ed25519.PrivateKey)
		if !ok || len(*ed) != ed25519.PrivateKeySize {
			return false
		}
		derived := ed25519.NewKeyFromSeed((*ed)[:ed25519.SeedSize])
		defer clear(derived)
		return derived.Equal(*ed) && bytes.HasPrefix(k.Private[8:], k.Public)
	}
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) || missing.PublicKey == nil || !bytes.Equal(k.Public, missing.PublicKey.Marshal()) {
		return false
	}
	var opts struct {
		Salt   []byte
		Rounds uint32
	}
	return (k.Cipher == "aes256-ctr" || k.Cipher == "aes256-cbc") && len(k.Private)%16 == 0 &&
		fitsPrivateRecord(missing.PublicKey, len(k.Private)) &&
		k.KDF == "bcrypt" && ssh.Unmarshal(k.Options, &opts) == nil && len(opts.Salt) > 0 &&
		opts.Rounds > 0 && opts.Rounds <= 2048
}

// A protected record must fit both check words, the public fields, the
// private fields and at least the length prefix of an empty comment.
func fitsPrivateRecord(pub ssh.PublicKey, size int) bool {
	remaining := size - 8 - len(pub.Marshal()) - 4
	switch pub.Type() {
	case ssh.KeyAlgoED25519:
		return remaining >= 4+ed25519.PrivateKeySize
	case ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
		return remaining >= 4+1 // nonzero scalar mpint
	case ssh.KeyAlgoRSA:
		// Four mpint lengths, at least one byte each for d and iqmp,
		// and two prime factors whose combined size must fit n.
		p, ok := pub.(ssh.CryptoPublicKey)
		if !ok {
			return false
		}
		key, ok := p.CryptoPublicKey().(*rsa.PublicKey)
		return ok && remaining >= 4*4+2+key.Size()
	default:
		return false
	}
}
