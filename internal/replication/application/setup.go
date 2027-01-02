package application

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// Settings は、この PC の保管庫の設定です。AWS の認証情報は含みません（AC-0006-04）。
type Settings struct {
	Bucket  string
	Region  string
	Profile string // AWS のプロファイル名。空なら AWS の標準の探し方（REQ-0006-11）
}

// id は、接続を作り直すかを決める見分けです。
func (s Settings) id() string { return s.vaultID() + "|" + s.Profile }

// vaultID は、どの保管庫かの見分けです。プロファイル名が違っても、同じ保管庫です（REQ-0006-13）。
func (s Settings) vaultID() string { return s.Bucket + "|" + s.Region }

// Opener は、保管庫の設定を PC の中に読み書きし、設定から保管庫の部品を作ります。
type Opener interface {
	Settings() (s Settings, ok bool, err error)
	Save(Settings) error
	Open(Settings) (*KeyService, error)
	// KeysOnly は、AWS の部品を持たない、この PC の鍵を読むだけの部品を作ります（AWS の部品を作れないときのため）。
	KeysOnly(Settings) *KeyService
}

// Connection は、写しを始めるのに要る、保管庫の部品です。
type Connection struct {
	ID      string // どの設定から作ったか
	Vault   domain.Vault
	Notices domain.Notices
	Cipher  domain.Cipher
	Blocked error // 保管庫を使う準備ができない理由（Vault と Notices は、いつもこの誤りを返す）
}

// 保管庫の設定を断る誤り。
var (
	ErrNotSetUp          = errors.New("まだ設定していません。tomonari setup --bucket <バケット> --region <リージョン> を打ってください")
	ErrDaemonRunning     = errors.New("常駐はもう動いています")
	ErrOtherVault        = errors.New("この PC は、いまの保管庫で同期に加わっています。ほかの保管庫につなぎ替えるには、先に参加をやめてください（端末では tomonari leave、画面では「同期している PC」のページ）")
	ErrHalfSettings      = errors.New("--bucket と --region の両方を指定してください")
	ErrEmptyPassphrase   = errors.New("合言葉が空です。ほかの PC でも同じ合言葉を入れるので、覚えられるものにしてください")
	ErrConfirmPassphrase = errors.New("この保管庫を初めて使います。合言葉を打ち間違えると後で困るので、確かめのため、もう一度入れてください")
	ErrPassphraseDiffers = errors.New("2 回の合言葉が違います。もう一度入れてください")
)

// VaultSetup は、保管庫の設定と合言葉の確かめを受け持ちます。端末と画面の両方が使います（REL-0005）。
type VaultSetup struct {
	Engine *Engine
	Opener Opener

	mu     sync.Mutex // 常駐の Connect と、画面の Setup が、同時に部品を作らないため
	opened *KeyService
	openID string
}

// open は、保管庫の部品を作ります。again なら、AWS の設定ファイルを読み直すために、前に作ったものを使いません。
func (s *VaultSetup) open(set Settings, again bool) (*KeyService, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !again && s.opened != nil && s.openID == set.id() {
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

// Fill は、端末の設定で省かれたものを、今の設定で補います（REQ-0006-14）。profile が nil なら、プロファイル名を省いています。
func (s *VaultSetup) Fill(bucket, region string, profile *string) (Settings, error) {
	cur, ok, err := s.Opener.Settings()
	set := Settings{Bucket: strings.TrimSpace(bucket), Region: strings.TrimSpace(region)}
	if set == (Settings{}) {
		if err != nil {
			return Settings{}, err
		}
		if !ok {
			return Settings{}, ErrNotSetUp
		}
		set = Settings{Bucket: cur.Bucket, Region: cur.Region}
	}
	if profile != nil {
		set.Profile = strings.TrimSpace(*profile)
	} else if ok && err == nil {
		set.Profile = cur.Profile
	}
	return set, nil
}

// Setup は、保管庫の設定と合言葉を受け取り、確かめてから設定を残します（REQ-0005・REQ-0006-03）。
// 設定を空にすると、前に残した設定を使います。初めて使う保管庫では、again に同じ合言葉をもう一度入れてもらいます。
// 合言葉は鍵を作ることだけに使い、どこにも残しません（INV-0109・INV-0302）。
func (s *VaultSetup) Setup(set Settings, pass, again domain.Passphrase) error {
	set.Bucket, set.Region = strings.TrimSpace(set.Bucket), strings.TrimSpace(set.Region)
	set.Profile = strings.TrimSpace(set.Profile)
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
	joined := s.Engine.Membership().State == domain.Joined
	cur, ok, curErr := s.Opener.Settings()
	if joined && curErr == nil && ok && cur.vaultID() != set.vaultID() {
		return ErrOtherVault
	}
	if strings.TrimSpace(string(pass)) == "" {
		return ErrEmptyPassphrase
	}
	k, err := s.open(set, true)
	if err != nil {
		return err
	}
	if joined {
		// 名前が同じでも、指定なしなら端末の環境変数しだいで別のアカウントのことがあるので、何か作る前に確かめる。
		// 名前が同じで確かめられないだけなら、合言葉の入れ直しは断らず、トピックを作ることだけを控える。
		changed := curErr != nil || !ok || cur.Profile != set.Profile
		if err := s.usable(k, set.Profile); err != nil {
			if changed || errors.Is(err, ErrOtherAccount) {
				return err
			}
			k.KeepTopic = true
		}
	}
	if joined && curErr != nil { // 前の設定が壊れて比べられない：何か書く前に、中身で確かめる
		if err := s.sameVault(k, pass); err != nil {
			return err
		}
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

// usable は、加わっている PC のプロファイルを変える前に、保管庫を読めることと、この PC のキューと同じ AWS アカウントかを確かめます。
// 何も作らず、確かめられなければ断ります（REQ-0006-15）。
func (s *VaultSetup) usable(k *KeyService, profile string) error {
	const kept = "今の設定のままにします"
	name := profileLabel(profile)
	if _, err := k.Vault.Get(CheckKey); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("%sでは保管庫を読めないので、使えません。%s：%w", name, kept, err)
	}
	q := s.Engine.QueueRef()
	if q == "" {
		return nil
	}
	same, err := k.Notices.SameAccount(q)
	if err != nil {
		return fmt.Errorf("%sの AWS アカウントを確かめられないので、使えません。%s：%w", name, kept, err)
	}
	if !same {
		return fmt.Errorf("%sは、この PC が同期に使っているものとは%wなので、使えません。%s。アカウントごと変えるには、先に参加をやめて、設定してから加え直してください", name, ErrOtherAccount, kept)
	}
	return nil
}

func profileLabel(profile string) string {
	if profile == "" {
		return "プロファイルの指定なし（環境変数か default）"
	}
	return "AWS のプロファイル「" + profile + "」"
}

// sameVault は、k の保管庫が、この PC の加わっている保管庫かを、PC の一覧にある自分の記録（か、外された記録）で確かめます。
func (s *VaultSetup) sameVault(k *KeyService, pass domain.Passphrase) error {
	salt, err := k.Vault.Get(SaltKey)
	if errors.Is(err, domain.ErrNotFound) {
		return ErrOtherVault // まだだれも使っていない保管庫
	}
	if err != nil {
		return err
	}
	check, err := k.Vault.Get(CheckKey)
	if err != nil {
		return err
	}
	c, _, err := k.Factory.Derive(string(pass), salt.Data)
	if err != nil {
		return err
	}
	if plain, err := c.Open(check.Data); err != nil || string(plain) != CheckPlaintext {
		return ErrWrongPassphrase
	}
	m := s.Engine.Membership()
	in := &Engine{Vault: k.Vault, Cipher: c}
	if d, _, err := in.readDevice(in.deviceKey(m.Name)); err == nil && d.DeviceID == m.DeviceID {
		return nil
	} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if _, err := k.Vault.Get(in.removedKey(m.DeviceID)); errors.Is(err, domain.ErrNotFound) {
		return ErrOtherVault
	} else if err != nil {
		return err
	}
	return nil
}

// Connect は、残してある設定から、写しに要る部品を作ります。設定か合言葉の確かめがまだなら、鍵を持たない部品か nil を返します。
// 今の部品（current）と同じ設定なら、作り直しません。
func (s *VaultSetup) Connect(current string) (*Connection, error) {
	set, ok, err := s.Opener.Settings()
	if err != nil {
		return nil, settingsUnread{err}
	}
	if !ok || set.id() == current {
		return nil, nil
	}
	k, err := s.open(set, current == "")
	if err != nil {
		// AWS の部品を作れない：別の認証情報ではつながず、理由を示してやり直す。同じ PC の中は写し続けられるよう、
		// つながらない部品を渡す（REQ-0006-12・REQ-0006-15）。
		c, kerr := s.Opener.KeysOnly(set).Load()
		if kerr != nil {
			return nil, err
		}
		b := newBlocked(err)
		return &Connection{ID: set.id(), Vault: b, Notices: b, Cipher: c, Blocked: b.err}, nil
	}
	c, err := k.Load()
	if errors.Is(err, domain.ErrNotVerified) {
		if err != domain.ErrNotVerified && s.Engine.Joined() {
			return nil, err // 加わっているのに OS の保管が答えない：待てば直ることもあるので、理由を示す
		}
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
	if errors.Is(err, domain.ErrNotVerified) {
		return nil // 鍵が要るコマンドが、使うときに断る
	}
	if err != nil || c == nil {
		return err
	}
	s.Engine.use(c) // 部品を作れなくても、つながらないときと同じに、参加をやめられるようにする
	if c.Blocked != nil {
		return c.Blocked
	}
	return nil
}

// reconnectInterval は、常駐が、保管庫の設定が済んだか・変わったかを見る間隔です。
const reconnectInterval = 2 * time.Second

// use は、保管庫の部品を差し替えます。
func (e *Engine) use(c *Connection) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Vault, e.Notices, e.Cipher, e.connID = c.Vault, c.Notices, c.Cipher, c.ID
	e.online, e.wrapped, e.callNotices = false, nil, nil
	e.connSeq++
	e.otherID = ""
	e.shown.Store(&c.Cipher)
	e.seenVault.Store(&c.Vault)
	e.recv.Store(nil)
	if e.stopPoll != nil {
		e.stopPoll() // 前の接続の長いポーリングを待たずに、新しい接続で受け取り始める（REQ-0006-13）
	}
}

// errStillNotReady は、保管庫を使う部品をまだ作れず、次にやり直すのを待っていることを表します。
var errStillNotReady = errors.New("保管庫を使う準備を、やり直すのを待っています")

// reconnect は、保管庫の設定が変わっていれば部品を作り直します。認証に失敗している間は、設定が同じでも、AWS の設定ファイルを
// 読み直すために作り直します（REQ-0006-13）。加わっているのに部品を作れなければ、間隔を空けてやり直し続けます
// （画面か別の端末で設定して加わったことを、常駐を起動し直さずに使うため。POL-0108）。
func (e *Engine) reconnect() error {
	if e.Reconnect == nil {
		return nil
	}
	done, err := e.begin()
	if err != nil {
		return err
	}
	joined, id, now, queue := e.st.Membership.State == domain.Joined, e.connID, e.Clock.Now(), e.st.Membership.QueueRef
	// 加わったと気づいたときは、同じ保管庫でも、別の端末で合言葉を変えて加え直したかもしれないので、鍵を読み直す。
	turned := joined && !e.connJoined
	ready := e.Vault != nil && e.Cipher != nil
	due := turned || now.Sub(e.lastConn) >= reconnectInterval || e.lastConn.IsZero()
	var why notReady
	// 今の部品でつながらないと分かってから作り直す。受け取りの途中で替えると、遅い回線ではいつまでもつながらない。
	// つながらない部品（プロファイルが見つからない・別のアカウント）を使っている間は、加わっていなくても、いつも作り直しを試みる。
	_, isBlocked := e.Vault.(blocked)
	stale := isBlocked || !e.online && e.failedSeq == e.connSeq && (errors.Is(e.linkErr, domain.ErrAuth) || errors.As(e.linkErr, &why))
	fresh := turned || joined && e.connFailed || !ready || stale
	if due {
		e.lastConn, e.connFailed = now, false
	}
	e.connJoined = joined
	now0 := connected{id: id, ready: ready}
	if ready {
		now0.key = e.Cipher.ObjectName("same", "key")
	}
	failed := e.connFailed
	done()
	if !due {
		if joined && (failed || !ready) {
			return errStillNotReady
		}
		return nil
	}
	if fresh {
		id = ""
	}
	e.mu.Lock()
	wasOther := e.otherID
	e.mu.Unlock()
	held := e.recheck
	e.recheck = nil
	if held != nil && stale && !turned && held.ID == now0.id && e.rechecks < recheckLimit {
		id = now0.id // 設定が変わっていなければ、確かめ終えていない部品を使い続ける
	} else {
		held, e.rechecks = nil, 0
	}
	c, err := e.Reconnect(id)
	if err == nil && c == nil && held != nil {
		c = held
	}
	var unread settingsUnread
	if errors.As(err, &unread) && joined && !fresh {
		return nil // つながって同期している間は、設定を読めないだけでは止めない
	}
	if err == nil && c == nil && joined && fresh {
		err = domain.ErrNotVerified // 鍵を読めない：動いているとは言わず、理由を示してやり直す
	}
	if err != nil {
		e.mu.Lock()
		e.connFailed = joined
		e.mu.Unlock()
		return err
	}
	if c == nil || now0.same(c) && !stale && c.Blocked == nil {
		return nil
	}
	known, checkErr, original := false, error(nil), *c
	if joined {
		known, checkErr = c.checkNew(queue, wasOther == c.ID)
	}
	if checkErr != nil && wasOther == c.ID && !errors.Is(checkErr, domain.ErrAuth) {
		e.recheck = &original
		e.rechecks++
	}
	e.use(c)
	e.mu.Lock()
	defer e.mu.Unlock()
	if known {
		e.acctKnown, e.acctSeq = true, e.connSeq
	} else if checkErr != nil {
		e.acctTry, e.acctTrySeq = e.Clock.Now(), e.connSeq
	}
	if c.Blocked != nil {
		if errors.Is(c.Blocked, ErrOtherAccount) {
			e.otherID = c.ID
		}
		e.wentOffline(c.Blocked)
	}
	return nil
}

// connected は、いま使っている部品の見分けです。
type connected struct {
	id    string
	key   domain.VaultObjectName // 鍵から作る名前。鍵が同じかを見る
	ready bool
}

func (n connected) same(c *Connection) bool {
	return n.ready && c.ID == n.id && c.Cipher != nil && c.Cipher.ObjectName("same", "key") == n.key
}

// receiverParts は、受け取りの部品・キュー・どの接続のものかです。
type receiverParts struct {
	notices domain.Notices
	queue   string
	seq     uint64
}

// receiver は、知らせを受け取る部品・キュー・どの接続のものかを返します。長い送りの間は、前に返したものを返します。
func (e *Engine) receiver() (domain.Notices, string, uint64) {
	if !e.tryLock() {
		if p := e.recv.Load(); p != nil {
			return p.notices, p.queue, p.seq
		}
		e.mu.Lock()
	}
	defer e.mu.Unlock()
	q := e.queueRef()
	if e.Notices == nil {
		e.recv.Store(nil)
		return nil, "", 0
	}
	e.recv.Store(&receiverParts{e.Notices, q, e.connSeq})
	return e.Notices, q, e.connSeq
}

// Joined は、この PC が同期に加わっているかを、いちばん新しい見回りの様子で返します（入口が、自動アップデートを進めてよいかを決めるために使う。POL-0108）。
func (e *Engine) Joined() bool { return e.member.Load() }
