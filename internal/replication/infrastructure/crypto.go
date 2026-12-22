// Package infrastructure は、写し（replication）の外の部品です。
// 暗号・保管庫（S3）・知らせ（SNS・SQS）・鍵の保管・置き場所のファイル・自動起動を受け持ちます。
package infrastructure

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// Argon2Factory は、合言葉から Argon2id で鍵を作ります（spec/detail/model-replication.md）。
type Argon2Factory struct {
	Time    uint32 // 繰り返しの回数
	Memory  uint32 // KiB
	Threads uint8
}

// DefaultArgon2 は、製品で使う鍵の作り方の強さです。
func DefaultArgon2() Argon2Factory { return Argon2Factory{Time: 3, Memory: 64 * 1024, Threads: 4} }

// NewSalt は 16 バイトの塩を作ります。
func (f Argon2Factory) NewSalt() ([]byte, error) {
	b := make([]byte, 16)
	_, err := rand.Read(b)
	return b, err
}

// Derive は、合言葉と塩から鍵を作ります。
func (f Argon2Factory) Derive(pass string, salt []byte) (domain.Cipher, []byte, error) {
	if pass == "" {
		return nil, nil, errors.New("合言葉が空です")
	}
	key := argon2.IDKey([]byte(pass), salt, f.Time, f.Memory, f.Threads, 32)
	c, err := f.FromKey(key)
	return c, key, err
}

// FromKey は、保管した鍵から暗号の部品を作ります。
func (f Argon2Factory) FromKey(key []byte) (domain.Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("鍵の長さが違います")
	}
	enc := subKey(key, "tomonari-encrypt")
	aead, err := chacha20poly1305.NewX(enc)
	if err != nil {
		return nil, err
	}
	return &xCipher{aead: aead, nameKey: subKey(key, "tomonari-name")}, nil
}

func subKey(key []byte, label string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(label))
	return m.Sum(nil)
}

type aeadLike interface {
	NonceSize() int
	Seal(dst, nonce, plaintext, additionalData []byte) []byte
	Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error)
}

// xCipher は、XChaCha20-Poly1305 で暗号化し、HMAC-SHA256 で保管庫での名前を作ります。
type xCipher struct {
	aead    aeadLike
	nameKey []byte
}

func (c *xCipher) Seal(plain []byte) ([]byte, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return c.aead.Seal(nonce, nonce, plain, nil), nil
}

func (c *xCipher) Open(sealed []byte) ([]byte, error) {
	n := c.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("暗号化した中身が短すぎます")
	}
	return c.aead.Open(nil, sealed[:n], sealed[n:], nil)
}

func (c *xCipher) ObjectName(kind, name string) domain.VaultObjectName {
	m := hmac.New(sha256.New, c.nameKey)
	m.Write([]byte(kind))
	m.Write([]byte{0})
	m.Write([]byte(name))
	return domain.VaultObjectName(hex.EncodeToString(m.Sum(nil)))
}
