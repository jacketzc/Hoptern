package archive

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

const testPassphrase = "synthetic passphrase"

func testKey(t *testing.T, protected bool) []byte {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if protected {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte(testPassphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(private, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block)
}

func TestReadKey(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "selected")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, protected := range []bool{false, true} {
		raw := bytes.ReplaceAll(testKey(t, protected), []byte("\n"), []byte("\r\n"))
		write(raw)
		got, err := ReadKey(name)
		if err != nil || !bytes.Equal(raw, got) {
			t.Fatal("selected key failed to round trip")
		}
	}
	plain := testKey(t, false)
	badCipher := &pem.Block{Type: "OPENSSH PRIVATE KEY"}
	block, _ := pem.Decode(testKey(t, true))
	badCipher.Bytes = bytes.Replace(block.Bytes, []byte("aes256-ctr"), []byte("aes999-ctr"), 1)
	for _, bad := range [][]byte{
		nil, []byte("unrelated"), make([]byte, keyLimit+1), pem.EncodeToMemory(badCipher),
		append([]byte("unrelated\n"), plain...), append(bytes.Clone(plain), 'x'), bytes.Repeat(plain, 2),
	} {
		write(bad)
		rejectKey(t, name)
	}
	write(plain)
	rejectKey(t, dir)
	rejectKey(t, "selected")
	rejectKey(t, filepath.Join(dir, "missing"))
	rejectKey(t, dir+string(os.PathSeparator)+"."+string(os.PathSeparator)+"selected")
	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "alias")
		if err := os.Symlink(name, link); err != nil {
			t.Skip(err)
		}
		rejectKey(t, link)
	})
	t.Run("linked parent", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, link); err != nil {
			t.Skip(err)
		}
		rejectKey(t, filepath.Join(link, "selected"))
	})
	t.Run("hard link", func(t *testing.T) {
		link := filepath.Join(dir, "second")
		if err := os.Link(name, link); err != nil {
			t.Skip(err)
		}
		rejectKey(t, link)
		rejectKey(t, name)
	})
}

func rejectKey(t *testing.T, path string) {
	t.Helper()
	if b, err := ReadKey(path); err != errKey || b != nil {
		t.Fatal("unsafe key selection accepted or underlying error exposed")
	}
}

func TestOpenSSHConsistency(t *testing.T) {
	const magic = "openssh-key-v1\x00"
	corrupt := func(t *testing.T, raw []byte, mutate func(pub, priv []byte) []byte) {
		t.Helper()
		if !validKey(raw) {
			t.Fatal("valid key rejected")
		}
		block, _ := pem.Decode(raw)
		var k struct {
			Cipher, KDF     string
			Options         []byte
			Count           uint32
			Public, Private []byte
		}
		if err := ssh.Unmarshal(block.Bytes[len(magic):], &k); err != nil {
			t.Fatal(err)
		}
		k.Private = mutate(k.Public, k.Private)
		block.Bytes = append([]byte(magic), ssh.Marshal(k)...)
		bad := pem.EncodeToMemory(block)
		name := filepath.Join(t.TempDir(), "selected")
		if err := os.WriteFile(name, bad, 0600); err != nil {
			t.Fatal(err)
		}
		rejectKey(t, name)
		// Give the damaged bytes a matching ID so only key validation
		// can reject them on both export and import.
		p := testPayload(t, bad)
		if _, err := marshalPayload(p); err == nil {
			t.Fatal("malformed key accepted on export")
		}
		wire, err := json.Marshal(envelope{format, version, p})
		if err != nil {
			t.Fatal(err)
		}
		rejectPayload(t, wire)
	}
	plain := testKey(t, false)
	t.Run("Ed25519 seed", func(t *testing.T) {
		corrupt(t, plain, func(pub, priv []byte) []byte {
			priv[8+len(pub)+4] ^= 1 // check words, public fields, string length
			return priv
		})
	})
	t.Run("Ed25519 inner public", func(t *testing.T) {
		corrupt(t, plain, func(pub, priv []byte) []byte {
			priv[8+len(pub)-1] ^= 1
			return priv
		})
	})
	short := func(n int) func([]byte, []byte) []byte {
		return func(_, priv []byte) []byte { return priv[:n] }
	}
	t.Run("protected Ed25519", func(t *testing.T) {
		corrupt(t, testKey(t, true), short(128))
	})
	for curve, size := range map[elliptic.Curve]int{elliptic.P256(): 112, elliptic.P384(): 144, elliptic.P521(): 176} {
		t.Run("protected "+curve.Params().Name, func(t *testing.T) {
			key, err := ecdsa.GenerateKey(curve, rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(testPassphrase))
			if err != nil {
				t.Fatal(err)
			}
			corrupt(t, pem.EncodeToMemory(block), short(size))
		})
	}
	t.Run("protected RSA", func(t *testing.T) {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(testPassphrase))
		if err != nil {
			t.Fatal(err)
		}
		corrupt(t, pem.EncodeToMemory(block), short(560))
	})
}
