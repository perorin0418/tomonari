package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// FakeProfile は、試験の場の AWS のプロファイルです。認証情報の中身は、接続を作ったときに読みます。
type FakeProfile struct {
	Deny         func(key string) bool // 保管庫のこの名前を読む権限が無い
	OtherAccount bool                  // キューとは別の AWS アカウント
	NoIdentity   bool                  // AWS アカウントの確かめだけが応答しない
	Cred         atomic.Int32          // 認証情報の中身（書き直すと増やす）
	Expired      atomic.Int32          // この番号より前の中身は期限切れ
	Made         atomic.Int32          // このプロファイルでキュー・トピックを作ろうとした回数
	Used         atomic.Int32          // このプロファイルで保管庫へ書いた回数
}

func (p *FakeProfile) keys(k *application.KeyService) *application.KeyService {
	u := profileUse{p, p.Cred.Load()}
	return &application.KeyService{Vault: profileVault{k.Vault, u}, Notices: profileNotices{k.Notices, u}, Factory: k.Factory, Store: k.Store}
}

type profileUse struct {
	p    *FakeProfile
	cred int32
}

func (u profileUse) auth() error {
	if u.cred < u.p.Expired.Load() {
		return fmt.Errorf("%w（%w）：ExpiredToken", domain.ErrOffline, domain.ErrAuth)
	}
	return nil
}

type profileVault struct {
	domain.Vault
	profileUse
}

func (v profileVault) Get(key string) (domain.VaultObject, error) {
	if err := v.auth(); err != nil {
		return domain.VaultObject{}, err
	}
	if v.p.Deny != nil && v.p.Deny(key) {
		return domain.VaultObject{}, errors.New("AccessDenied: s3:GetObject")
	}
	return v.Vault.Get(key)
}

func (v profileVault) Put(key string, b []byte, o domain.PutOptions) (string, error) {
	if err := v.auth(); err != nil {
		return "", err
	}
	v.p.Used.Add(1)
	return v.Vault.Put(key, b, o)
}

type profileNotices struct {
	domain.Notices
	profileUse
}

// WithContext は、ctx が終わると呼び出しをやめる知らせを返します。
func (n profileNotices) WithContext(ctx context.Context) domain.Notices {
	if in, ok := n.Notices.(domain.InterruptibleNotices); ok {
		n.Notices = in.WithContext(ctx)
	}
	return n
}

func (n profileNotices) EnsureTopicAndBucketNotification() error {
	n.p.Made.Add(1)
	return n.Notices.EnsureTopicAndBucketNotification()
}

func (n profileNotices) CreateQueue(name string) (string, error) {
	n.p.Made.Add(1)
	return n.Notices.CreateQueue(name)
}

func (n profileNotices) Receive(q string, wait time.Duration) ([]string, error) {
	if err := n.auth(); err != nil {
		return nil, err
	}
	if n.p.OtherAccount {
		return nil, domain.ErrQueueMissing // 別のアカウントからは、キューが無いように見える
	}
	return n.Notices.Receive(q, wait)
}

func (n profileNotices) SameAccount(q string) (bool, error) {
	if err := n.auth(); err != nil {
		return false, err
	}
	if n.p.NoIdentity {
		return false, errors.New("STS が応答しない")
	}
	if same, err := n.Notices.SameAccount(q); err != nil {
		return same, err
	}
	return !n.p.OtherAccount, nil
}
