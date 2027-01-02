package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// 見回りと突き合わせの間隔（POL-0103）。
const (
	LocalPollInterval = 2 * time.Second
	StableAfter       = 1 * time.Second
	// QueueRetryInterval は、キューと購読の作り直しをやり直す間隔です。
	QueueRetryInterval = 10 * time.Second
	FullInterval       = 24 * time.Hour
	ExpiryInterval     = time.Hour
	ExpireTagKey       = "tomonari-expire"
)

// 保管庫での名前の接頭辞。
const (
	SaltKey      = "tomonari/salt"
	CheckKey     = "tomonari/check"
	prefixConfig = "f/"
	prefixEntry  = "e/"
	prefixBackup = "b/"
	prefixDevice = "d/"
	prefixRemove = "r/"
	prefixLeft   = "l/"
	prefixShared = "h/" // 配ったことのある印（INV-0129）
	prefixNote   = "n/" // 負けた知らせ（INV-0132）
	// ここから下は、フォルダーの項目です。前の版の tomonari は触れません。
	prefixMember       = "m/" // 中のファイルの版か消した印
	prefixMemberBackup = "k/" // 中のファイルの消す前の版・上書きされた版
	prefixMemberShared = "s/" // 中のファイルの配ったことのある印
	prefixExclude      = "x/" // 除外の記載
	prefixFirst        = "i/" // 最初の分の印
)

// Engine は、1 台の PC の写しです。
type Engine struct {
	Vault   domain.Vault
	Notices domain.Notices
	Cipher  domain.Cipher
	FS      domain.LocalFS
	Clock   domain.Clock
	Store   StateStore
	Events  domain.Events
	// Items は、同期の一覧に記載を読み直させ、共有されている項目を SyncItem として受け取ります（REL-0001）。
	Items func() ([]domain.SyncItem, error)
	// BadEntries は、項目の記載の形の誤りがあるかです（無ければ、誤った項目があるかだけを見る。POL-0106）。
	BadEntries func() bool
	// Screen は、画面のある PC かです（通知で、端末のコマンドの代わりに画面を案内する）。
	Screen bool
	// OnHealth は、同期の様子の印のどれかが変わったことを受けます。ロックを放してから呼びます（REL-0005）。
	OnHealth func(domain.SyncHealthChanged)
	// Reconnect は、残してある保管庫の設定から部品を作り直します（無ければ、組み立てで渡した部品を使い続ける。VaultSetup.Connect）。
	Reconnect func(current string) (*Connection, error)
	// EntryDir は、項目の記載のファイルを置くフォルダーです。
	EntryDir string
	// ExcludeDir は、除外の記載のフォルダーです。項目の記載のファイル名のフォルダーの下に、指定ごとのファイルがあります。
	ExcludeDir string
	// Autostart は、常駐の自動起動の登録です（無ければ使わない）。
	Autostart domain.Autostart
	// DaemonRunning は、この PC の常駐がもう動いているかです。動いていれば、join は自動起動の登録だけをします（INV-0131）。
	DaemonRunning func() bool

	// OnWarn は、見回りを止めずに知らせる誤り（置き場所に書けないなど）を受けます（無ければ捨てる）。
	OnWarn func(error)
	// Lock は、常駐とコマンドが同時に状態を書き換えないための、PC の中のロックです（無ければ使わない）。
	Lock func() (unlock func(), err error)
	// WorkLock は、中のファイルの送り受けの間だけ取る、別のプロセスとのロックです（nil なら取らない）。止めた・やめたと返す前に、
	// 別のプロセスの進んでいる送り受けが済んだかを、これで確かめます（POL-0155）。
	WorkLock func() (unlock func(), err error)
	// SendWait は、参加をやめる前に、中のファイルの送り待ちを送る長さの上限です（0 なら 20 秒）。
	SendWait time.Duration
	// OnMark は、求める版の印のイベントを受けます（REL-0006）。ロックを放してから呼ぶので、中から RequestHold・RequestRelease を呼べます。
	OnMark func(domain.RequiredVersionChanged)
	// HoldForUpdate は、動き出した・つながり直した・加わったときに停止して始めるかです（POL-0142）。
	// 停止を解くのは OnMark を受ける側なので、組み立てで必ず両方を渡します（加えるコマンドは、常駐が解くので OnMark を持たない）。
	HoldForUpdate bool
	// Every は、やり取りの見張りの間隔を刻みます（試験で差し替える。無ければ本物の時計）。
	Every func(time.Duration) (tick <-chan time.Time, stop func())
	// Mono は、PC の時計を合わせ直しても進み方の変わらない時計です（POL-0161 の 1 分。無ければ Clock の単調な読み）。
	Mono domain.Clock
	// StatTimeout は、置き場所の見え方を待つ長さです（無ければ StatLimit。INV-0150）。
	StatTimeout time.Duration
	// LinkReport は、常駐がつながりの様子の変化を、見回りの終わりを待たずに残す場所です（無ければ残さない）。
	LinkReport LinkStore

	linkMu    sync.Mutex
	linkSaved *Link                         // いちばん新しく残した様子
	recv      atomic.Pointer[receiverParts] // 受け取りの部品が、状態のロックを取れないときに使う控え
	verified  atomic.Uint64                 // 同じ AWS アカウントだと確かめた部品（connSeq+1。0 は無し）
	shown     atomic.Pointer[domain.Cipher] // 読み取りの口が、状態のロックを取らずに読む鍵
	seenVault atomic.Pointer[domain.Vault]  // 同じく、保管庫の部品

	mu               sync.Mutex // 常駐の中で、受け取りの部品と見回りが同時に状態を触らないため
	st               *State
	online           bool
	lastFullTry      time.Time
	lastRemovedCheck time.Time
	entryFiles       map[domain.ItemName]string // 項目の名前 → 記載のファイル名
	folders          []domain.SyncItem          // いちばん新しく受け取った、フォルダーの項目
	joining          bool                       // 加え直すときは、残したやめたことの書き込みを送らずに捨てる（INV-0124）
	lastLocalPoll    time.Time
	removedCheck     bool   // この見回りで、外された記録をもう確かめた
	seenHold         uint64 // 最後に印を見たときの停止の番号
	started          bool   // 動き出したときの停止に、もう入った
	needFull         bool   // 停止を解いた後の突き合わせがまだ
	needQueue        bool   // 無くなったキューの作り直しがまだ
	lastQueueTry     time.Time
	unread           map[string]bool         // この PC のファイルを読めずに飛ばした。次に読めたときは、知らせが無くても保管庫と比べる
	again            bool                    // 書きかけかもしれないファイルがあった。2 秒を待たずに、次の見回りでもう一度見る
	asked            map[string]string       // 保管庫と比べた後の、手元の様子（変わるまで、知らせが無ければ比べ直さない）
	wrote            bool                    // 置き場所に書いた
	stats            map[string]*statCall    // 返っていない、置き場所の見え方の問い合わせ（INV-0150）
	absent           map[string]time.Time    // 置き場所でファイルが無いと最初に見えた時刻（単調な時計。INV-0150 の 2 秒）
	uncopy           map[string]*uncopyState // 写せない置き場所（POL-0161）
	cleaned          bool                    // 動き出したときの、写し直しの書きかけの片付けを済ませた
	seen             map[string]time.Time    // 除外の記載のファイルがあると確かめた時刻（書き出しは 10 秒に 1 回まで。INV-0126）
	lastSeenSave     time.Time
	markTry          map[string]time.Time // 配ったことのある印を置こうとした時刻
	linkTried        bool                 // 一度は保管庫とやり取りを試みた
	linkErr          error                // つながらなかった、いちばん新しい誤り
	lastHealth       *domain.SyncHealth
	member           atomic.Bool // 加わっているか（ロックを取らずに読む）
	connID           string      // 今の部品を作った、保管庫の設定
	connSeq          uint64      // 部品を差し替えた回数（前の部品で受け取った結果を見分ける）
	failedSeq        uint64      // つながらなかったと分かった部品（分かるまでは、認証の失敗を理由に作り直さない）
	stopPoll         func()      // 受け取りを待つのをやめさせる
	acctKnown        bool        // acctSeq の部品は、キューと同じ AWS アカウントだと確かめた
	acctSeq          uint64
	acctTry          time.Time // アカウントを確かめられなかった時刻と、そのときの部品
	acctTrySeq       uint64
	otherID          string      // 別の AWS アカウントだと分かった、保管庫の設定
	recheck          *Connection // その設定で、まだ確かめ終えていない部品と、確かめ直した回数
	rechecks         int
	connJoined       bool // 加わった後に、設定を確かめ終えた
	lastConn         time.Time
	markAgain        bool // 印が同じでも、次の見回りでもう一度イベントを出す
	noticeEnsured    bool // 印の場所の変更の知らせを、この常駐で確かめた
	markPending      domain.MarkReason
	lastMarkRead     time.Time
	markRetryAt      time.Time
	markFailSince    time.Time           // 続いている読み出しの誤りの、はじめの読み取りを始めた時刻
	lastMarkOK       time.Time           // 最後に印を読み出せた時刻
	markFound        *domain.VersionMark // 見張りが見つけて、まだイベントを出していない、変わった印
	ending           context.Context     // 常駐の終わりの合図（常駐が動いている間だけ）
	connFailed       bool                // 加わっているのに、保管庫の部品を作れなかった
	chasing          bool                // 誤りの後の拾い直しを続けている（突き合わせが最後まで済むまで）
	retrying         bool                // この回の突き合わせは、誤りの後の拾い直し（重い片付けは間引く）
	lastChores       time.Time           // 突き合わせの後の片付けを最後にした時刻
	missed           bool                // この回に、比べられなかった項目がある
	noticeErr        error               // 知らせだけを受け取れない理由（権限など）
	noticeSince      time.Time           // それが始まった時刻
	lastLeaveTry     time.Time           // やめたことを保管庫に書こうとした時刻
	watching         *markGuard          // 保管庫とのやり取りの見張り
	wrapped          domain.Vault        // 打ち切れるものに替えている間の、元の保管庫
	callNotices      domain.Notices      // 替えている間の、打ち切れる知らせ

	fruns       map[domain.ItemName]*folderRun // フォルダーの項目ごとの、常駐の間だけ覚えること
	waitEntries map[domain.ItemName]bool       // 除外を読み終えていないので、比べるのを待つ記載のファイル名（POL-0148）
	owedEntries map[domain.ItemName]bool       // 待った後に、保管庫と比べる記載
	heldEntries map[domain.ItemName]bool       // 除外の記載がまだ届いていないので、送らない記載のファイル名（POL-0148）
	working     atomic.Bool                    // 中のファイルの送り受けをしている
	cutWork     context.CancelFunc             // それを打ち切る
}

// ErrNotJoined は、この PC が同期に加わっていないことを表します（参加をやめた PC は保管庫へ書かない）。
var ErrNotJoined = errors.New("この PC は同期に加わっていません。tomonari join で加えてください")

// ErrPending は、置き場所の選び待ちなので戻せないことを表します。
var ErrPending = errors.New("手元と共有の中身のどちらを使うかを、先に選んでください（選び待ち）。tomonari pending で見られます")

// ErrItemRemoved は、一覧から外されていることを表します。
var ErrItemRemoved = errors.New("一覧から外されています")

// ErrExpired は、戻せる期限を過ぎたことを表します。
var ErrExpired = errors.New("30 日の期限を過ぎたので戻せません")

// ErrNoBackup は、戻せる版が無いことを表します。
var ErrNoBackup = errors.New("戻せる版がありません")

// Load は、PC の中の状態を読みます。
func (e *Engine) Load() error {
	st, err := e.Store.Load()
	if err != nil {
		return err
	}
	st.fill()
	e.st = st
	return nil
}

func (e *Engine) save() error { return e.Store.Save(e.st) }

// ChangeAware は、ほかのプロセス（常駐かコマンド）が状態を書き換えたかを知らせる StateStore です。
type ChangeAware interface{ Changed() bool }

// begin は、ロックを取り、ほかのプロセスが状態を書き換えていれば読み直します。done で保存してロックを放します。
// 常駐の中では、見回りと、停止を頼む自動アップデートが別々に動くので、必ずロックを取ります（中から begin を呼ぶ口は呼べない）。
func (e *Engine) begin() (done func(), err error) {
	e.mu.Lock()
	unlock := func() {}
	if e.Lock != nil {
		var u func()
		if u, err = e.Lock(); err != nil {
			e.mu.Unlock()
			return nil, err
		}
		unlock = u
	}
	reload := e.st == nil
	if ca, ok := e.Store.(ChangeAware); ok && ca.Changed() {
		reload = true
	}
	if reload {
		if err := e.Load(); err != nil {
			unlock()
			e.mu.Unlock()
			return nil, err
		}
	}
	e.member.Store(e.st.Membership.State == domain.Joined)
	e.stopWork()
	e.updateSkew()
	if e.st.PendingLeave && e.st.Membership.State != domain.Joined && !e.joining && e.Cipher != nil {
		// やめたことの書き込みが PC の中に残っている：つながっていれば、どのコマンドからでも書く（INV-0122）。
		_ = e.retryPendingLeave()
	}
	return func() {
		e.unguard()
		e.unwrapCalls()
		e.updateSkew()
		e.member.Store(e.st.Membership.State == domain.Joined)
		e.stopWork()
		_ = e.save()
		unlock()
		e.mu.Unlock()
	}, nil
}

// State は今の状態を返します（読み取り用）。
func (e *Engine) State() *State {
	if e.st == nil {
		_ = e.Load()
	}
	return e.st
}

func (e *Engine) events() domain.Events {
	if e.Events == nil {
		return noEvents{}
	}
	return e.Events
}

type noEvents struct{}

func (noEvents) OverwriteNoticeRequested(domain.OverwriteNoticeRequested)         {}
func (noEvents) PendingChoiceNoticeRequested(domain.PendingChoiceNoticeRequested) {}
func (noEvents) FolderNoticeRequested(domain.FolderNoticeRequested)               {}

// updateSkew は、保管庫の返事から計った時計のずれを覚えます（POL-0109）。返事の時刻は秒単位なので、
// 1 秒以内の差では替えません（同じ PC で続けて書いた 2 つの変更の前後が、計り直しで入れ替わらないように）。
func (e *Engine) updateSkew() {
	m, ok := e.realVault().(domain.SkewMeter)
	if !ok || e.st == nil {
		return
	}
	if skew, measured := m.ClockSkew(); measured {
		if d := skew - e.st.Skew; d > time.Second || d < -time.Second {
			e.st.Skew = skew
		}
	}
}

func (e *Engine) realVault() domain.Vault {
	v := e.Vault
	if e.wrapped != nil {
		v = e.wrapped
	}
	return v
}

// now は、この PC の時計のずれを引いた、今の時刻です。
func (e *Engine) now() time.Time { return e.Clock.Now().Add(-e.st.Skew) }

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (e *Engine) objectKey(kind domain.Kind, name domain.ItemName) string {
	switch kind {
	case domain.ItemEntry:
		return prefixEntry + e.objectName("entry", string(name))
	case domain.FolderMember, domain.ExcludeEntry:
		item, _, _ := domain.SplitMember(name)
		prefix := prefixMember
		if kind == domain.ExcludeEntry {
			prefix = prefixExclude
		}
		return e.folderPrefix(prefix, item) + e.objectName(string(kind), string(name))
	}
	return prefixConfig + e.objectName("config", string(name))
}

// objectName は、保管庫での名前を、パスの一部として使える文字にします。
func (e *Engine) objectName(kind, name string) string { return string(e.Cipher.ObjectName(kind, name)) }

// folderPrefix は、フォルダーの項目の分だけを並べる接頭辞です。
func (e *Engine) folderPrefix(prefix string, item domain.ItemName) string {
	return prefix + e.objectName("folder", string(item)) + "/"
}

func (e *Engine) backupPrefix(name domain.ItemName) string {
	if item, _, ok := domain.SplitMember(name); ok {
		return e.folderPrefix(prefixMemberBackup, item) + e.objectName(string(domain.FolderMember), string(name)) + "/"
	}
	return prefixBackup + e.objectName("config", string(name)) + "/"
}

func (e *Engine) sealJSON(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return e.Cipher.Seal(b)
}

func (e *Engine) openJSON(data []byte, v any) error {
	b, err := e.Cipher.Open(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// vaultSide は、保管庫の今の版です。
type vaultSide struct {
	domain.VaultSide
	tag string // 保管庫での版の識別（条件付きの書き込みに使う）
	env envelope
}

func (e *Engine) getVault(kind domain.Kind, name domain.ItemName) (vaultSide, error) {
	obj, err := e.Vault.Get(e.objectKey(kind, name))
	return e.decodeVault(kind, name, obj, err)
}

// decodeVault は、保管庫から読んだ中身を、今の版にします（ErrNotFound なら版が無い）。
func (e *Engine) decodeVault(kind domain.Kind, name domain.ItemName, obj domain.VaultObject, err error) (vaultSide, error) {
	if errors.Is(err, domain.ErrNotFound) {
		return vaultSide{}, nil
	}
	if err != nil {
		return vaultSide{}, err
	}
	var env envelope
	if err := e.openJSON(obj.Data, &env); err != nil {
		return vaultSide{}, fmt.Errorf("%w：%w", errSealed, err)
	}
	if (kind == domain.FolderMember || kind == domain.ExcludeEntry) && (env.Kind != kind || domain.MemberName(env.Name, env.Path) != name) {
		return vaultSide{}, errMisplaced // 名前と中身が合わない（POL-0160-MEMBER-PATH）
	}
	return sideOf(env, obj), nil
}

// errSealed は、保管庫の中身を復号できないことを表します。読み出せなかった（一時的な）誤りとは分けます。
var errSealed = errors.New("保管庫の中身を復号できません")

// errMisplaced は、保管庫の中身が、その名前のものではないことを表します。
var errMisplaced = errors.New("保管庫の中身が、その名前のものではありません")

func sideOf(env envelope, obj domain.VaultObject) vaultSide {
	vs := vaultSide{env: env, tag: obj.Version}
	vs.Known = true
	vs.Version = domain.Version{Exists: env.Exists, Maker: env.Maker, Resent: env.Resent, At: obj.ModTime.Truncate(time.Second).UTC()}
	if env.At != nil {
		vs.At = *env.At
	}
	if env.Exists {
		vs.Hash = hashOf(env.Content)
	}
	return vs
}

// target は、写す 1 つのファイルと、この PC での置き場所です。
type target struct {
	kind domain.Kind
	name domain.ItemName
	locs []string
}

func (e *Engine) entryTarget(file string) target {
	return target{kind: domain.ItemEntry, name: domain.ItemName(file), locs: []string{path.Join(e.EntryDir, file)}}
}

// safeEntryFile は、保管庫から届いた記載のファイル名が、記載のフォルダーの外を指さないかを確かめます。
func safeEntryFile(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00~")
}

func (e *Engine) replica(kind domain.Kind, name domain.ItemName) *domain.ReplicaFile {
	k := replicaKey(kind, name)
	rf := e.st.Replicas[k]
	if rf == nil {
		rf = &domain.ReplicaFile{Name: name, Kind: kind, State: domain.Untracked}
		e.st.Replicas[k] = rf
	}
	return rf
}

// Tick は、見回りを 1 回行います。keys は、SQS で知らされた保管庫の名前です（常駐が渡す）。
// receive が true なら、知らせのキューもここで読みます（試験と、常駐の 1 回分）。
func (e *Engine) Tick(receive bool) error {
	if !receive {
		return e.TickWith(Received{})
	}
	n, q, seq := e.receiver()
	if q == "" {
		return e.TickWith(Received{})
	}
	err := e.TickWith(e.receive(n, q, seq, 0))
	_, werr := e.WorkFolders()
	return errors.Join(err, werr)
}

// Received は、常駐が SQS の長いポーリングで受け取った結果です。
type Received struct {
	Done bool // 受け取りを試みた
	Keys []string
	Err  error
	seq  uint64 // どの部品で受け取ったか（0 なら問わない）
}

// QueueRef は、この PC のキューの識別です（常駐の受け取りの部品が読む）。
func (e *Engine) QueueRef() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.queueRef()
}

// queueRef は QueueRef の中身です（e.mu を持って呼ぶ）。
func (e *Engine) queueRef() string {
	if e.st == nil {
		st, err := e.Store.Load()
		if err != nil {
			return ""
		}
		st.fill()
		if st.Membership.State != domain.Joined {
			return ""
		}
		return st.Membership.QueueRef
	}
	if e.st.Membership.State != domain.Joined {
		return ""
	}
	return e.st.Membership.QueueRef
}

// notReady は、保管庫を使う部品を作れなかったこと（AWS の設定か、保管した鍵を読めないなど）です。
type notReady struct{ error }

func (n notReady) Unwrap() error { return n.error }

// current は、今の部品で受け取った結果だけを返します。前の部品の結果で、新しい部品がつながったとはみなしません。
// 捨てた知らせは、つながり直したときの突き合わせで拾います（REQ-0006-13）。
func (e *Engine) current(r Received) Received {
	e.mu.Lock()
	defer e.mu.Unlock()
	if r.seq != 0 && r.seq != e.connSeq {
		return Received{}
	}
	return r
}

// TickWith は、受け取った知らせを渡して見回りを 1 回行い、同期の様子が変わっていれば知らせます。
func (e *Engine) TickWith(r Received) error {
	r = e.current(r)
	if r.Done {
		e.mu.Lock()
		if r.Err == nil || errors.Is(r.Err, domain.ErrOffline) || errors.Is(r.Err, domain.ErrQueueMissing) {
			e.noticeErr, e.noticeSince = nil, time.Time{}
		} else {
			if e.noticeErr == nil {
				e.noticeSince = e.Clock.Now()
			}
			e.noticeErr = r.Err
		}
		e.mu.Unlock()
	}
	if errors.Is(r.Err, ErrOtherAccount) {
		e.block(r.Err)
	}
	err := e.reconnect()
	r = e.current(r)
	if errors.Is(err, errStillNotReady) {
		e.publishHealth()
		return nil // 理由は、失敗したときに示してある
	}
	broken := err != nil && (e.Vault == nil || e.Joined()) // 加わっているのに部品か鍵を確かめられない：古い鍵で書かない
	if broken {
		e.mu.Lock()
		e.wentOffline(notReady{err})
		e.mu.Unlock()
	}
	if e.Vault != nil && !broken {
		err = errors.Join(err, e.tick(r))
	}
	e.publishHealth()
	return err
}

func (e *Engine) tick(r Received) error {
	if e.HoldForUpdate {
		// 送り待ちを送る前に、停止に入るかと求める版の印を見る。イベントは、ロックを放してから渡す。
		ev, err := e.tickMark(r)
		if ev != nil && e.OnMark != nil {
			e.OnMark(*ev)
			if done, derr := e.begin(); derr == nil {
				e.st.MarkUnsettled = false
				done()
			}
		}
		if err != nil {
			// 印を読めなくても、受け取った知らせは消えているので、同期は続ける（停止していれば tickSync が何もしない）。
			return errors.Join(err, e.tickSync(r))
		}
	}
	return e.tickSync(r)
}

func (e *Engine) tickMark(r Received) (*domain.RequiredVersionChanged, error) {
	done, err := e.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return nil, nil
	}
	var reason domain.MarkReason
	connected := r.Done && !errors.Is(r.Err, domain.ErrOffline) // 権限などで断られたのも、つながってはいる
	switch {
	case !e.started:
		reason = domain.MarkStarted
	case e.st.Gate.Held && e.st.Gate.Number > e.seenHold:
		reason = domain.MarkJoined // 常駐が動いている間に、別のプロセス（join のコマンド）が加えて停止に入った
	case connected && !e.online:
		reason = domain.MarkReconnected
	}
	e.started = true
	if connected {
		if !e.online {
			e.needFull, e.lastFullTry = true, time.Time{}
		}
		e.online = true
	} else if r.Done && errors.Is(r.Err, domain.ErrOffline) {
		e.wentOffline(r.Err)
	}
	if reason != "" && connected {
		// 停止して始めるので、外されたことは、突き合わせを待たずにここで確かめる（INV-0121）。
		e.lastRemovedCheck = time.Time{}
	}
	if e.removedNow() {
		return nil, nil
	}
	ev, err := e.watchMark(reason, markNoticed(r.Keys))
	e.st.MarkUnsettled = ev != nil && e.OnMark != nil
	e.seenHold = e.st.Gate.Number
	return ev, err
}

// removedNow は、30 秒に 1 回、ほかの PC から外されていないかを確かめます。外した PC がキューを消せなくても、
// 停止している間も、外されたことに気づくためです（INV-0121）。
func (e *Engine) removedNow() bool {
	now := e.Clock.Now()
	if !e.online || now.Sub(e.lastRemovedCheck) < RemovedCheckInterval {
		return false
	}
	e.lastRemovedCheck = now
	removed, err := e.checkRemoved()
	return err == nil && removed
}

func (e *Engine) tickSync(r Received) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	e.removedCheck = false
	m := e.st.Membership
	if m.State != domain.Joined {
		e.uncopy, e.absent = nil, nil // 同期をやめている：写し直さず、同期できない場所も出さない（INV-0150・POL-0161）
		if e.st.PendingLeave {
			return e.retryPendingLeave()
		}
		return nil // 加わっていない・やめた PC は、同じ PC の中も写さない（AC-0006-22）
	}
	if e.removedNow() {
		return nil
	}
	if e.st.Gate.Held {
		e.recountExcludes()
		// 入れ替え待ちの停止：届いた知らせは、解いた後の突き合わせで拾う（POL-0141）。
		// キューが無くなっていたら、外されたかだけを確かめ（読むだけ）、作り直しは解いた後に回す。
		if errors.Is(r.Err, domain.ErrQueueMissing) && !e.needQueue {
			if removed, err := e.checkRemoved(); err != nil || removed {
				return err
			}
			e.needQueue = true
		}
		if now := e.Clock.Now(); now.Sub(e.lastLocalPoll) >= LocalPollInterval {
			e.lastLocalPoll = now
			return e.look() // フォルダーの項目は、並べることだけは続ける（POL-0141）
		}
		return nil
	}
	e.guard(true)
	now := e.Clock.Now()
	var keys []string
	var refused error
	full := false
	if r.Done {
		switch {
		case errors.Is(r.Err, domain.ErrOffline):
			e.wentOffline(r.Err)
		case errors.Is(r.Err, domain.ErrQueueMissing):
			if removed, rerr := e.checkRemoved(); rerr != nil || removed {
				return rerr
			}
			e.needQueue = true
		default:
			if !e.online && !e.HoldForUpdate {
				full = true // つながり直した（動き出したときを含む）
				e.online = true
			}
			keys = r.Keys
			if refused = r.Err; refused != nil {
				e.needFull = true // 知らせだけを受け取れない（権限など）：1 分ごとの突き合わせで変更を拾う（POL-0106）
			}
		}
	}
	if (e.needQueue || m.SubRef == "") && (e.online || errors.Is(r.Err, domain.ErrQueueMissing)) {
		if err := e.restoreQueue(now); err != nil {
			return err
		}
	}
	if e.needFull && e.online && now.Sub(e.lastFullTry) >= time.Minute {
		full = true
	}
	if e.online && now.Sub(e.st.LastFull) >= FullInterval && now.Sub(e.lastFullTry) >= time.Minute {
		full = true // 全体の突き合わせが失敗し続けても、1 分に 1 回までにする
	}
	if full {
		e.lastFullTry = now
	}
	localDue := e.again || now.Sub(e.lastLocalPoll) >= LocalPollInterval
	e.again = false
	if localDue {
		e.lastLocalPoll = now
	}
	e.retrying = full && (e.chasing || e.noticeErr != nil)
	err = e.run(keys, full, localDue)
	switch {
	case e.missed || err != nil && !isLocalRead(err):
		e.chasing = true
		e.needFull = true // 途中で終わった：受け取った知らせはキューからもう消えているので、突き合わせで拾い直す
	case full && e.online && e.noticeErr == nil:
		e.needFull, e.chasing = false, false // 読めないファイルは unread に覚えたので、全体の突き合わせは繰り返さない
	}
	return errors.Join(err, refused)
}

// restoreQueue は、無くなったキューと購読を元に戻します。戻せなくても同期は続け、戻るまでは 1 分ごとの突き合わせで変更を拾います。
func (e *Engine) restoreQueue(now time.Time) error {
	e.needFull = true
	if !e.lastQueueTry.IsZero() && now.Sub(e.lastQueueTry) < QueueRetryInterval {
		return nil
	}
	e.lastQueueTry = now
	err := e.recreateQueue()
	if e.interrupted() {
		return err
	}
	if e.st.Membership.SubRef != "" && !e.needQueue {
		e.lastFullTry, e.lastQueueTry = time.Time{}, time.Time{} // 知らせが来なかった間の変更を、すぐに拾う
	}
	if err != nil {
		e.warn(fmt.Errorf("変更の知らせの受け取り口を作り直せません（あとでやり直します。それまでは 1 分ごとに確かめます）：%w", err))
	}
	return nil
}

// FullReconcile は、保管庫の全体と突き合わせます（動き出したとき・つながり直したとき・24 時間ごと）。
func (e *Engine) FullReconcile() error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	if e.st.Membership.State != domain.Joined || e.st.Gate.Held {
		return nil
	}
	e.online = true
	e.removedCheck = false
	err = e.run(nil, true, true)
	e.needFull = e.needFull || e.missed // 比べられなかった項目は、1 分ごとに拾い直す
	return err
}

// run は、見回りを 1 回行います。項目の記載を先にそろえ、残った記載に従って設定ファイルを写します（POL-0101）。
func (e *Engine) run(keys []string, full, localDue bool) error {
	e.missed = false
	if !e.cleaned {
		e.cleaned = true
		e.cleanRestores() // 常駐が止まって残った、写し直しの書きかけを片付ける（INV-0150）
	}
	if full && e.online {
		if removed, err := e.checkRemoved(); err != nil {
			if !errors.Is(err, domain.ErrOffline) {
				return err
			}
			e.wentOffline(err)
			full = false
		} else if removed {
			return nil
		}
	}
	if full && e.online {
		e.st.Broken = nil // 全部を比べ直すので、読めないものは覚え直す
	}
	noticed := map[string]bool{}
	for _, k := range keys {
		noticed[k] = true
	}
	// 1. 手元の設定ファイルの変更を、項目の記載の比べる時刻に映す（INV-0128）。外したことも、ここで先に知る。
	items, err := e.items()
	if err != nil {
		return err
	}
	if items, err = e.healExcludes(items); err != nil {
		return err
	}
	if localDue || full {
		for _, it := range items {
			e.noteChange(it)
		}
	}
	// 2. 項目の記載をそろえる。フォルダーの項目の除外の記載は、それより先にそろえる（POL-0148）。
	var unread error
	if err := e.syncExcludes(noticed, full); err != nil {
		return err
	}
	if localDue || full {
		e.noteFolders()
	}
	badEntries, err := e.syncEntries(noticed, full)
	if err != nil {
		return err
	}
	if e.st.Membership.State != domain.Joined || e.interrupted() {
		return nil
	}
	if items, err = e.items(); err != nil {
		return err
	}
	// 外した項目の設定ファイルの知らせが来たら、外した印がもう外れていないかを、保管庫の記載で確かめ直す
	// （SQS の知らせは順番が入れ替わるので、足し直した記載より先に、足し直した PC が送った版の知らせが届くことがある）。
	if e.online && !full && e.removedNoticed(items, noticed) {
		more, err := e.syncEntries(noticed, true)
		if err != nil {
			return err
		}
		for f, why := range more {
			badEntries[f] = why
		}
		if items, err = e.items(); err != nil {
			return err
		}
	}
	for f, why := range badEntries {
		unread = errors.Join(unread, fmt.Errorf("項目の記載 %s を保管庫と比べられません：%w", f, why))
	}
	// 3. 設定ファイルを写す。
	for _, it := range items {
		name := domain.ItemName(it.Name)
		t := configTarget(it)
		badEntry, online := badEntries[domain.ItemName(e.entryFiles[name])], e.online
		if badEntry != nil {
			e.online = false // 記載を確かめられないうちは、同じ PC の中だけを写す（外された項目を保管庫に戻さないため。INV-0103）
		}
		err := e.handleConfig(t, string(it.State), noticed[e.objectKey(domain.ConfigFile, name)], full, localDue)
		if badEntry != nil {
			e.online = online
		}
		if isLocalRead(err) {
			unread = errors.Join(unread, fmt.Errorf("%s を読めません：%w", name, err))
		} else if errors.Is(err, domain.ErrRemoved) || errors.Is(err, domain.ErrOffline) {
			return err
		} else if err != nil {
			e.missed = true // 保管庫の中身が壊れている・一時的な誤りなど：ほかの項目は写し続ける
			unread = errors.Join(unread, fmt.Errorf("%s を保管庫と比べられません：%w", name, err))
			e.broken(name, err)
		} else if e.online && noticed[e.objectKey(domain.ConfigFile, name)] {
			delete(e.st.Broken, string(name))
		}
		if badEntry != nil {
			e.broken(name, badEntry)
		}
		if e.st.Membership.State != domain.Joined || e.interrupted() {
			return nil // 打ち切った後は、同じ PC の中の写しも続けない（REQ-0007-17）
		}
	}
	if localDue || full || len(noticed) > 0 {
		if err := e.roundFolders(noticed, full); err != nil {
			unread = errors.Join(unread, err)
		}
	}
	if e.online && (full || len(noticed) > 0) {
		if err := e.purgeOtherKind(items, noticed, full); errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err)
		} else if err != nil {
			e.missed = true
			unread = errors.Join(unread, err)
		}
	}
	e.forgetGone(items)
	e.pruneUncopyable(slices.Concat(items, e.folders)) // フォルダーの項目の置き場所も（POL-0161）
	// 除外の記載があると確かめた時刻（INV-0126。ファイルの項目とフォルダーの中のファイルでは使わない）。
	e.saveSeen()
	e.noticePending()
	if !e.online {
		return unread
	}
	if err := e.afterSync(noticed, full); err != nil {
		if errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err)
		} else if !errors.Is(err, domain.ErrRemoved) {
			return err
		}
	}
	return unread
}

// broken は、保管庫の中身を読めなくて比べられない項目を覚えます（様子と、選び待ちを問う口で示すため）。
func (e *Engine) broken(name domain.ItemName, why error) {
	if e.st.Broken == nil {
		e.st.Broken = map[string]string{}
	}
	e.st.Broken[string(name)] = why.Error()
}

// Troubles は、保管庫の中身を読めなくて同期できていない項目を、利用者に見せる文にします。
func (e *Engine) Troubles() []string {
	done, err := e.begin()
	if err != nil {
		return nil
	}
	defer done()
	return e.troubles()
}

func (e *Engine) troubles() []string {
	if e.st.Membership.State != domain.Joined {
		return nil
	}
	var out []string
	for n, why := range e.st.Broken {
		out = append(out, n+" を保管庫の中身と比べられないので、同期できていません（ほかの項目は続けています）："+why)
	}
	sort.Strings(out)
	return out
}

// afterSync は、残した中身と負けた知らせを送り直し、自分あての負けた知らせを読み、期限切れを片付けます。
func (e *Engine) afterSync(noticed map[string]bool, full bool) error {
	if err := e.resendQueues(); err != nil {
		return err
	}
	if err := e.readNotes(noticed, full); err != nil {
		return err
	}
	if full {
		return e.fullHousekeeping()
	}
	if e.Clock.Now().Sub(e.st.LastExpiry) >= ExpiryInterval {
		return e.expireOld()
	}
	return nil
}

func configTarget(it domain.SyncItem) target {
	t := target{kind: domain.ConfigFile, name: domain.ItemName(it.Name)}
	for _, l := range it.Locations {
		if slices.Contains(it.KindMismatched, l) {
			continue // 種類が合わない置き場所には写さない（INV-0011）
		}
		t.locs = append(t.locs, string(l))
	}
	return t
}

func (e *Engine) removedNoticed(items []domain.SyncItem, noticed map[string]bool) bool {
	for _, it := range items {
		if string(it.State) == "removed" && noticed[e.objectKey(domain.ConfigFile, domain.ItemName(it.Name))] {
			return true
		}
	}
	return false
}

// syncEntries は、項目の記載を写します。数が少なく、設定ファイルより先に送る必要があるので、毎回見ます。
// 保管庫の中身を読めない記載は飛ばして返します（1 つの誤りで、ほかの項目を止めないため）。
func (e *Engine) syncEntries(noticed map[string]bool, full bool) (map[domain.ItemName]error, error) {
	bad := map[domain.ItemName]error{}
	files := map[string]bool{}
	local, err := e.FS.List(e.EntryDir)
	if err != nil {
		return bad, err
	}
	for _, f := range local {
		if safeEntryFile(f) {
			files[f] = true
		}
	}
	for _, rf := range e.st.Replicas {
		if rf.Kind == domain.ItemEntry {
			files[string(rf.Name)] = true
		}
	}
	for k, l := range e.st.Legacy {
		if f, ok := strings.CutPrefix(k, string(domain.ItemEntry)+"|"); ok && l.Base != nil {
			files[f] = true
		}
	}
	vaultFiles := map[string]bool{}
	if e.online {
		var keys []string
		if full {
			all, err := e.Vault.List(prefixEntry)
			if err != nil && !errors.Is(err, domain.ErrOffline) {
				return bad, err
			}
			keys = all
		} else {
			for k := range noticed {
				if strings.HasPrefix(k, prefixEntry) {
					keys = append(keys, k)
				}
			}
		}
		known := map[string]string{}
		for f := range files {
			known[e.objectKey(domain.ItemEntry, domain.ItemName(f))] = f
		}
		for _, k := range keys {
			if f, ok := known[k]; ok {
				vaultFiles[f] = true
				continue
			}
			obj, err := e.Vault.Get(k)
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			if errors.Is(err, domain.ErrOffline) {
				e.wentOffline(err)
				break
			}
			if errors.Is(err, domain.ErrRemoved) {
				return bad, err
			}
			if err != nil {
				e.missed = true // この PC がまだ知らない記載：名前は分からないが、ほかの項目は続ける
				bad["（この PC に届いていないもの）"] = err
				continue
			}
			var env envelope
			if err := e.openJSON(obj.Data, &env); err != nil || env.Kind != domain.ItemEntry || !safeEntryFile(string(env.Name)) {
				continue
			}
			vaultFiles[string(env.Name)] = true
		}
	}
	names := make([]string, 0, len(files)+len(vaultFiles))
	for f := range files {
		names = append(names, f)
	}
	for f := range vaultFiles {
		if !files[f] {
			names = append(names, f)
		}
	}
	sort.Strings(names)
	for _, f := range names {
		name := domain.ItemName(f)
		need := vaultFiles[f] || full
		if e.online && e.waitEntries[name] {
			if need {
				e.owedEntries[name] = true
			}
			continue
		}
		if e.online && e.owedEntries[name] {
			need = true
			delete(e.owedEntries, name)
		}
		switch err := e.reconcile(e.entryTarget(f), need); {
		case err == nil || isLocalRead(err): // 読めない記載は、同期の一覧が利用者に知らせる
		case errors.Is(err, domain.ErrRemoved) || errors.Is(err, domain.ErrOffline):
			return bad, err
		default:
			e.missed = true
			bad[domain.ItemName(f)] = err
		}
		if e.st.Membership.State != domain.Joined || e.interrupted() {
			return bad, nil
		}
	}
	return bad, nil
}

// handleConfig は、項目の記載の状態に従って、設定ファイルを写すか、写すのをやめるかを決めます。
func (e *Engine) handleConfig(t target, state string, noticed, full, localDue bool) error {
	k := replicaKey(t.kind, t.name)
	e.migrate(t)
	rf := e.replica(t.kind, t.name)
	e.syncPlaces(rf, t.locs)
	switch state {
	case "removed":
		// 外した項目：同期だけやめ、保管庫の中身を消す（INV-0103・POL-0105）。
		e.leaveList(t, rf)
		delete(e.st.Deleting, string(t.name)) // 消す操作の途中の覚えも捨てる（INV-0151）
		if e.online && (!e.st.Purged[k] || noticed || full) {
			done, err := e.purgeVault(t.name)
			if errors.Is(err, domain.ErrOffline) {
				e.wentOffline(err)
				return nil
			}
			if err != nil {
				return err
			}
			e.st.Purged[k] = done
		}
		return nil
	case "invalid":
		// 形の誤った記載：写すのを止めるだけ（suspended、そろった版と選び待ちは持ったまま）。
		rf.Suspend()
		return nil
	}
	delete(e.st.Purged, k)
	e.backOnList(rf, t.locs)
	if len(t.locs) == 0 {
		// 置き場所が 0 になった（INV-0117）。
		// 残すと決めた負けた中身と知らせは、置き場所が無くなっても送る（INV-0105）。
		delete(e.st.Unreadable, string(t.name))
		if rf.State != domain.Untracked || rf.Unsent != nil {
			rf.Forget()
		}
		return nil
	}
	if rf.State == domain.Suspended || rf.State == domain.Untracked {
		rf.Resume()
		return e.reconcile(t, true)
	}
	if !localDue && !noticed && !full {
		return nil
	}
	return e.reconcile(t, noticed || full)
}

// PlacesChanged は、項目の置き場所の指定が変わったことを受け取ります。常駐が動いていない間に、外してからまた指定した
// 置き場所を、続けて写していた置き場所と取り違えないためです（INV-0117）。
func (e *Engine) PlacesChanged(name domain.ItemName) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	items, err := e.items()
	if err != nil {
		return err
	}
	for _, it := range e.folders {
		if domain.ItemName(it.Name) == name {
			e.tendFolder(it)
		}
	}
	e.forgetUnset(name, items)
	rf := e.st.Replicas[replicaKey(domain.ConfigFile, name)]
	if rf == nil {
		return e.save()
	}
	for _, it := range items {
		if domain.ItemName(it.Name) != name {
			continue
		}
		e.syncPlaces(rf, configTarget(it).locs)
		if len(rf.Places) == 0 && !rf.Removed {
			rf.Forget()
		}
	}
	return e.save() // 残せなければ伝わっていない：次に置き場所を指定する前に、もう一度伝えてもらう
}

// forgetUnset は、項目 name の今の SyncItem に無くなった置き場所の、マウントの覚えと、同期できない場所の覚えを捨てます
// （INV-0150・POL-0161。忘れるのは、置き場所の指定を外したと伝えられたときだけ）。
func (e *Engine) forgetUnset(name domain.ItemName, items []domain.SyncItem) {
	now := map[string]bool{}
	for _, it := range items {
		if domain.ItemName(it.Name) == name {
			for _, l := range it.Locations {
				now[string(l)] = true
			}
		}
	}
	gone := map[string]bool{}
	for l, m := range e.st.Mounts {
		if m.Item == name && !now[l] {
			delete(e.st.Mounts, l)
			gone[l] = true
		}
	}
	if rf := e.st.Replicas[replicaKey(domain.ConfigFile, name)]; rf != nil {
		for l := range rf.Places {
			if !now[l] {
				gone[l] = true
			}
		}
	}
	for l, u := range e.uncopy {
		if u.item == name && !now[l] {
			gone[l] = true
		}
	}
	rows := e.st.Uncopyable[:0]
	for _, r := range e.st.Uncopyable {
		if r.Item == name && !now[r.Path] {
			gone[r.Path] = true
			continue
		}
		rows = append(rows, r)
	}
	e.st.Uncopyable = rows
	for l := range gone {
		delete(e.uncopy, l)
		delete(e.absent, l)
	}
}

// syncPlaces は、指定を外した置き場所の分を捨て（forget_location）、足した置き場所を覚えます。
// 項目が外れている間に足した置き場所は、一覧に戻ったときに、版が届く前でも選ばせます（INV-0115）。
func (e *Engine) syncPlaces(rf *domain.ReplicaFile, locs []string) {
	now := map[string]bool{}
	for _, l := range locs {
		now[l] = true
		if rf.Places[l] == nil {
			rf.Place(l).Ask = rf.Removed
		}
	}
	for l := range rf.Places {
		if !now[l] {
			delete(rf.Places, l)
			delete(e.st.Observed, l)
		}
	}
}

// leaveList は、外した項目の写しをやめます。届いていない変更があれば、「同期をやめた」と知らせます（POL-0110）。
func (e *Engine) leaveList(t target, rf *domain.ReplicaFile) {
	delete(e.st.Queue, replicaKey(t.kind, t.name))
	delete(e.st.Unreadable, string(t.name))
	if rf.Removed {
		return
	}
	self := e.removedHere(t.name)
	undelivered := false
	if rf.Pending == nil {
		undelivered = rf.Unsent != nil && !rf.Unsent.Resent
		if locals, err := e.observe(t.locs); err == nil {
			for _, ls := range locals {
				undelivered = undelivered || e.classify(rf, ls) == changed
			}
		}
	}
	rf.RemoveItem(self)
	if undelivered && !self {
		_ = e.save()
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeSyncEnded})
	}
}

// removedHere は、項目を外したのがこの PC かを、記載の版を作った PC の名前で見分けます。
func (e *Engine) removedHere(name domain.ItemName) bool {
	file, ok := e.entryFiles[name]
	if !ok {
		return false
	}
	rf := e.replica(domain.ItemEntry, domain.ItemName(file))
	t := e.entryTarget(file)
	p := rf.Place(t.locs[0])
	if locals, err := e.observe(t.locs); err == nil && e.classify(rf, locals[0]) == changed {
		return true // 手元で外して、まだ記載を比べていない
	}
	return p.Base != nil && p.Base.Maker != "" && p.Base.Maker == e.st.Membership.Name
}

// purgeVault は、外した項目の設定ファイルを保管庫から消します（POL-0105）。保管庫の今の記載が、この PC がそろえた
// 外した印でなければ消しません。配ったことのある印を先に消し、途中で止まっても印だけが残らないようにします。
func (e *Engine) purgeVault(name domain.ItemName) (done bool, err error) {
	key := e.objectKey(domain.ConfigFile, name)
	tag := func() (string, error) {
		obj, err := e.Vault.Get(key)
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil
		}
		return obj.Version, err
	}
	before, err := tag()
	if err != nil {
		return false, err
	}
	if ok, err := e.entryIsCurrent(name); err != nil || !ok {
		return false, err
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return false, err
	}
	del := func(k string) error {
		if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		return nil
	}
	shared := e.sharedKey(name)
	if there, err := e.isShared(name); err != nil {
		return false, err
	} else if there {
		if err := del(shared); err != nil {
			return false, err
		}
		if there, err = e.isShared(name); err != nil || there {
			return false, err
		}
	}
	after, err := tag()
	if err != nil || after != before {
		return false, err // 確かめた後に、だれかが版を置いた：比べ直す
	}
	if before != "" { // 無いキーを消し直すと、消したことの知らせで消し合いが続くので、あるときだけ消す
		if err := del(key); err != nil {
			return false, err
		}
	}
	keys, err := e.Vault.List(e.backupPrefix(name))
	if err != nil {
		return false, err
	}
	for _, k := range keys {
		if err := del(k); err != nil {
			return false, err
		}
	}
	return true, nil
}

// entryIsCurrent は、保管庫の今の記載が、この PC がそろえた記載と同じ版かを返します。
func (e *Engine) entryIsCurrent(name domain.ItemName) (bool, error) {
	file, ok := e.entryFiles[name]
	if !ok {
		return false, nil
	}
	rf := e.replica(domain.ItemEntry, domain.ItemName(file))
	if rf.Unsent != nil || rf.VaultVersion == "" {
		return false, nil
	}
	obj, err := e.Vault.Get(e.objectKey(domain.ItemEntry, domain.ItemName(file)))
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil && obj.Version == rf.VaultVersion, err
}

func (e *Engine) sharedKey(name domain.ItemName) string {
	if item, _, ok := domain.SplitMember(name); ok {
		return e.folderPrefix(prefixMemberShared, item) + e.objectName(string(domain.FolderMember), string(name))
	}
	return prefixShared + e.objectName("shared", string(name))
}

func (e *Engine) isShared(name domain.ItemName) (bool, error) {
	_, err := e.Vault.Get(e.sharedKey(name))
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// sharedMarkRetry は、配ったことのある印を置けなかったときに、やり直すまでの間隔です。
const sharedMarkRetry = 10 * time.Second

// markShared は、保管庫に版か消した印がある項目に、配ったことのある印を置きます（INV-0129）。
func (e *Engine) markShared(rf *domain.ReplicaFile) error {
	if rf.Marked || rf.VaultVersion == "" {
		return nil
	}
	k := string(rf.Name)
	now := e.Clock.Now()
	if last, ok := e.markTry[k]; ok && now.Sub(last) < sharedMarkRetry {
		return nil
	}
	if e.markTry == nil {
		e.markTry = map[string]time.Time{}
	}
	e.markTry[k] = now
	if ok, err := e.entryIsCurrent(rf.Name); err != nil || !ok {
		return err // 外されたかもしれない：記載をそろえてから、置き直す
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	sealed, err := e.Cipher.Seal([]byte("shared"))
	if err != nil {
		return err
	}
	if _, err := e.Vault.Put(e.sharedKey(rf.Name), sealed, domain.PutOptions{IfNoneMatch: true}); err != nil && !errors.Is(err, domain.ErrPrecondition) {
		return err
	}
	rf.Marked = true
	return nil
}

// items は、同期の一覧から SyncItem を受け取り、項目の名前と記載のファイル名の対応を覚えます。返すのはファイルの項目だけで、
// フォルダーの項目は e.folders に分けます（中のファイルごとに写すため。POL-0145）。
func (e *Engine) items() ([]domain.SyncItem, error) {
	items, err := e.Items()
	if err != nil {
		return nil, err
	}
	m := map[domain.ItemName]string{}
	files := make([]domain.SyncItem, 0, len(items))
	e.folders = nil
	for _, it := range items {
		if it.Kind == ssdomain.FolderItem || it.Kind == "" && e.st.Folders[domain.ItemName(it.Name)] != nil {
			e.folders = append(e.folders, it)
		} else {
			files = append(files, it)
		}
		if it.EntryFile != "" {
			m[domain.ItemName(it.Name)] = it.EntryFile
		}
	}
	e.entryFiles = m
	return files, nil
}

// forgetGone は、一覧から無くなった項目（記載のファイルごと無い）の、読めないことの覚えを捨てます。
func (e *Engine) forgetGone(items []domain.SyncItem) {
	have := map[string]bool{}
	for _, it := range e.folders {
		have[string(it.Name)] = true
	}
	for _, it := range items {
		have[string(it.Name)] = true
	}
	for n := range e.st.Unreadable {
		if !have[n] {
			delete(e.st.Unreadable, n)
		}
	}
}
