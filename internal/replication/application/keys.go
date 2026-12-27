package application

import (
	"errors"
	"fmt"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// CheckPlaintext は、確かめ用の中身の平文です（合言葉が正しいかを確かめるため）。
const CheckPlaintext = "tomonari-check-v1"

// ErrWrongPassphrase は、合言葉が違うことを表します（AC-0005-05）。
var ErrWrongPassphrase = errors.New("合言葉が違います。最初の PC で入れた合言葉を入れてください")

// ErrBrokenVault は、塩と確かめ用の中身の片方だけがあることを表します。
var ErrBrokenVault = errors.New("保管庫に塩と確かめ用の中身の片方しかありません。保管庫が壊れているので、中身を確かめてください")

// KeyService は、合言葉から鍵を作り、確かめ、この PC に保管します（VaultKey）。
type KeyService struct {
	Vault   domain.Vault
	Notices domain.Notices
	Factory domain.CipherFactory
	Store   domain.KeyStore
	// KeepTopic なら、合言葉を確かめた後に、トピックと知らせの設定を足しません（加わったときに作ってあるため）。
	KeepTopic bool
}

// Setup は、合言葉を受け取り、保管庫が空なら初期化し、そうでなければ確かめます（INV-0109〜0111）。
// 合言葉と鍵は保管庫に置きません。確かめられなければ、保管庫に何も書きません。
func (k *KeyService) Setup(pass domain.Passphrase) (domain.Cipher, error) {
	salt, serr := k.Vault.Get(SaltKey)
	check, cerr := k.Vault.Get(CheckKey)
	saltMissing := errors.Is(serr, domain.ErrNotFound)
	checkMissing := errors.Is(cerr, domain.ErrNotFound)
	if serr != nil && !saltMissing {
		return nil, serr
	}
	if cerr != nil && !checkMissing {
		return nil, cerr
	}
	switch {
	case saltMissing && checkMissing:
		// 最初の PC：塩と確かめ用の中身を置く。
		s, err := k.Factory.NewSalt()
		if err != nil {
			return nil, err
		}
		c, key, err := k.Factory.Derive(string(pass), s)
		if err != nil {
			return nil, err
		}
		sealed, err := c.Seal([]byte(CheckPlaintext))
		if err != nil {
			return nil, err
		}
		if _, err := k.Vault.Put(SaltKey, s, domain.PutOptions{IfNoneMatch: true}); err != nil {
			return nil, err
		}
		if _, err := k.Vault.Put(CheckKey, sealed, domain.PutOptions{IfNoneMatch: true}); err != nil {
			return nil, err
		}
		if err := k.Store.Save(key); err != nil {
			return nil, err
		}
		if err := k.ensureShared(); err != nil {
			return nil, err
		}
		return c, nil
	case saltMissing || checkMissing:
		return nil, ErrBrokenVault
	}
	c, key, err := k.Factory.Derive(string(pass), salt.Data)
	if err != nil {
		return nil, err
	}
	plain, err := c.Open(check.Data)
	if err != nil || string(plain) != CheckPlaintext {
		return nil, ErrWrongPassphrase
	}
	if err := k.Store.Save(key); err != nil {
		return nil, err
	}
	if err := k.ensureShared(); err != nil {
		return nil, err
	}
	return c, nil
}

func (k *KeyService) ensureShared() error {
	if k.Notices != nil && !k.KeepTopic {
		if err := k.Notices.EnsureTopicAndBucketNotification(); err != nil {
			return err
		}
	}
	return k.Vault.EnsureExpiryRules(ExpiryRules())
}

// Load は、この PC に保管した鍵を読みます。無ければ domain.ErrNotVerified です（合言葉を聞き直さない。AC-0005-06）。
func (k *KeyService) Load() (domain.Cipher, error) {
	key, err := k.Store.Load()
	if errors.Is(err, domain.ErrNotFound) {
		if err != domain.ErrNotFound { // OS の仕組みが答えない：理由も示す
			return nil, fmt.Errorf("%w：%v", domain.ErrNotVerified, err)
		}
		return nil, domain.ErrNotVerified
	}
	if err != nil {
		return nil, err
	}
	return k.Factory.FromKey(key)
}
