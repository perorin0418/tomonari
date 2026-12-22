package application

import (
	"errors"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// Settings は、この PC の保管庫の設定です。AWS の認証情報は含みません（AC-0006-04）。
type Settings struct {
	Bucket string
	Region string
}

func (s Settings) id() string { return s.Bucket + "|" + s.Region }

// Opener は、保管庫の設定を PC の中に読み書きし、設定から保管庫の部品を作ります。
type Opener interface {
	Settings() (s Settings, ok bool, err error)
	Save(Settings) error
	Open(Settings) (*KeyService, error)
}

// Connection は、写しを始めるのに要る、保管庫の部品です。
type Connection struct {
	ID      string // どの設定から作ったか
	Vault   domain.Vault
	Notices domain.Notices
	Cipher  domain.Cipher
}

// 保管庫の設定を断る誤り。
var (
	ErrNotSetUp          = errors.New("まだ設定していません。tomonari setup --bucket <バケット> --region <リージョン> を打ってください")
	ErrDaemonRunning     = errors.New("常駐はもう動いています")
	ErrOtherVault        = errors.New("この PC は、いまの保管庫で同期に加わっています。ほかの保管庫につなぎ替えるには、先に参加をやめてください（端末では tomonari leave、画面では「PC」のページ）")
	ErrHalfSettings      = errors.New("--bucket と --region の両方を指定してください")
	ErrEmptyPassphrase   = errors.New("合言葉が空です。ほかの PC でも同じ合言葉を入れるので、覚えられるものにしてください")
	ErrConfirmPassphrase = errors.New("この保管庫を初めて使います。合言葉を打ち間違えると後で困るので、確かめのため、もう一度入れてください")
	ErrPassphraseDiffers = errors.New("2 回の合言葉が違います。もう一度入れてください")
)

// VaultSetup は、保管庫の設定と合言葉の確かめを受け持ちます。端末と画面の両方が使います（REL-0005）。
type VaultSetup struct {
	Engine *Engine
	Opener Opener

	opened *KeyService
	openID string
}

func (s *VaultSetup) open(set Settings) (*KeyService, error) {
	if s.opened != nil && s.openID == set.id() {
		return s.opened, nil
	}
	k, err := s.Opener.Open(set)
	if err != nil {
		return nil, err
	}
	s.opened, s.openID = k, set.id()
	return k, nil
}

// Current は、今の保管庫の設定です。
func (s *VaultSetup) Current() (Settings, bool, error) { return s.Opener.Settings() }

// Setup は、保管庫の設定と合言葉を受け取り、確かめてから設定を残します（REQ-0005・REQ-0006-03）。
// 設定を空にすると、前に残した設定を使います。初めて使う保管庫では、again に同じ合言葉をもう一度入れてもらいます。
// 合言葉は鍵を作ることだけに使い、どこにも残しません（INV-0109・INV-0302）。
func (s *VaultSetup) Setup(set Settings, pass, again domain.Passphrase) error {
	set.Bucket, set.Region = strings.TrimSpace(set.Bucket), strings.TrimSpace(set.Region)
	switch {
	case set == (Settings{}):
		cur, ok, err := s.Opener.Settings()
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotSetUp
		}
		set = cur
	case set.Bucket == "" || set.Region == "":
		return ErrHalfSettings
	}
	if cur, ok, err := s.Opener.Settings(); err == nil && ok && cur.id() != set.id() && s.Engine.Membership().State == domain.Joined {
		return ErrOtherVault
	}
	if strings.TrimSpace(string(pass)) == "" {
		return ErrEmptyPassphrase
	}
	k, err := s.open(set)
	if err != nil {
		return err
	}
	if _, err := k.Vault.Get(CheckKey); errors.Is(err, domain.ErrNotFound) {
		if again == "" {
			return ErrConfirmPassphrase
		}
		if again != pass {
			return ErrPassphraseDiffers
		}
	}
	c, err := k.Setup(pass)
	if err != nil {
		return err
	}
	if err := s.Opener.Save(set); err != nil {
		return err
	}
	s.Engine.use(&Connection{ID: set.id(), Vault: k.Vault, Notices: k.Notices, Cipher: c})
	return nil
}

// Connect は、残してある設定から、写しに要る部品を作ります。設定か合言葉の確かめがまだなら、鍵を持たない部品か nil を返します。
// 今の部品（current）と同じ設定なら、作り直しません。
func (s *VaultSetup) Connect(current string) (*Connection, error) {
	set, ok, err := s.Opener.Settings()
	if err != nil || !ok || set.id() == current {
		return nil, err
	}
	k, err := s.open(set)
	if err != nil {
		return nil, err
	}
	c, err := k.Load()
	if errors.Is(err, domain.ErrNotVerified) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Connection{ID: set.id(), Vault: k.Vault, Notices: k.Notices, Cipher: c}, nil
}

// Attach は、残してある設定と鍵で、写しを使えるようにします。設定か合言葉の確かめがまだなら、何もしません。
func (s *VaultSetup) Attach() error {
	c, err := s.Connect("")
	if err != nil || c == nil {
		return err
	}
	s.Engine.use(c)
	return nil
}

// reconnectInterval は、加わっていない常駐が、保管庫の設定が済んだかを見る間隔です。
const reconnectInterval = 2 * time.Second

// use は、保管庫の部品を差し替えます。
func (e *Engine) use(c *Connection) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Vault, e.Notices, e.Cipher, e.connID = c.Vault, c.Notices, c.Cipher, c.ID
	e.online, e.wrapped, e.callNotices = false, nil, nil
}

// reconnect は、加わっていない間と、加わったことに気づいたときに、保管庫の設定が変わっていれば部品を作り直します
// （画面か別の端末で設定して加わったことを、常駐を起動し直さずに使うため。POL-0108）。
func (e *Engine) reconnect() error {
	if e.Reconnect == nil {
		return nil
	}
	done, err := e.begin()
	if err != nil {
		return err
	}
	joined, id, now := e.st.Membership.State == domain.Joined, e.connID, e.Clock.Now()
	due := joined && !e.connJoined || !joined && now.Sub(e.lastConn) >= reconnectInterval || e.lastConn.IsZero()
	if due {
		e.lastConn = now
	}
	e.connJoined = joined && (e.connJoined || due)
	done()
	if !due {
		return nil
	}
	c, err := e.Reconnect(id)
	if err != nil || c == nil {
		return err
	}
	e.use(c)
	return nil
}

func (e *Engine) receiver() (domain.Notices, string) {
	q := e.QueueRef()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Notices == nil {
		return nil, ""
	}
	return e.Notices, q
}

// Joined は、この PC が同期に加わっているかを、いちばん新しい見回りの様子で返します（入口が、自動アップデートを進めてよいかを決めるために使う。POL-0108）。
func (e *Engine) Joined() bool { return e.member.Load() }
