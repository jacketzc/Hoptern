package archive

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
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
