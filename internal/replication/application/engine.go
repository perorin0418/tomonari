package application

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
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
	// EntryDir は、項目の記載のファイルを置くフォルダーです。
	EntryDir string
	// Autostart は、常駐の自動起動の登録です（無ければ使わない）。
	Autostart domain.Autostart

	// OnWarn は、見回りを止めずに知らせる誤り（置き場所に書けないなど）を受けます（無ければ捨てる）。
	OnWarn func(error)
	// Lock は、常駐とコマンドが同時に状態を書き換えないための、PC の中のロックです（無ければ使わない）。
	Lock func() (unlock func(), err error)
	// OnMark は、求める版の印のイベントを受けます（REL-0006）。ロックを放してから呼ぶので、中から RequestHold・RequestRelease を呼べます。
	OnMark func(domain.RequiredVersionChanged)
	// HoldForUpdate は、動き出した・つながり直した・加わったときに停止して始めるかです（POL-0142）。
	// 停止を解くのは OnMark を受ける側なので、組み立てで必ず両方を渡します（加えるコマンドは、常駐が解くので OnMark を持たない）。
	HoldForUpdate bool
	// Every は、やり取りの見張りの間隔を刻みます（試験で差し替える。無ければ本物の時計）。
	Every func(time.Duration) (tick <-chan time.Time, stop func())

	mu            sync.Mutex // 常駐の中で、受け取りの部品と見回りが同時に状態を触らないため
	st            *State
	online        bool
	lastFullTry   time.Time
	entryNames    map[string]domain.ItemName
	joining       bool // 加え直すときは、残したやめたことの書き込みを送らずに捨てる（INV-0124）
	lastLocalPoll time.Time
	removedCheck  bool   // この見回りで、外された記録をもう確かめた
	seenHold      uint64 // 最後に印を見たときの停止の番号
	started       bool   // 動き出したときの停止に、もう入った
	needFull      bool   // 停止を解いた後の突き合わせがまだ
	needQueue     bool   // 無くなったキューの作り直しがまだ
	lastQueueTry  time.Time
	unread        map[string]bool // この PC のファイルを読めずに飛ばした。次に読めたときは、知らせが無くても保管庫と比べる
	markAgain     bool            // 印が同じでも、次の見回りでもう一度イベントを出す
	noticeEnsured bool            // 印の場所の変更の知らせを、この常駐で確かめた
	markPending   domain.MarkReason
	lastMarkRead  time.Time
	markRetryAt   time.Time
	markFailSince time.Time           // 続いている読み出しの誤りの、はじめの読み取りを始めた時刻
	lastMarkOK    time.Time           // 最後に印を読み出せた時刻
	markFound     *domain.VersionMark // 見張りが見つけて、まだイベントを出していない、変わった印
	watching      *markGuard          // 保管庫とのやり取りの見張り
	wrapped       domain.Vault        // 打ち切れるものに替えている間の、元の保管庫
	callNotices   domain.Notices      // 替えている間の、打ち切れる知らせ
}

// ErrNotJoined は、この PC が同期に加わっていないことを表します（参加をやめた PC は保管庫へ書かない）。
var ErrNotJoined = errors.New("この PC は同期に加わっていません。tomonari join で加えてください")

// ErrAlreadyResolved は domain.ErrAlreadyResolved です。
var ErrAlreadyResolved = domain.ErrAlreadyResolved

// ErrStopped は、ぶつかりで止まっていることを表します。
var ErrStopped = errors.New("ぶつかりで止まっています。tomonari conflicts で確かめてください")

// ErrItemRemoved は、一覧から外されていることを表します。
var ErrItemRemoved = errors.New("一覧から外されています")

// ErrExpired は、戻せる期限を過ぎたことを表します。
var ErrExpired = errors.New("消してから 30 日の期限を過ぎたので戻せません")

// ErrNoBackup は、戻せる消す前の版が無いことを表します。
var ErrNoBackup = errors.New("戻せる消す前の版がありません")

// ErrRestoreConflict は、戻そうとした版がほかの版とぶつかったことを表します。
var ErrRestoreConflict = errors.New("作り直されたファイルと中身が違うので、ぶつかりとして止めました。tomonari conflicts で選んでください")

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
	if e.st.PendingLeave && e.st.Membership.State != domain.Joined && !e.joining {
		// やめたことの書き込みが PC の中に残っている：つながっていれば、どのコマンドからでも書く（INV-0122）。
		_ = e.finishPendingLeave()
	}
	return func() {
		e.unguard()
		e.unwrapCalls()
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

func (noEvents) ConflictDetected(domain.Conflict)    {}
func (noEvents) ConflictResolved(domain.ConflictId)  {}
func (noEvents) ConflictWithdrawn(domain.ConflictId) {}
func (noEvents) ResolutionRejected(domain.Conflict)  {}

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (e *Engine) objectKey(kind domain.Kind, name domain.ItemName) string {
	if kind == domain.ItemEntry {
		return prefixEntry + e.Cipher.ObjectName("entry", string(name))
	}
	return prefixConfig + e.Cipher.ObjectName("config", string(name))
}

func (e *Engine) backupPrefix(name domain.ItemName) string {
	return prefixBackup + e.Cipher.ObjectName("config", string(name)) + "/"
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
	side domain.Side
	env  envelope
}

func (e *Engine) getVault(kind domain.Kind, name domain.ItemName) (vaultSide, error) {
	obj, err := e.Vault.Get(e.objectKey(kind, name))
	if errors.Is(err, domain.ErrNotFound) {
		return vaultSide{}, nil
	}
	if err != nil {
		return vaultSide{}, err
	}
	var env envelope
	if err := e.openJSON(obj.Data, &env); err != nil {
		return vaultSide{}, fmt.Errorf("保管庫の中身を復号できません：%w", err)
	}
	vs := vaultSide{env: env, side: domain.Side{Known: true, Version: obj.Version, Exists: env.Exists}}
	if env.Exists {
		vs.side.Hash = hashOf(env.Content)
	}
	return vs, nil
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
	q := e.QueueRef()
	if q == "" {
		return e.TickWith(Received{})
	}
	keys, err := e.Notices.Receive(q, 0)
	return e.TickWith(Received{Done: true, Keys: keys, Err: err})
}

// Received は、常駐が SQS の長いポーリングで受け取った結果です。
type Received struct {
	Done bool // 受け取りを試みた
	Keys []string
	Err  error
}

// QueueRef は、この PC のキューの識別です（常駐の受け取りの部品が読む）。
func (e *Engine) QueueRef() string {
	e.mu.Lock()
	defer e.mu.Unlock()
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

// TickWith は、受け取った知らせを渡して見回りを 1 回行います。
func (e *Engine) TickWith(r Received) error {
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
	connected := r.Done && (r.Err == nil || errors.Is(r.Err, domain.ErrQueueMissing))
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
		e.online = false
	}
	if reason != "" && connected {
		// 停止して始めるので、外されたことは、突き合わせを待たずにここで確かめる（INV-0121）。
		if removed, err := e.checkRemoved(); err == nil && removed {
			return nil, nil
		}
	}
	ev, err := e.watchMark(reason, markNoticed(r.Keys))
	e.st.MarkUnsettled = ev != nil && e.OnMark != nil
	e.seenHold = e.st.Gate.Number
	return ev, err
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
		if e.st.PendingLeave {
			return e.finishPendingLeave()
		}
		return nil // 加わっていない・やめた PC は、同じ PC の中も写さない（AC-0006-22）
	}
	if e.st.Gate.Held {
		// 入れ替え待ちの停止：届いた知らせは、解いた後の突き合わせで拾う（POL-0141）。
		// キューが無くなっていたら、外されたかだけを確かめ（読むだけ）、作り直しは解いた後に回す。
		if errors.Is(r.Err, domain.ErrQueueMissing) && !e.needQueue {
			if removed, err := e.checkRemoved(); err != nil || removed {
				return err
			}
			e.needQueue = true
		}
		return nil
	}
	e.guard(true)
	now := e.Clock.Now()
	var keys []string
	full := false
	if r.Done {
		switch {
		case errors.Is(r.Err, domain.ErrOffline):
			e.online = false
		case errors.Is(r.Err, domain.ErrQueueMissing):
			if removed, rerr := e.checkRemoved(); rerr != nil || removed {
				return rerr
			}
			e.needQueue = true
		case r.Err != nil:
			return r.Err
		default:
			if !e.online && !e.HoldForUpdate {
				full = true // つながり直した（動き出したときを含む）
				e.online = true
			}
			keys = r.Keys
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
	localDue := now.Sub(e.lastLocalPoll) >= LocalPollInterval
	if localDue {
		e.lastLocalPoll = now
	}
	err = e.run(keys, full, localDue)
	if full && e.online && (err == nil || isLocalRead(err)) {
		e.needFull = false // 読めないファイルは unread に覚えたので、全体の突き合わせは繰り返さない
	}
	return err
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
	return e.run(nil, true, true)
}

func (e *Engine) run(keys []string, full, localDue bool) error {
	if full && e.online {
		if removed, err := e.checkRemoved(); err != nil {
			if !errors.Is(err, domain.ErrOffline) {
				return err
			}
			e.online = false
			full = false
		} else if removed {
			return nil
		}
	}
	noticed := map[string]bool{}
	for _, k := range keys {
		noticed[k] = true
	}
	if e.entryNames == nil {
		_, _ = e.items() // 記載のぶつかりを項目の名前で見せるため、対応を先に読む
	}
	// 1. 項目の記載を先に取り込む（strategy.md「ぶつかりの判定」）。
	if err := e.syncEntries(noticed, full, localDue); err != nil {
		return err
	}
	if e.st.Membership.State != domain.Joined || e.interrupted() {
		return nil
	}
	// 2. 同期の一覧に読み直させ、SyncItem を受け取る。
	items, err := e.items()
	if err != nil {
		return err
	}
	// 外した項目の設定ファイルの知らせが来たら、外した印がもう外れていないかを、保管庫の記載で確かめ直す
	// （SQS の知らせは順番が入れ替わるので、足し直した記載より先に、足し直した PC が送った版の知らせが届くことがある）。
	if e.online && !full && e.removedNoticed(items, noticed) {
		if err := e.syncEntries(noticed, true, true); err != nil {
			return err
		}
		if items, err = e.items(); err != nil {
			return err
		}
	}
	// 3. 設定ファイルを写す。
	var unread error
	for _, it := range items {
		name := domain.ItemName(it.Name)
		t := target{kind: domain.ConfigFile, name: name}
		for _, l := range it.Locations {
			t.locs = append(t.locs, string(l))
		}
		key := e.objectKey(domain.ConfigFile, name)
		if err := e.handleConfig(t, string(it.State), noticed[key], full, localDue); isLocalRead(err) {
			unread = errors.Join(unread, fmt.Errorf("%s を読めません：%w", name, err))
		} else if err != nil {
			return err
		}
		if e.st.Membership.State != domain.Joined || e.interrupted() {
			return nil // 打ち切った後は、同じ PC の中の写しも続けない（REQ-0007-17）
		}
	}
	if e.online {
		if err := e.resendBackups(); err != nil && !errors.Is(err, domain.ErrOffline) && !errors.Is(err, domain.ErrRemoved) {
			return err
		}
	}
	if full && e.online {
		if err := e.fullHousekeeping(items); err != nil && !errors.Is(err, domain.ErrOffline) {
			return err
		}
	} else if e.online && e.Clock.Now().Sub(e.st.LastExpiry) >= ExpiryInterval {
		if err := e.expireOld(); err != nil && !errors.Is(err, domain.ErrOffline) {
			return err
		}
	}
	return unread
}

func (e *Engine) removedNoticed(items []domain.SyncItem, noticed map[string]bool) bool {
	for _, it := range items {
		if string(it.State) == "removed" && noticed[e.objectKey(domain.ConfigFile, domain.ItemName(it.Name))] {
			return true
		}
	}
	return false
}

func (e *Engine) syncEntries(noticed map[string]bool, full, localDue bool) error {
	// 項目の記載は数が少なく、設定ファイルより先に送る必要があるので、毎回見る。
	localDue = true
	files := map[string]bool{}
	if localDue || full {
		local, err := e.FS.List(e.EntryDir)
		if err != nil {
			return err
		}
		for _, f := range local {
			if safeEntryFile(f) {
				files[f] = true
			}
		}
	}
	for k, rf := range e.st.Replicas {
		if rf.Kind == domain.ItemEntry && (localDue || full) {
			files[strings.TrimPrefix(k, string(domain.ItemEntry)+"|")] = true
		}
	}
	vaultFiles := map[string]bool{}
	if e.online {
		var keys []string
		if full {
			all, err := e.Vault.List(prefixEntry)
			if err != nil && !errors.Is(err, domain.ErrOffline) {
				return err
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
			if err != nil {
				return err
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
		if err := e.reconcile(e.entryTarget(f), vaultFiles[f] || full); err != nil && !isLocalRead(err) { // 読めない記載は、同期の一覧が利用者に知らせる
			return err
		}
		if e.st.Membership.State != domain.Joined || e.interrupted() {
			return nil
		}
	}
	return nil
}

func (e *Engine) handleConfig(t target, state string, noticed, full, localDue bool) error {
	k := replicaKey(t.kind, t.name)
	rf := e.replica(t.kind, t.name)
	switch state {
	case "removed":
		// 外した項目：同期だけやめ、保管庫の中身を消す（INV-0103・E2E-0002）。
		e.withdraw(rf)
		rf.DropBase()
		delete(e.st.Queue, k)
		// 記載のぶつかりが残っている間は、外したかどうかがまだ決まっていないので、保管庫の中身を消さない（AC-0001-25）。
		if e.online && !e.anyEntryStopped() && (!e.st.Purged[k] || noticed || full) {
			if err := e.purgeVault(t.name, e.st.Purged[k] && !full); err != nil {
				if errors.Is(err, domain.ErrOffline) {
					e.online = false
					return nil
				}
				return err
			}
			e.st.Purged[k] = true
		}
		return nil
	case "invalid":
		// 形の誤った記載：写すのを止めるだけ（suspended、そろった版は持ったまま）。
		e.withdraw(rf)
		if rf.State == domain.Syncing {
			rf.State = domain.Suspended // 一度も写していない（untracked）ものは、そのままにする
		}
		return nil
	}
	delete(e.st.Purged, k)
	if len(t.locs) == 0 {
		// 置き場所が 0 になった（INV-0117・INV-0115）。
		e.withdraw(rf)
		rf.DropBase()
		delete(e.st.Queue, k)
		return nil
	}
	if rf.State == domain.Suspended || rf.State == domain.Untracked {
		rf.State = domain.Syncing
		return e.reconcile(t, true)
	}
	if !localDue && !noticed && !full {
		return nil
	}
	return e.reconcile(t, noticed || full)
}

// items は、同期の一覧から SyncItem を受け取り、記載のファイル名と項目の名前の対応を覚えます。
func (e *Engine) items() ([]domain.SyncItem, error) {
	items, err := e.Items()
	if err != nil {
		return nil, err
	}
	m := map[string]domain.ItemName{}
	for _, it := range items {
		if it.EntryFile != "" {
			m[it.EntryFile] = domain.ItemName(it.Name)
		}
	}
	e.entryNames = m
	return items, nil
}

// displayName は、ぶつかりを利用者に見せるときの項目の名前です。記載のぶつかりでは、ファイル名を項目の名前に戻します
// （対応が分からないときは、ファイル名のまま見せる）。
func (e *Engine) displayName(t target) domain.ItemName {
	if t.kind == domain.ItemEntry {
		if n, ok := e.entryNames[string(t.name)]; ok {
			return n
		}
	}
	return t.name
}

func (e *Engine) anyEntryStopped() bool {
	for _, rf := range e.st.Replicas {
		if rf.Kind == domain.ItemEntry && rf.State == domain.Stopped {
			return true
		}
	}
	return false
}

func (e *Engine) withdraw(rf *domain.ReplicaFile) {
	if rf.State == domain.Stopped && rf.Conflict != nil {
		id := rf.Conflict.ID
		rf.Conflict = nil
		rf.State = domain.Syncing
		e.events().ConflictWithdrawn(id)
	}
}

func (e *Engine) purgeVault(name domain.ItemName, onlyIfPresent bool) error {
	key := e.objectKey(domain.ConfigFile, name)
	if onlyIfPresent {
		// 知らせのたびに無いキーを消し直すと、消したことの知らせで消し合いが続くので、あるときだけ消す。
		if _, err := e.Vault.Get(key); errors.Is(err, domain.ErrNotFound) {
			return nil
		} else if err != nil {
			return err
		}
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	if err := e.Vault.Delete(key); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	keys, err := e.Vault.List(e.backupPrefix(name))
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return nil
}

// localState は、置き場所 1 つの今の中身です。
type localState struct {
	loc     string
	exists  bool
	hash    string
	content []byte
}

// localReadError は、この PC のファイルを 1 つ読めないことを表します。そのファイルだけを飛ばし、ほかは写し続けます（E2E-0012）。
type localReadError struct{ error }

func (l localReadError) Unwrap() error { return l.error }

func isLocalRead(err error) bool {
	var l localReadError
	return errors.As(err, &l)
}

func (l localState) versionID() string { return domain.VersionID(l.exists, l.hash) }

// observe は、置き場所を見ます。書きかけ（更新から 1 秒たっていない）のものがあれば stable=false。
// 項目の記載は、同期の一覧が別名で書いてから置き換えるので書きかけが無く、待たずに見る
// （設定ファイルより先に記載を送り、ほかの PC が足し直しを先に知るため）。
func (e *Engine) observe(locs []string, waitStable bool) (out []localState, stable bool, err error) {
	now := e.Clock.Now()
	stable = true
	for _, loc := range locs {
		fi, err := e.FS.Stat(loc)
		if err != nil {
			return nil, false, localReadError{err}
		}
		ls := localState{loc: loc, exists: fi.Exists}
		if fi.Exists {
			prev, ok := e.st.Observed[loc]
			if ok && prev.Exists && prev.Size == fi.Size && prev.ModTime.Equal(fi.ModTime) && prev.Hash != "" {
				ls.hash = prev.Hash
			} else {
				if waitStable && now.Sub(fi.ModTime) < StableAfter {
					stable = false // 書きかけは写さない（INV-0104）
				}
				b, err := e.FS.Read(loc)
				if err != nil {
					return nil, false, localReadError{err}
				}
				ls.content = b
				ls.hash = hashOf(b)
				if stable {
					e.st.Observed[loc] = Observation{Exists: true, Size: fi.Size, ModTime: fi.ModTime, Hash: ls.hash}
				}
			}
		} else {
			e.st.Observed[loc] = Observation{}
		}
		out = append(out, ls)
	}
	return out, stable, nil
}

func (e *Engine) contentOf(ls localState) ([]byte, error) {
	if !ls.exists {
		return nil, nil
	}
	if ls.content != nil || ls.hash == hashOf(nil) {
		return ls.content, nil
	}
	b, err := e.FS.Read(ls.loc)
	if err != nil {
		return nil, localReadError{err}
	}
	return b, nil
}

func sameAsBase(ls localState, b *domain.BaseVersion) bool {
	if b == nil {
		return false
	}
	if b.Deleted {
		return !ls.exists
	}
	return ls.exists && ls.hash == b.Hash
}

// reconcile は、1 つのファイルを、そろった版と比べて写します（INV-0101）。
func (e *Engine) reconcile(t target, needVault bool) error {
	k := replicaKey(t.kind, t.name)
	err := e.tryReconcile(t, needVault || e.unread[k])
	switch {
	case isLocalRead(err):
		if e.unread == nil {
			e.unread = map[string]bool{}
		}
		e.unread[k] = true
	case err == nil:
		delete(e.unread, k)
	}
	return err
}

func (e *Engine) tryReconcile(t target, needVault bool) error {
	for attempt := 0; attempt < 3; attempt++ {
		err := e.reconcileOnce(t, needVault)
		if errors.Is(err, domain.ErrPrecondition) {
			needVault = true
			continue // 取り込み直してから判定し直す（INV-0114）
		}
		if errors.Is(err, domain.ErrOffline) {
			e.online = false
			return e.reconcileOnce(t, false)
		}
		if errors.Is(err, domain.ErrRemoved) {
			return nil
		}
		return err
	}
	return nil
}

func (e *Engine) reconcileOnce(t target, needVault bool) error {
	rf := e.replica(t.kind, t.name)
	if rf.State == domain.Untracked {
		rf.State = domain.Syncing
	}
	locals, stable, err := e.observe(t.locs, t.kind == domain.ConfigFile)
	if err != nil {
		return err
	}
	if !stable {
		return nil
	}
	if rf.State == domain.Stopped {
		if !e.online {
			return nil
		}
		return e.refreshStopped(t, rf, locals)
	}
	if rf.RejoinDeleted {
		if !e.online {
			return nil
		}
		return e.reconcileRejoinDeleted(t, rf, locals)
	}
	if len(rf.Rewrite) > 0 {
		if werr := e.rewritePending(rf, locals); werr != nil {
			e.warn(fmt.Errorf("%s の置き場所に、そろった版を書き直せません（書けるようになったら書き直します）：%w", t.name, werr))
		}
		if locals, _, err = e.observe(t.locs, false); err != nil {
			return err
		}
		// まだ書けない置き場所は、変わったとは数えず、残りの置き場所で判定を続ける。
		if len(rf.Rewrite) > 0 {
			pending := map[string]bool{}
			for _, l := range rf.Rewrite {
				pending[l] = true
			}
			var rest []localState
			for _, ls := range locals {
				if !pending[ls.loc] {
					rest = append(rest, ls)
				}
			}
			locals = rest
			if len(locals) == 0 {
				return nil
			}
		}
	}
	base := rf.Base
	// 後から足した置き場所（そろった版と結び付いていない置き場所）は、そろった版が無いときと同じに判定する（REQ-0003-02）。
	// 無ければそろった版で埋め、同じなら結び付け、違えばぶつかりとして止める。
	var known []localState
	if base != nil {
		for _, ls := range locals {
			if rf.IsConfirmed(ls.loc) {
				known = append(known, ls)
				continue
			}
			switch {
			case !ls.exists:
				known = append(known, ls) // 取り込み先：fillLocals か書き込みで埋まる
			case sameAsBase(ls, base):
				rf.Confirmed = append(rf.Confirmed, ls.loc)
				known = append(known, ls)
			default:
				// 保管庫に、そろった版より新しい同じ中身があれば止めない（知らせが届く前に足したとき。REQ-0003-02 は保管庫と比べる）。
				if e.online {
					if vs, err := e.getVault(t.kind, t.name); err == nil && vs.env.Exists && vs.side.Hash == ls.hash {
						known = append(known, ls)
						continue
					}
				}
				return e.stop(t, rf, locals, vaultSide{}, false)
			}
		}
		if len(rf.Confirmed) == 0 && len(known) == len(locals) {
			// 前の版の状態（結び付けを覚えていない）：無い置き場所が消したと取り違えられないよう、ある置き場所だけを結び付ける。
			for _, ls := range locals {
				if ls.exists {
					rf.Confirmed = append(rf.Confirmed, ls.loc)
				}
			}
		}
	} else {
		known = locals
	}
	// この PC の側の様子を決める。
	var changed []localState
	for _, ls := range known {
		if base != nil && !ls.exists && !rf.IsConfirmed(ls.loc) {
			continue // 後から足した、まだ無い置き場所は、消したとは数えない
		}
		if !sameAsBase(ls, base) {
			changed = append(changed, ls)
		}
	}
	distinct := map[string]localState{}
	for _, ls := range changed {
		if base == nil && !ls.exists {
			continue // そろった版が無いとき、無い置き場所は取り込み先
		}
		distinct[ls.versionID()] = ls
	}
	var side localState
	switch {
	case len(distinct) > 1:
		// 同じ PC の中の 2 か所以上で、別々に変わった。
		return e.stop(t, rf, locals, vaultSide{}, false)
	case len(distinct) == 1:
		for _, ls := range distinct {
			side = ls
		}
		if base != nil {
			if !rf.LocalChanged {
				rf.LocalChanged = true
			}
			if side.exists && !rf.LocalDeleted.IsZero() {
				// 消した後に作り直した：送り待ちの消す前の版は、最後の版だけにまとめる（POL-0102）。
				rf.LocalDeleted = time.Time{}
				e.clearQueuedBackups(t)
			}
			if !side.exists && !base.Deleted && rf.LocalDeleted.IsZero() {
				// 消した：消した時刻と消す前の版を覚える（INV-0105）。作り直して消し直したときは、最後の中身と時刻だけを残す。
				rf.LocalDeleted = e.Clock.Now()
				e.clearQueuedBackups(t)
				e.enqueueBackup(t, rf.LocalDeleted, base.Content)
			}
		}
	default:
		if base == nil {
			side = localState{exists: false}
		} else {
			side = localState{exists: !base.Deleted, hash: base.Hash, content: base.Content}
		}
	}
	if base == nil && side.exists {
		rf.LocalChanged = true
	}
	if !rf.LocalChanged && !needVault {
		// 手元は変わっていない。置き場所の中でそろっていないもの（無いもの）があれば、そろった版で埋める。
		return e.fillLocals(t, rf, locals)
	}
	content, err := e.contentOf(side)
	if err != nil {
		return err
	}
	side.content = content
	var vs vaultSide
	if e.online {
		vs, err = e.getVault(t.kind, t.name)
		if err != nil {
			return err
		}
	} else {
		// つながっていない：保管庫はそろった版のまま変わっていないとみなし、同じ PC の中だけ写す。
		return e.applyOffline(t, rf, locals, side)
	}
	in := domain.DecideInput{
		Base:         base,
		LocalChanged: rf.LocalChanged,
		Local:        domain.Side{Exists: side.exists, Hash: side.hash},
		Vault:        vs.side,
		LocalDeleted: rf.LocalDeleted,
		Now:          e.Clock.Now(),
	}
	switch domain.Decide(in) {
	case domain.Nothing:
		return e.fillLocals(t, rf, locals)
	case domain.Push:
		return e.push(t, rf, locals, side, vs)
	case domain.PushDelete:
		return e.pushDelete(t, rf, locals, vs)
	case domain.Fetch:
		return e.adopt(t, rf, locals, vs)
	case domain.DeleteLocal:
		return e.adopt(t, rf, locals, vs)
	case domain.Align:
		return e.align(t, rf, locals, side, vs)
	case domain.StopIt:
		return e.stop(t, rf, locals, vs, true)
	}
	return nil
}

func (e *Engine) enqueueBackup(t target, at time.Time, content []byte) {
	k := replicaKey(t.kind, t.name)
	q := e.st.Queue[k]
	if q == nil {
		q = &QueueEntry{Kind: t.kind, Name: t.name}
		e.st.Queue[k] = q
	}
	q.Backups = append(q.Backups, BackupToSend{DeletedAt: at, Content: append([]byte(nil), content...)})
}

// settleTentative は、「消す」を選んだときに覚えた消す前の版を、消した印が届いたかで決めます。届いていれば、ふつうの送り待ちにします。
// 保管庫が書く前の版のままなら届いていないので捨てます。別の版に変わっていれば、届いた後に作り直されたのかもしれないので、残します
// （余分に残っても 30 日で消えるが、失うと戻せない）。
func (e *Engine) settleTentative(t target, vs vaultSide) {
	e.dropTentative(t, func(b BackupToSend) bool { return !isTombstoneOf(vs, b.DeletedAt) && vs.side.Version == b.Over })
}

func isTombstoneOf(vs vaultSide, at time.Time) bool {
	return vs.side.Known && !vs.env.Exists && vs.env.DeletedAt.Equal(at)
}

func (e *Engine) dropTentative(t target, drop func(BackupToSend) bool) {
	k := replicaKey(t.kind, t.name)
	q := e.st.Queue[k]
	if q == nil {
		return
	}
	var rest []BackupToSend
	alone := false
	for _, b := range q.Backups {
		if b.Tentative && drop(b) {
			alone = alone || b.Alone
			continue
		}
		b.Tentative, b.Over, b.Alone = false, "", false
		rest = append(rest, b)
	}
	q.Backups = rest
	if alone && len(rest) == 0 {
		delete(e.st.Queue, k)
	}
}

// dropQueueIfSent は、送り待ちの消す前の版をすべて送れたときだけ、送り待ちから外します（INV-0105）。
func (e *Engine) dropQueueIfSent(t target) {
	k := replicaKey(t.kind, t.name)
	if q := e.st.Queue[k]; q == nil || len(q.Backups) == 0 {
		delete(e.st.Queue, k)
	}
}

// resendBackups は、送れずに残った消す前の版を送り直します。
func (e *Engine) resendBackups() error {
	for k, q := range e.st.Queue {
		if len(q.Backups) == 0 {
			continue
		}
		rf := e.st.Replicas[k]
		if rf != nil && (rf.LocalChanged || rf.State == domain.Suspended || rf.State == domain.Stopped) {
			continue // 版や消した印と一緒に送る。形の誤った項目・止めているファイルは送らない（INV-0102・INV-0103）
		}
		t := target{kind: q.Kind, name: q.Name}
		if err := e.sendBackups(t); err != nil {
			return err
		}
		e.dropQueueIfSent(t)
	}
	return nil
}

func (e *Engine) clearQueuedBackups(t target) {
	if q := e.st.Queue[replicaKey(t.kind, t.name)]; q != nil {
		q.Backups = nil
	}
}

func (e *Engine) markQueued(t target) {
	k := replicaKey(t.kind, t.name)
	if e.st.Queue[k] == nil {
		e.st.Queue[k] = &QueueEntry{Kind: t.kind, Name: t.name}
	}
}

// writeLocals は、そろった版を先に覚えてから、置き場所に書きます（自分で書いた中身を変わったと数えない）。
func (e *Engine) writeLocals(rf *domain.ReplicaFile, locals []localState, exists bool, content []byte) error {
	// 書けた（または既に同じ）置き場所だけをそろった版に結び付ける。書けなかった置き場所は書き直し待ちとして覚え、
	// 次の見回りで書き直す（古い中身を「この PC で変わった」と数えて、選んだ結果を上書きしないため）。
	var confirmed, failed []string
	var firstErr error
	h := hashOf(content)
	for _, ls := range locals {
		var err error
		if exists {
			if !(ls.exists && ls.hash == h) {
				if err = e.FS.Write(ls.loc, content); err == nil {
					// 書いた直後の様子は覚えない。同じ時刻・同じ大きさで利用者が書き直しても見逃さないよう、
					// 更新から 1 秒たって落ち着いた様子だけを覚える（observe）。
					delete(e.st.Observed, ls.loc)
				}
			}
		} else if ls.exists {
			if err = e.FS.Remove(ls.loc); err == nil {
				e.st.Observed[ls.loc] = Observation{}
			}
		}
		if err != nil {
			failed = append(failed, ls.loc)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		confirmed = append(confirmed, ls.loc)
	}
	// 今回の locals に入っていない書き直し待ちは、そのまま残す。
	inLocals := map[string]bool{}
	for _, ls := range locals {
		inLocals[ls.loc] = true
	}
	for _, l := range rf.Rewrite {
		if !inLocals[l] {
			failed = append(failed, l)
		}
	}
	rf.Confirmed = confirmed
	rf.Rewrite = failed
	if firstErr != nil {
		e.warn(firstErr)
	}
	return firstErr
}

// soft は、置き場所に書けなかった誤りを、見回りを止めない誤りとして扱います（書き直し待ちに入っている）。
func (e *Engine) soft(error) {}

// warn は、見回りを止めずに知らせる誤りです（常駐はログに書く）。
func (e *Engine) warn(err error) {
	if e.OnWarn != nil {
		e.OnWarn(err)
	}
}

// rewritePending は、前に書けなかった置き場所に、そろった版を書き直します。
func (e *Engine) rewritePending(rf *domain.ReplicaFile, locals []localState) error {
	if len(rf.Rewrite) == 0 || rf.Base == nil {
		return nil
	}
	pending := map[string]bool{}
	for _, l := range rf.Rewrite {
		pending[l] = true
	}
	var targets []localState
	for _, ls := range locals {
		if pending[ls.loc] {
			targets = append(targets, ls)
		}
	}
	keep := append([]string(nil), rf.Confirmed...)
	err := e.writeLocals(rf, targets, !rf.Base.Deleted, rf.Base.Content)
	rf.Confirmed = append(keep, rf.Confirmed...)
	return err
}

func (e *Engine) setBase(rf *domain.ReplicaFile, vaultVersion string, exists bool, content []byte) {
	b := &domain.BaseVersion{VaultVersion: vaultVersion, Deleted: !exists}
	if exists {
		b.Hash = hashOf(content)
		b.Content = append([]byte(nil), content...)
	}
	rf.Base = b
}

func (e *Engine) fillLocals(t target, rf *domain.ReplicaFile, locals []localState) error {
	if rf.Base == nil {
		return nil
	}
	_ = e.save()
	e.soft(e.writeLocals(rf, locals, !rf.Base.Deleted, rf.Base.Content))
	return nil
}

func (e *Engine) applyOffline(t target, rf *domain.ReplicaFile, locals []localState, side localState) error {
	if !rf.LocalChanged {
		return e.fillLocals(t, rf, locals)
	}
	vv := ""
	if rf.Base != nil {
		vv = rf.Base.VaultVersion
	}
	e.setBase(rf, vv, side.exists, side.content)
	e.markQueued(t)
	_ = e.save()
	e.soft(e.writeLocals(rf, locals, side.exists, side.content))
	return nil
}

func (e *Engine) putEnvelope(t target, env envelope, vs vaultSide) (string, error) {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return "", err
	}
	data, err := e.sealJSON(env)
	if err != nil {
		return "", err
	}
	opt := domain.PutOptions{}
	if vs.side.Known {
		opt.IfMatch = vs.side.Version
	} else {
		opt.IfNoneMatch = true
	}
	if !env.Exists {
		opt.Tags = map[string]string{ExpireTagKey: expireTag(env.DeletedAt, e.Clock.Now())}
	}
	return e.Vault.Put(e.objectKey(t.kind, t.name), data, opt)
}

func expireTag(deletedAt, now time.Time) string {
	return fmt.Sprintf("expire-in-%d", domain.ExpiryTagDays(deletedAt, now))
}

func (e *Engine) push(t target, rf *domain.ReplicaFile, locals []localState, side localState, vs vaultSide) error {
	env := envelope{Kind: t.kind, Name: t.name, Exists: true, Content: side.content}
	ver, err := e.putEnvelope(t, env, vs)
	if err != nil {
		return err
	}
	e.setBase(rf, ver, true, side.content)
	rf.LocalChanged = false
	rf.LocalDeleted = time.Time{}
	if err := e.sendBackups(t); err != nil {
		return err
	}
	e.dropQueueIfSent(t)
	_ = e.save()
	e.soft(e.writeLocals(rf, locals, true, side.content))
	return nil
}

// sendBackups は、送り待ちの消す前の版を送ります。30 日を過ぎたものは送りません（INV-0107）。
func (e *Engine) sendBackups(t target) error {
	q := e.st.Queue[replicaKey(t.kind, t.name)]
	if q == nil || t.kind != domain.ConfigFile {
		return nil
	}
	now := e.Clock.Now()
	var rest []BackupToSend
	for _, b := range q.Backups {
		if now.Sub(b.DeletedAt) > domain.Retention {
			continue
		}
		if err := e.putBackup(t.name, b.DeletedAt, b.Content); err != nil {
			if errors.Is(err, domain.ErrOffline) {
				rest = append(rest, b)
				continue
			}
			return err
		}
	}
	q.Backups = rest
	return nil
}

func (e *Engine) putBackup(name domain.ItemName, at time.Time, content []byte) error {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	data, err := e.sealJSON(backupRecord{Kind: domain.ConfigFile, Name: name, DeletedAt: at, Content: content})
	if err != nil {
		return err
	}
	key := e.backupPrefix(name) + e.Cipher.ObjectName("backup", fmt.Sprintf("%s|%d", name, at.UnixNano()))
	_, err = e.Vault.Put(key, data, domain.PutOptions{Tags: map[string]string{ExpireTagKey: expireTag(at, e.Clock.Now())}})
	return err
}

func (e *Engine) pushDelete(t target, rf *domain.ReplicaFile, locals []localState, vs vaultSide) error {
	at := rf.LocalDeleted
	if at.IsZero() {
		at = e.Clock.Now()
	}
	env := envelope{Kind: t.kind, Name: t.name, Exists: false, DeletedAt: at}
	ver, err := e.putEnvelope(t, env, vs)
	if err != nil {
		return err
	}
	if err := e.sendBackups(t); err != nil {
		return err
	}
	e.setBase(rf, ver, false, nil)
	rf.LocalChanged = false
	rf.LocalDeleted = time.Time{}
	e.dropQueueIfSent(t)
	_ = e.save()
	e.soft(e.writeLocals(rf, locals, false, nil))
	return nil
}

// adopt は、保管庫の版をこの PC の置き場所に取り込みます（取り込み・消す）。
func (e *Engine) adopt(t target, rf *domain.ReplicaFile, locals []localState, vs vaultSide) error {
	e.setBase(rf, vs.side.Version, vs.env.Exists, vs.env.Content)
	rf.LocalChanged = false
	rf.LocalDeleted = time.Time{}
	e.dropQueueIfSent(t)
	_ = e.save()
	e.soft(e.writeLocals(rf, locals, vs.env.Exists, vs.env.Content))
	return nil
}

// align は、両方が同じ中身（両方で消したときを含む）なので、そろった版を進めるだけにします。
func (e *Engine) align(t target, rf *domain.ReplicaFile, locals []localState, side localState, vs vaultSide) error {
	if !side.exists && t.kind == domain.ConfigFile && !rf.LocalDeleted.IsZero() {
		late := e.Clock.Now().Sub(rf.LocalDeleted) > domain.Retention
		if !late {
			// 両方で消した：この PC で消した消す前の版も残す（AC-0002-09）。
			if !vs.side.Known {
				env := envelope{Kind: t.kind, Name: t.name, Exists: false, DeletedAt: rf.LocalDeleted}
				ver, err := e.putEnvelope(t, env, vs)
				if err != nil {
					return err
				}
				vs.side = domain.Side{Known: true, Version: ver}
			}
			if err := e.sendBackups(t); err != nil {
				return err
			}
		}
	}
	e.setBase(rf, vs.side.Version, side.exists, side.content)
	rf.LocalChanged = false
	rf.LocalDeleted = time.Time{}
	e.dropQueueIfSent(t)
	_ = e.save()
	e.soft(e.writeLocals(rf, locals, side.exists, side.content))
	return nil
}

func (e *Engine) versionsOf(t target, locals []localState, vs vaultSide, extra []domain.FileVersion) ([]domain.FileVersion, error) {
	now := e.Clock.Now()
	var out []domain.FileVersion
	for _, ls := range locals {
		c, err := e.contentOf(ls)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.FileVersion{ID: ls.versionID(), Place: ls.loc, Exists: ls.exists, Content: c, At: now})
	}
	if vs.side.Known {
		out = append(out, domain.FileVersion{ID: domain.VersionID(vs.env.Exists, vs.side.Hash), Place: domain.PlaceVault, Exists: vs.env.Exists, Content: vs.env.Content, At: now})
	}
	return append(out, extra...), nil
}

// stop は、ぶつかりとして止めます（INV-0102・INV-0119）。
func (e *Engine) stop(t target, rf *domain.ReplicaFile, locals []localState, vs vaultSide, vaultKnown bool) error {
	return e.stopWith(t, rf, locals, vs, nil)
}

func (e *Engine) stopWith(t target, rf *domain.ReplicaFile, locals []localState, vs vaultSide, extra []domain.FileVersion) error {
	versions, err := e.versionsOf(t, locals, vs, extra)
	if err != nil {
		return err
	}
	var localIDs []string
	for _, ls := range locals {
		localIDs = append(localIDs, ls.versionID())
	}
	id := domain.NewConflictId(t.name, t.kind, rf.Base, vs.side.Version, localIDs)
	c := domain.Conflict{ID: id, Item: e.displayName(t), Kind: t.kind, Versions: versions, Base: rf.Base, At: e.Clock.Now(), VaultVersion: vs.side.Version}
	rf.Stop(c)
	_ = e.save()
	e.events().ConflictDetected(*rf.Conflict)
	return nil
}

func versionSet(vs []domain.FileVersion) string {
	ids := make([]string, 0, len(vs))
	for _, v := range vs {
		ids = append(ids, v.Place+"="+v.ID)
	}
	sort.Strings(ids)
	return strings.Join(ids, ",")
}

// refreshStopped は、止めているファイルの版を見直します（INV-0116。ほかの PC で解けたか、止め直すか）。
func (e *Engine) refreshStopped(t target, rf *domain.ReplicaFile, locals []localState) error {
	vs, err := e.getVault(t.kind, t.name)
	if err != nil {
		return err
	}
	c := rf.Conflict
	e.settleTentative(t, vs) // 前に「消す」を選んで、途中で終わっていた
	// ほかの PC で解けた：保管庫の版が選んだ結果で、手元の版がすべて見ていた版に含まれる。
	if len(vs.env.Seen) > 0 && vs.side.Version != c.VaultVersion {
		var localIDs []string
		for _, ls := range locals {
			localIDs = append(localIDs, ls.versionID())
		}
		if domain.AcceptsElsewhere(vs.env.Seen, localIDs) {
			id, _ := rf.ResolvedElsewhere()
			if err := e.adopt(t, rf, locals, vs); err != nil {
				return err
			}
			e.events().ConflictResolved(id)
			return nil
		}
		// 含まれない版がある：取り下げて、新しいぶつかりとして止め直す（restop）。
		versions, err := e.versionsOf(t, locals, vs, nil)
		if err != nil {
			return err
		}
		nc := domain.Conflict{ID: domain.NewConflictId(t.name, t.kind, nil, vs.side.Version, localIDs), Item: e.displayName(t), Kind: c.Kind,
			Versions: versions, Base: rf.Base, At: e.Clock.Now(), VaultVersion: vs.side.Version}
		old := rf.Restop(nc)
		_ = e.save()
		e.events().ConflictWithdrawn(old)
		e.events().ConflictDetected(nc)
		return nil
	}
	// すべての版が同じ中身になった：止める理由が無い。
	ids := map[string]bool{}
	for _, ls := range locals {
		ids[ls.versionID()] = true
	}
	if vs.side.Known {
		ids[domain.VersionID(vs.env.Exists, vs.side.Hash)] = true
	}
	for _, v := range keepExtra(c.Versions) {
		ids[v.ID] = true // 戻そうとした消す前の版も、選べる版として残す
	}
	// 保管庫に版も消した印も無いことで止めたとき（INV-0101 の 3 つ目）は、手元が 1 つでも止めたままにする。
	allMissing := !ids[domain.VersionID(true, "")] && len(ids) == 1 && ids[domain.DeletedVersionID]
	if len(ids) == 1 && (vs.side.Known || allMissing) {
		// すべての版が同じ中身になった：INV-0102 の「ほかの PC でそのぶつかりが解ける」に含めて読む（spec/detail/features.md）。
		id, _ := rf.ResolvedElsewhere()
		side := localState{exists: vs.env.Exists, hash: vs.side.Hash, content: vs.env.Content}
		if !vs.side.Known && len(locals) > 0 {
			side = locals[0]
			b, err := e.contentOf(side)
			if err != nil {
				return err
			}
			side.content = b
		}
		if err := e.align(t, rf, locals, side, vs); err != nil {
			return err
		}
		e.events().ConflictResolved(id)
		return nil
	}
	versions, err := e.versionsOf(t, locals, vs, keepExtra(c.Versions))
	if err != nil {
		return err
	}
	if versionSet(versions) != versionSet(c.Versions) || c.Item != e.displayName(t) {
		nc := *c
		nc.Versions = versions
		nc.Item = e.displayName(t)
		nc.VaultVersion = vs.side.Version
		rf.Stop(nc) // 止め直す。識別は変えない（INV-0119）
		_ = e.save()
		e.events().ConflictDetected(*rf.Conflict)
	}
	return nil
}

// keepExtra は、置き場所でも保管庫でもない版（戻そうとした消す前の版）を残します。
func keepExtra(vs []domain.FileVersion) []domain.FileVersion {
	var out []domain.FileVersion
	for _, v := range vs {
		if v.Place == PlaceBackup {
			out = append(out, v)
		}
	}
	return out
}

// PlaceBackup は、戻そうとした消す前の版の置き場所の名前です。
const PlaceBackup = domain.PlaceBackup

// Conflicts は、止めているぶつかりの一覧を返します。PC の中の状態を読めなければ空です。
func (e *Engine) Conflicts() []domain.Conflict {
	out, _ := e.ConflictList()
	return out
}

// ConflictList は、止めているぶつかりの一覧を返します（REL-0002 の公開の口）。
// PC の中の状態を読めなければ、「無い」と取り違えないよう誤りを返します。
func (e *Engine) ConflictList() ([]domain.Conflict, error) {
	done, err := e.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	var out []domain.Conflict
	for _, rf := range e.st.Replicas {
		if rf.State == domain.Stopped && rf.Conflict != nil {
			out = append(out, *rf.Conflict)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (e *Engine) findStopped(id domain.ConflictId) (*domain.ReplicaFile, bool) {
	for _, rf := range e.st.Replicas {
		if rf.State == domain.Stopped && rf.Conflict != nil && rf.Conflict.ID == id {
			return rf, true
		}
	}
	return nil, false
}

func (e *Engine) locationsFor(kind domain.Kind, name domain.ItemName) (target, error) {
	if kind == domain.ItemEntry {
		return e.entryTarget(string(name)), nil
	}
	items, err := e.items()
	if err != nil {
		return target{}, err
	}
	for _, it := range items {
		if domain.ItemName(it.Name) == name {
			t := target{kind: kind, name: name}
			for _, l := range it.Locations {
				t.locs = append(t.locs, string(l))
			}
			return t, nil
		}
	}
	return target{kind: kind, name: name}, nil
}

// Resolve は、利用者が選んだ結果を受け付けます（INV-0106・REL-0002 の公開の口）。
func (e *Engine) Resolve(r domain.Resolution) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return ErrNotJoined
	}
	if err := e.refuse(); err != nil {
		return err
	}
	rf, ok := e.findStopped(r.ConflictID)
	if !ok {
		return fmt.Errorf("%w：このぶつかりはもう止まっていません", domain.ErrResolutionRejected)
	}
	t, err := e.locationsFor(rf.Kind, rf.Name)
	if err != nil {
		return err
	}
	locals, _, err := e.observe(t.locs, false)
	if err != nil {
		return err
	}
	e.online = true
	if err := e.refreshStopped(t, rf, locals); err != nil {
		return err
	}
	if rf.State != domain.Stopped {
		return ErrAlreadyResolved // 見直したら解けていた
	}
	c := *rf.Conflict
	if err := domain.ValidateResolution(c, r); err != nil {
		e.events().ResolutionRejected(c)
		return err
	}
	vs, err := e.getVault(t.kind, t.name)
	if err != nil {
		return err
	}
	now := e.Clock.Now()
	var exists bool
	var content []byte
	switch r.Choice {
	case domain.ChooseVersion:
		for _, v := range c.Versions {
			if v.ID == r.VersionID {
				exists, content = v.Exists, v.Content
				break
			}
		}
	case domain.ChooseMerged:
		exists, content = true, r.Merged
	case domain.ChooseDelete:
		exists = false
	}
	env := envelope{Kind: t.kind, Name: t.name, Exists: exists, Content: content, Seen: r.Seen}
	if !exists {
		env.DeletedAt = now
	}
	if !exists && t.kind == domain.ConfigFile {
		// 消すを選んだ：選んだ時刻を消した時刻とし、消す前の版を残す（INV-0105）。消した印を書くと保管庫の版が上書きされるので、
		// 途中で切れても失わないよう、書く前に送り待ちに覚える。書けたか分からない誤りのときも残し、次の見直しで決める。
		var before []byte
		found := false
		if vs.env.Exists {
			before, found = vs.env.Content, true
		}
		for _, v := range c.Versions {
			if !found && v.Exists {
				before, found = v.Content, true
			}
		}
		if found {
			alone := e.st.Queue[replicaKey(t.kind, t.name)] == nil
			e.enqueueBackup(t, now, before)
			q := e.st.Queue[replicaKey(t.kind, t.name)]
			b := &q.Backups[len(q.Backups)-1]
			b.Tentative, b.Over, b.Alone = true, vs.side.Version, alone
			if err := e.save(); err != nil {
				return err
			}
		}
	}
	ver, err := e.putEnvelope(t, env, vs)
	if errors.Is(err, domain.ErrPrecondition) && !exists {
		// 応答だけが途切れると、AWS の部品が自動で送り直し、書けているのに条件に外れる。自分の消した印なら、書けている。
		now2, gerr := e.getVault(t.kind, t.name)
		if gerr != nil {
			return gerr // 届いたか分からない：覚えた消す前の版は、次の見直しで決める
		}
		if isTombstoneOf(now2, now) {
			ver, err = now2.side.Version, nil
		} else {
			e.dropTentative(t, func(BackupToSend) bool { return true })
		}
	}
	if errors.Is(err, domain.ErrPrecondition) {
		e.events().ResolutionRejected(c)
		return fmt.Errorf("%w：選んでいる間に保管庫の版が変わりました", domain.ErrResolutionRejected)
	}
	if err != nil {
		return err
	}
	e.dropTentative(t, func(BackupToSend) bool { return false }) // 届いた
	rf.Conflict = nil
	rf.State = domain.Syncing
	e.setBase(rf, ver, exists, content)
	rf.LocalChanged = false
	rf.LocalDeleted = time.Time{}
	e.dropQueueIfSent(t)
	_ = e.save()
	e.events().ConflictResolved(c.ID) // 保管庫に書いた時点で、選んだ結果は受け付けた
	werr := e.writeLocals(rf, locals, exists, content)
	// 消す前の版を送る。送れなければ送り待ちに残り、常駐が送り直す。
	if err := e.sendBackups(t); err != nil {
		e.warn(err)
	}
	e.dropQueueIfSent(t)
	if werr != nil {
		return fmt.Errorf("%w：%v", domain.ErrResolvedLocalWrite, werr)
	}
	return nil
}

// pendingCount は、送れる送り待ちの件数です（ぶつかりで止めているファイルは、選ぶまで送らないので数えない）。
func (e *Engine) pendingCount() int {
	n := 0
	for k := range e.st.Queue {
		if rf := e.st.Replicas[k]; rf != nil && rf.State == domain.Stopped {
			continue
		}
		n++
	}
	return n
}

// QueueLength は、送り待ちの件数を返します（ぶつかりで止めているファイルは除く）。
func (e *Engine) QueueLength() int {
	if done, err := e.begin(); err == nil {
		defer done()
	} else if e.st == nil {
		e.st = NewState()
	}
	return e.pendingCount()
}

// fullHousekeeping は、全体の突き合わせのときの片付けです（外した項目の中身・期限切れ・やめた PC のキュー・PC の一覧の時刻）。
func (e *Engine) fullHousekeeping(items []domain.SyncItem) error {
	if err := e.expireOld(); err != nil {
		return err
	}
	if err := e.cleanupQueues(); err != nil {
		return err
	}
	if e.HoldForUpdate && !e.noticeEnsured {
		// 自動アップデートを持たない版で加わった PC の保管庫にも、印の場所の変更の知らせを足す（POL-0144）。
		// 足せなくても、30 秒ごとの読み直しで 1 分以内を守る（POL-0140）。
		if err := e.notices().EnsureTopicAndBucketNotification(); err != nil {
			e.warn(fmt.Errorf("求める版の印の変更の知らせを足せません（30 秒ごとに読み直します）：%w", err))
		} else {
			e.noticeEnsured = true
		}
	}
	e.st.LastFull = e.Clock.Now()
	return e.touchDeviceRecord()
}

// expireOld は、消してから 30 日を過ぎた消す前の版と消した印を保管庫から消します（INV-0107・AC-0004-03）。
func (e *Engine) expireOld() error {
	now := e.Clock.Now()
	e.st.LastExpiry = now
	keys, err := e.Vault.List(prefixBackup)
	if err != nil {
		return err
	}
	for _, k := range keys {
		obj, err := e.Vault.Get(k)
		if err != nil {
			continue
		}
		var b backupRecord
		if err := e.openJSON(obj.Data, &b); err != nil {
			continue
		}
		if now.Sub(b.DeletedAt) > domain.Retention {
			if err := e.ensureNotRemovedForWrite(); err != nil {
				return err
			}
			if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
	}
	fkeys, err := e.Vault.List(prefixConfig)
	if err != nil {
		return err
	}
	for _, k := range fkeys {
		obj, err := e.Vault.Get(k)
		if err != nil {
			continue
		}
		var env envelope
		if err := e.openJSON(obj.Data, &env); err != nil {
			continue
		}
		if !env.Exists && now.Sub(env.DeletedAt) > domain.Retention {
			if err := e.ensureNotRemovedForWrite(); err != nil {
				return err
			}
			if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
		}
	}
	return nil
}

// Restore は、消したファイルを戻します（REQ-0004・INV-0108）。
func (e *Engine) Restore(rawName string) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	if e.st.Membership.State != domain.Joined {
		return ErrNotJoined
	}
	if err := e.refuse(); err != nil {
		return err
	}
	name := domain.ItemName(rawName)
	items, err := e.items()
	if err != nil {
		return err
	}
	var item *domain.SyncItem
	for i := range items {
		if domain.ItemName(items[i].Name) == name {
			item = &items[i]
		}
	}
	if item == nil || string(item.State) == "removed" {
		return fmt.Errorf("%s は%w", name, ErrItemRemoved)
	}
	if string(item.State) == "invalid" {
		return fmt.Errorf("%s の記載の形が誤っているので戻せません。tomonari item add %s で直してください", name, name)
	}
	rf := e.replica(domain.ConfigFile, name)
	if rf.State == domain.Stopped {
		return fmt.Errorf("%s は%w", name, ErrStopped)
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	now := e.Clock.Now()
	keys, err := e.Vault.List(e.backupPrefix(name))
	if err != nil {
		return err
	}
	var backups []domain.DeletedBackup
	for _, k := range keys {
		obj, err := e.Vault.Get(k)
		if errors.Is(err, domain.ErrOffline) {
			return err // 読めていないだけなので、「戻せる版が無い」とは言わない
		}
		if err != nil {
			continue
		}
		var b backupRecord
		if err := e.openJSON(obj.Data, &b); err != nil {
			continue
		}
		backups = append(backups, domain.DeletedBackup{Item: name, DeletedAt: b.DeletedAt, Content: b.Content, State: domain.Kept, Key: k})
	}
	best, ok := domain.LatestRestorable(backups, now)
	if !ok {
		if len(backups) > 0 {
			return fmt.Errorf("%s：%w", name, ErrExpired)
		}
		return fmt.Errorf("%s：%w", name, ErrNoBackup)
	}
	t := target{kind: domain.ConfigFile, name: name}
	for _, l := range item.Locations {
		t.locs = append(t.locs, string(l))
	}
	locals, _, err := e.observe(t.locs, false)
	if err != nil {
		return err
	}
	vs, err := e.getVault(t.kind, t.name)
	if err != nil {
		return err
	}
	h := hashOf(best.Content)
	differs := vs.env.Exists && vs.side.Hash != h
	for _, ls := range locals {
		if ls.exists && ls.hash != h {
			differs = true
		}
	}
	if differs {
		// 作り直されていて中身が違う：止めて選ばせる。消す前の版は残す（INV-0108）。
		extra := []domain.FileVersion{{ID: domain.VersionID(true, h), Place: PlaceBackup, Exists: true, Content: best.Content, At: best.DeletedAt}}
		if err := e.stopWith(t, rf, locals, vs, extra); err != nil {
			return err
		}
		return fmt.Errorf("%s：%w", name, ErrRestoreConflict)
	}
	ver, err := e.putEnvelope(t, envelope{Kind: t.kind, Name: t.name, Exists: true, Content: best.Content}, vs)
	if err != nil {
		return err
	}
	e.setBase(rf, ver, true, best.Content)
	rf.State = domain.Syncing
	rf.LocalChanged = false
	rf.LocalDeleted = time.Time{}
	delete(e.st.Queue, replicaKey(t.kind, t.name))
	_ = e.save()
	if err := e.writeLocals(rf, locals, true, best.Content); err != nil {
		return err
	}
	// 戻せたら、その項目の消す前の版をすべて消す（消した印は版で置き換わった）。
	for _, b := range backups {
		if err := e.Vault.Delete(b.Key); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return nil
}

// reconcileRejoinDeleted は、加え直す前に手元で消していたファイルを判定します（INV-0121）。
func (e *Engine) reconcileRejoinDeleted(t target, rf *domain.ReplicaFile, locals []localState) error {
	vs, err := e.getVault(t.kind, t.name)
	if err != nil {
		return err
	}
	rf.RejoinDeleted = false
	anyLocal := false
	for _, ls := range locals {
		if ls.exists {
			anyLocal = true
		}
	}
	if vs.env.Exists && !anyLocal {
		return e.stop(t, rf, locals, vs, true)
	}
	return e.reconcileOnce(t, true)
}
