package infrastructure

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// KeyringAPI は、OS の資格情報の保管の仕組み（Windows の資格情報マネージャー、Linux の Secret Service）です。
type KeyringAPI interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
}

// SystemKeyring は、go-keyring で OS の仕組みを使います。
type SystemKeyring struct{}

// Get は保管した値を読みます。
func (SystemKeyring) Get(service, user string) (string, error) { return keyring.Get(service, user) }

// Set は値を保管します。
func (SystemKeyring) Set(service, user, secret string) error {
	return keyring.Set(service, user, secret)
}

// KeyStore は、鍵を OS の仕組みに保管し、仕組みが無い（Secret Service が動いていない、
// 資格情報マネージャーを使えない）ときは、利用者だけが読めるファイルに保管します（REQ-0005-04）。
type KeyStore struct {
	Keyring  KeyringAPI // nil なら OS の仕組みを使わない
	Service  string
	User     string
	FilePath string
}

// Load は鍵を読みます。無ければ domain.ErrNotFound です。
func (k KeyStore) Load() ([]byte, error) {
	var ring error // OS の仕組みが答えない理由（鍵が無いことは除く）
	if k.Keyring != nil {
		s, err := k.Keyring.Get(k.Service, k.User)
		if err == nil {
			return base64.StdEncoding.DecodeString(s)
		}
		if !errors.Is(err, keyring.ErrNotFound) {
			ring = err
		}
	}
	b, err := os.ReadFile(k.FilePath)
	if errors.Is(err, fs.ErrNotExist) {
		if ring != nil {
			return nil, fmt.Errorf("%w（OS の資格情報の保管を読めません：%v）", domain.ErrNotFound, ring)
		}
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
}

// Save は鍵を保管します。
func (k KeyStore) Save(key []byte) error {
	enc := base64.StdEncoding.EncodeToString(key)
	if k.Keyring != nil {
		if err := k.Keyring.Set(k.Service, k.User, enc); err == nil {
			_ = os.Remove(k.FilePath) // 前にファイルへ保管した古い鍵を、後で読まないように
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(k.FilePath), 0o700); err != nil {
		return err
	}
	tmp := k.FilePath + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := restrictToOwner(tmp); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := f.WriteString(enc + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, k.FilePath); err != nil {
		return err
	}
	return restrictToOwner(k.FilePath)
}
