package credential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"math/big"

	"github.com/godbus/dbus/v5"
)

// Secret Service encrypted transfer, RFC 2409 group 2. Never negotiate plain.
// Each session lives only for the lifetime of its private bus connection.
const algorithm = "dh-ietf1024-sha256-aes128-cbc-pkcs7"
const primeHex = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
	"29024E088A67CC74020BBEA63B139B22514A08798E3404DD" +
	"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245" +
	"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED" +
	"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE65381" +
	"FFFFFFFFFFFFFFFF"

type session struct {
	path  dbus.ObjectPath
	block cipher.Block
}

// The D-Bus Secret structure has signature (oayays).
type wireSecret struct {
	Session     dbus.ObjectPath
	IV, Value   []byte
	ContentType string
}

func (c *client) openSession() (*session, error) {
	prime, _ := new(big.Int).SetString(primeHex, 16)
	var seed [32]byte
	rand.Read(seed[:])
	private := new(big.Int).SetBytes(seed[:])
	clear(seed[:])
	public := new(big.Int).Exp(big.NewInt(2), private, prime)
	var output dbus.Variant
	var path dbus.ObjectPath
	if err := c.call(root, "org.freedesktop.Secret.Service.OpenSession", algorithm, dbus.MakeVariant(public.Bytes())).Store(&output, &path); err != nil {
		return nil, safeError(c.ctx, err)
	}
	data, ok := output.Value().([]byte)
	if !ok || len(data) > 128 || path == "/" {
		return nil, ErrUnavailable
	}
	peer := new(big.Int).SetBytes(data)
	if peer.Cmp(big.NewInt(2)) < 0 || peer.Cmp(new(big.Int).Sub(prime, big.NewInt(1))) >= 0 {
		return nil, ErrUnavailable
	}
	shared := new(big.Int).Exp(peer, private, prime).FillBytes(make([]byte, 128))
	defer clear(shared)
	key, err := hkdf.Key(sha256.New, shared, nil, "", 16)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrUnavailable
	}
	return &session{path, block}, nil
}

func (s *session) encrypt(secret string) wireSecret {
	iv := make([]byte, aes.BlockSize)
	rand.Read(iv)
	pad := aes.BlockSize - len(secret)%aes.BlockSize
	data := make([]byte, len(secret)+pad)
	copy(data, secret)
	for i := len(secret); i < len(data); i++ {
		data[i] = byte(pad)
	}
	cipher.NewCBCEncrypter(s.block, iv).CryptBlocks(data, data)
	return wireSecret{s.path, iv, data, "text/plain; charset=utf-8"}
}

func (s *session) decrypt(value wireSecret) (string, error) {
	data := value.Value
	if value.Session != s.path || len(value.IV) != aes.BlockSize || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return "", ErrUnavailable
	}
	defer clear(data)
	cipher.NewCBCDecrypter(s.block, value.IV).CryptBlocks(data, data)
	pad := int(data[len(data)-1])
	if pad == 0 || pad > aes.BlockSize {
		return "", ErrUnavailable
	}
	for _, b := range data[len(data)-pad:] {
		if int(b) != pad {
			return "", ErrUnavailable
		}
	}
	return string(data[:len(data)-pad]), nil
}
