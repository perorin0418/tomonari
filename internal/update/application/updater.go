package application

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/perorin0418/tomonari/internal/update/domain"
)

// 見に行く間隔（POL-0501）。
const (
	CheckInterval = 30 * time.Minute // リリースの見回り
	RetryInterval = 10 * time.Minute // 入れ替え・資格の確かめ・印の書き込みのやり直し
)

// Config は、Updater の部品です。
type Config struct {
	Version  domain.AppVersion
	Asset    string // 自分の OS と CPU 向けの実行ファイルの名前
	Disabled bool   // 自動アップデートを止める引数を付けて起動した
	Host     Host
	Active   func() bool // いま自動アップデートを進めてよいか（同期に加わっているか。無ければ、いつも進める）。入口がつなぐ（POL-0108）
	Releases Releases
	Install  Installer
	Notifier Notifier
	Store    MemoryStore
	Now      func() time.Time
	OnError  func(error)
	Tray     bool // 知らせの案内を、端末のコマンドではなく、タスクトレイの画面の言葉で書くか
}

// Updater は、常駐の中で自動アップデートを進めます。
// OnMark は写しの見回りから呼ばれ、ネットを使わずにすぐ決めます。時間のかかる問い合わせと入れ替えは Step が行います。
type Updater struct {
	Config
	mu      sync.Mutex
	stepMu  sync.Mutex
	rollout *domain.Rollout
	hold    *domain.UpdateHold
	mem     Memory
	saved   Memory
	running domain.ReleaseDigest

	arrived    bool // 印のイベントを一度でも受けた
	mark       Mark
	required   *domain.RequiredVersion // 読めた印。無い・読めないときは nil
	markErr    error                   // 読めない理由
	markSeq    int                     // 印のイベントを受けるたびに増える
	holdNumber uint64

	releases    []domain.Release // 直前に得た一覧
	listed      bool
	askedFor    string    // 一覧を取り直そうとした印の版
	listedFor   string    // 一覧を取れたときの印の版
	needList    bool      // 上がった印の後の一覧を、まだ取れていない
	nextCheck   time.Time // 次のリリースの見回り
	nextRetry   time.Time // 次の入れ替えのやり直し
	nextConfirm time.Time
	raise       bool // 動いている途中で、下がった印を上げ直す
	nextRaise   time.Time
	reason      string      // held の理由の文
	failed      string      // 入れ替えに失敗した版
	notices     []string    // まだ頼んでいない通知
	aborted     bool        // 終了を頼まれて、始めた入れ替えをやめた
	stopped     bool        // 終了するので、起動し直さずに終わる
	closing     atomic.Bool // 常駐を終えるところ（mu を待たずに立てる）
	paused      bool        // 同期に加わっていないので、止めている
	qmu         sync.Mutex  // quit と asking を守る（同期が止まるのを待つ間も終了の頼みを受けられるよう、mu と分ける）
	quit        bool        // 終了の頼みを受けた：置き換えても起動し直さない
	asking      bool        // 起動し直しを頼むところか、頼み終えた
	saveFailed  time.Time   // 覚えを書けない誤りを、最後に知らせた時刻

	done chan struct{}
}

// New は、PC の中の覚えを読んで、動き出したときの Updater を作ります。
func New(c Config) (*Updater, error) {
	mem, err := c.Store.Load()
	if err != nil {
		return nil, err
	}
	u := &Updater{Config: c, rollout: domain.NewRollout(), hold: domain.NewUpdateHold(), mem: mem, saved: mem.clone(), done: make(chan struct{})}
	if u.running, err = c.Install.Running(); err != nil {
		return nil, fmt.Errorf("今の実行ファイルを読めません：%w", err)
	}
	if r := mem.Replaced; r.Digest == u.running.String() && r.Version == c.Version.String() {
		u.mem.Qualified = r // 入れ替える前に確かめた結果を引き継ぐ（INV-0501）
	}
	if f := mem.Failed.version(); f != nil && !f.Blocks(c.Version) {
		u.mem.Failed = nil // 失敗した版以上に入れ替わった（INV-0508）
	}
	if saw := mem.UnknownFormat; saw != "" && domain.ParseVersion(saw).OlderThan(c.Version) {
		u.mem.UnknownFormat = "" // 新しい版に入れ替わった（REQ-0007-10）
	}
	if c.Disabled {
		u.move(u.rollout.StartDisabled())
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.save()
	return u, nil
}

// Done は、入れ替えて起動し直すために常駐を終える合図です。
func (u *Updater) Done() <-chan struct{} { return u.done }

// State は、入れ替えの進み具合の状態です。
func (u *Updater) State() domain.RolloutState {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.rollout.State()
}

func (u *Updater) report(err error) {
	if err != nil && u.OnError != nil {
		u.OnError(err)
	}
}

// OnMark は、写しの RequiredVersionChanged を受けます（POL-0502）。
func (u *Updater) OnMark(ev MarkEvent) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.holdNumber = ev.HoldNumber
	if ev.Recheck {
		// 写しは自分で停止に入っている。理由の文も渡し直す（INV-0510）。
		u.hold.ObserveSelfHold()
		if u.rollout.State() == domain.Running {
			u.move(u.rollout.Reconfirm())
		}
	}
	u.setMark(ev.Mark)
	u.follow()
	if u.aborted && !u.maySync() {
		u.report(u.Host.RequestHold(u.rollout.RefuseReason())) // 解いた後に、上がった印が届いた：古い版のまま書かせない（INV-0502）
	}
}

// maySync は、今の印のもとで、この版のまま同期してよいかです。
func (u *Updater) maySync() bool {
	switch u.judge() {
	case domain.VerdictSame, domain.VerdictRaise, domain.VerdictUnqualified:
		return true
	}
	return false
}

// giveUp は、まだ置き換えていない入れ替えをやめて終わるときに、自分が頼んだ停止を戻します。印より古ければ戻しません。
func (u *Updater) giveUp() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.aborted = true
	if u.maySync() {
		u.report(u.Host.RequestRelease(u.holdNumber))
	}
}

// stopWithoutRestart は、起動し直さずに終わることを覚えます（残る様子を「起動し直している」にしないため）。
func (u *Updater) stopWithoutRestart() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.stopped = true
	u.save()
}

func (u *Updater) setMark(m Mark) {
	u.arrived = true
	u.mark = m
	u.markSeq++
	if !m.Known {
		return // 読めていない：前に読めた印を残し、入れ替える先を選ぶのに使う
	}
	u.required, u.markErr = nil, nil
	if !m.Present {
		return
	}
	r, err := domain.ParseRequiredVersion(m.Data)
	if err != nil {
		u.markErr = err
		return
	}
	u.required = &r
	u.mem.LastReadable = r.Version.String()
}

func (u *Updater) olderThanMark() bool {
	return u.required != nil && u.Version.OlderThan(u.required.Version)
}

// follow は、今の印に合わせて、ネットを使わずに決められるところまで進めます。mu を取って呼びます。
func (u *Updater) follow() {
	switch u.rollout.State() {
	case domain.Confirming:
		u.settle()
	case domain.Running:
		u.compareRunning()
	case domain.Held:
		if errors.Is(u.markErr, domain.ErrUnknownMarkFormat) {
			u.mem.UnknownFormat = u.Version.String() // 理由は変えずに、読んだことだけを覚える
		}
		if u.olderThanMark() && u.rollout.Cause() == domain.CauseUnknownFormat {
			u.move(u.rollout.ChangeCause(domain.CauseOlder))
			u.reason = u.olderReason()
		}
	}
	if u.rollout.State() == domain.Held && u.olderThanMark() && u.askedFor != u.required.Version.String() {
		u.nextCheck = time.Time{} // 印が上がった：一覧を 1 回取り直して、すぐに入れ替えに進む（POL-0502）
	}
	u.sync()
}

func (u *Updater) olderReason() string {
	return fmt.Sprintf("求める版の印（%s）より古い", u.required.Version)
}

// judge は、今の様子を印と比べます。
func (u *Updater) judge() domain.Verdict {
	return domain.Situation{
		Version: u.Version, MarkKnown: u.mark.Known, Required: u.required, MarkErr: u.markErr, SawUnknownFormat: u.mem.UnknownFormat != "",
		Qualification: u.qualification(), Failed: u.mem.Failed.version(),
	}.Judge()
}

// move は、進み具合を移します。移れないのは手順の誤りなので、知らせます。
func (u *Updater) move(err error) { u.report(err) }

// settle は、confirming から、ネットを使わずに決められるなら決めます。決められなければ、Step の確かめに回します。
func (u *Updater) settle() {
	if !u.arrived {
		return
	}
	u.nextConfirm, u.raise = time.Time{}, false
	switch u.judge() {
	case domain.VerdictFailed: // 起動し直しても解かない
		u.move(u.rollout.StartHeld(domain.CauseFailed))
		u.reason, u.failed = u.mem.Failed.text(), u.mem.Failed.Version
	case domain.VerdictNoMark:
		why := domain.ErrNoVault
		if u.mark.ReadFailed {
			why = domain.ErrMarkRead
		}
		u.move(u.rollout.KeepConfirming(why.Error()))
	case domain.VerdictUnknownFormat:
		u.move(u.rollout.StartHeld(domain.CauseUnknownFormat))
		u.holdUnknownFormat()
	case domain.VerdictCorrupt:
		u.move(u.rollout.KeepConfirming(u.markErr.Error()))
	case domain.VerdictOlder:
		u.move(u.rollout.StartHeld(domain.CauseOlder))
		u.reason = u.olderReason()
	case domain.VerdictSame, domain.VerdictUnqualified:
		u.move(u.rollout.StartRunning())
	}
}

// holdUnknownFormat は、知らない新しい形の印を読んで止まったことを、起動し直しても失わないよう覚えます。
func (u *Updater) holdUnknownFormat() {
	u.reason = domain.ErrUnknownMarkFormat.Error()
	u.mem.UnknownFormat = u.Version.String()
}

// version は、失敗した版の覚えを、比べる形にします。
func (f *Failure) version() *domain.FailedVersion {
	if f == nil {
		return nil
	}
	return &domain.FailedVersion{Version: domain.ParseVersion(f.Version), Withdrawn: f.Withdrawn}
}

func (f *Failure) text() string {
	if f.Withdrawn {
		return domain.ErrWithdrawn.Error()
	}
	return f.Reason
}

// compareRunning は、同期を続けたまま、変わった印と比べます（INV-0503）。
func (u *Updater) compareRunning() {
	u.raise = false
	switch u.judge() {
	case domain.VerdictUnknownFormat:
		u.move(u.rollout.HoldForMark(domain.CauseUnknownFormat))
		u.holdUnknownFormat()
		u.nextCheck = time.Time{}
	case domain.VerdictOlder:
		u.move(u.rollout.HoldForMark(domain.CauseOlder))
		u.reason = u.olderReason()
	case domain.VerdictRaise:
		u.raise, u.nextRaise = true, time.Time{}
	case domain.VerdictSame, domain.VerdictUnqualified:
	default:
		u.move(u.rollout.Reconfirm())
		u.settle()
	}
}

// qualification は、版の形か、覚えている結果から分かる資格です。覚えが使えなければ Unknown です。
func (u *Updater) qualification() domain.Qualification {
	if q := domain.QualifyByForm(u.Version); q != domain.Unknown {
		return q
	}
	c := u.mem.Qualified
	if c.Digest != u.running.String() || c.Version != u.Version.String() {
		return domain.Unknown
	}
	if c.Result == domain.Qualified && u.listed {
		if _, ok := domain.FindRelease(u.releases, u.Version); !ok {
			return domain.Unknown // 自分の版が一覧から消えていた
		}
	}
	return c.Result
}

// sync は、Rollout の状態に合わせて写しに停止を頼むか、解くよう頼みます（INV-0510）。mu を取って呼びます。
func (u *Updater) sync() {
	u.report(u.syncHold())
	u.save()
}

func (u *Updater) syncHold() error {
	if !u.arrived && !u.rollout.StopsSync() {
		return nil // 最初のイベントを受けるまでは、写しが自分で止まっている
	}
	var err error
	if u.rollout.StopsSync() {
		if why := u.rollout.RefuseReason(); u.arrived && u.hold.RequestHold(why) {
			err = u.Host.RequestHold(why)
		}
	} else if u.hold.RequestRelease() {
		err = u.Host.RequestRelease(u.holdNumber)
	}
	if err != nil {
		u.hold.MarkUnsent() // 伝えられなかった：次の Step で頼み直す
	}
	return err
}

func (u *Updater) save() {
	st := u.status()
	st.At = u.mem.Status.At
	if st != u.mem.Status {
		st.At = u.Now()
	}
	u.mem.Status = st
	if reflect.DeepEqual(u.mem, u.saved) {
		return
	}
	m := u.mem.clone()
	if err := u.Store.Save(m); err != nil {
		if now := u.Now(); u.saveFailed.IsZero() || now.Sub(u.saveFailed) >= RetryInterval {
			u.saveFailed = now // 次の Step でも書き直すので、同じ誤りは間を空けて知らせる
			u.report(fmt.Errorf("自動アップデートの覚えを書けません：%w", err))
		}
		return
	}
	u.saveFailed = time.Time{}
	u.saved = m
}

func (u *Updater) status() Status {
	s := Status{Version: u.Version.String()}
	switch {
	case u.required != nil:
		s.Mark = u.required.Version.String()
	case u.markErr != nil:
		s.Mark = u.markErr.Error()
	case u.mark.Known:
		s.Mark = "まだ無い"
	default:
		s.Mark = "まだ読めていない"
	}
	if st := u.rollout.State(); u.paused || !u.active() && st != domain.Restarting && st != domain.Restarted {
		s.Progress = NotJoinedProgress
		if u.Disabled {
			s.Note = "自動アップデートを止めて動かしているので、加わっても入れ替えない" // INV-0506
		}
		return s
	}
	switch u.rollout.State() {
	case domain.Confirming:
		s.Progress = "確かめている"
		s.Reason = u.rollout.RefuseReason()
	case domain.Running:
		s.Progress = "同期している"
		s.Note = u.qualification().Label()
	case domain.Held:
		s.Progress = "入れ替え待ちで止めている"
		s.Reason = u.reason
		if u.rollout.Cause() == domain.CauseFailed {
			s.Failed = u.failed
		}
	case domain.Disabled:
		s.Progress = "自動アップデートを止めて動いている"
		s.Note = "自動アップデートを止めて動いている（ほかの PC と版が混ざりうる）"
	case domain.Restarting, domain.Restarted:
		s.Progress = "起動し直している"
		s.Reason = u.rollout.RefuseReason()
		if u.stopped {
			s.Progress, s.Reason = "終了するので起動し直していない", ""
		}
	}
	return s
}

func (u *Updater) active() bool { return u.Active == nil || u.Active() }

// Status は、今の様子です。
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status()
}

// Step は、時刻の来た仕事（資格の確かめ・印の書き込み・リリースの見回り・入れ替え）を行います。
func (u *Updater) Step() {
	u.stepMu.Lock()
	defer u.stepMu.Unlock()
	defer u.notify()
	if u.pause() {
		return
	}
	// 確かめ終えたら続けて見回りに進めるよう、仕事が無くなるまで続ける（同じ仕事を繰り返さないよう、時刻を先に進める）。
	for i := 0; i < 4; i++ {
		if !u.stepOnce() {
			return
		}
	}
}

// pause は、同期に加わっていなければ、進み具合と停止の頼みを捨てて止めます。加わったら、新しい進み具合を確かめから始めます。
// Step は 1 つずつ動くので、実行ファイルの置き換えの途中なら、済むか元に戻すまで終わってからここに来ます（REQ-0010-11）。
func (u *Updater) pause() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	joined := u.active() // 写しは、加わった様子にしてから印を渡すので、ここで捨てた後に印が届く
	if joined {
		u.paused = false
		return false
	}
	if u.rollout.State() == domain.Restarting || u.rollout.State() == domain.Restarted {
		return true // 起動し直すところ
	}
	if !u.paused || u.arrived {
		u.rollout, u.hold = domain.NewRollout(), domain.NewUpdateHold()
		if u.Disabled {
			u.move(u.rollout.StartDisabled())
		}
		u.arrived, u.mark, u.required, u.markErr, u.raise = false, Mark{}, nil, nil, false
		u.markSeq++
		u.reason, u.notices, u.askedFor = "", nil, ""
		u.nextCheck, u.nextRetry, u.nextConfirm = time.Time{}, time.Time{}, time.Time{}
	}
	u.paused = true
	u.save()
	return true
}

func (u *Updater) stepOnce() bool {
	u.mu.Lock()
	u.sync() // 前に伝えられなかった頼みを出し直す
	now := u.Now()
	st := u.rollout.State()
	switch {
	case !u.arrived:
	case st == domain.Confirming && u.mark.Known && !now.Before(u.nextConfirm):
		u.nextConfirm = now.Add(RetryInterval)
		u.mu.Unlock()
		u.confirm()
		return true
	case st == domain.Running && u.raise && !now.Before(u.nextRaise):
		if u.judge() != domain.VerdictRaise {
			u.raise = false // やり直しを待つ間に、自分の版が取り下げられた：資格の無い版で上げ直さない（INV-0501）
			u.mu.Unlock()
			return true
		}
		u.nextRaise = now.Add(10 * time.Second)
		base, seq := u.mark, u.markSeq
		u.mu.Unlock()
		u.report(u.writeOwnMark(base, seq))
		return true
	case (st == domain.Running || st == domain.Held) && !now.Before(u.nextCheck):
		u.nextCheck = now.Add(CheckInterval)
		u.mu.Unlock()
		u.check()
		return true
	case st == domain.Held && !now.Before(u.nextRetry):
		u.nextRetry = now.Add(RetryInterval)
		refetch := u.needList
		u.mu.Unlock()
		if refetch {
			u.check()
		} else {
			u.replace()
		}
		return true
	}
	u.mu.Unlock()
	return false
}

// confirm は、資格を確かめ、資格があれば印を自分の版にしてから同期を始めます（INV-0503・INV-0509）。
func (u *Updater) confirm() {
	u.mu.Lock()
	corrupt := u.markErr != nil
	if corrupt {
		if !domain.MayRestoreMark(u.Version, u.mem.LastReadable) {
			u.mu.Unlock()
			return // 置き直してよいのは、壊れる前に読んだ印以上の PC だけ
		}
	}
	q := u.qualification()
	seq := u.markSeq
	u.mu.Unlock()

	var err error
	if q == domain.Unknown {
		if _, err = u.fetch(); err == nil {
			u.mu.Lock()
			q = u.qualification()
			u.mu.Unlock()
		}
	}
	u.mu.Lock()
	if u.rollout.State() != domain.Confirming || u.markSeq != seq {
		u.nextConfirm = time.Time{} // 確かめている間に印が変わった：待たずに比べ直す
		u.mu.Unlock()
		return
	}
	switch {
	case err != nil:
		if !corrupt {
			u.move(u.rollout.KeepConfirming(waitingFor(err)))
		}
	case q != domain.Qualified:
		if !corrupt {
			u.move(u.rollout.StartRunning())
		}
	default:
		base := u.mark
		u.mu.Unlock()
		if err := u.writeOwnMark(base, seq); err != nil {
			u.mu.Lock()
			if u.rollout.State() == domain.Confirming && !corrupt {
				u.move(u.rollout.KeepConfirming(waitingFor(err)))
			}
			u.sync()
			u.mu.Unlock()
			if !errors.Is(err, domain.ErrNoVault) {
				u.report(err)
			}
		}
		return
	}
	u.sync()
	u.mu.Unlock()
}

func waitingFor(err error) string {
	for _, known := range []error{domain.ErrRateLimit, domain.ErrNoGitHub, domain.ErrNoVault} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return domain.ErrVaultWrite.Error()
}

// writeOwnMark は、上げてよいと決めたときに見ていた印（base・seq）から変わっていなければ、求める版の印を自分の版にします。
// 外れたら、読み直した印と比べ直します。base をここで取り直すと、決めた後に届いた新しい印を下げてしまいます（INV-0501）。
func (u *Updater) writeOwnMark(base Mark, seq int) error {
	now, _, err := u.Host.WriteMark(domain.RequiredVersion{Version: u.Version}.Bytes(), base)
	if err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.markSeq != seq {
		return nil // 書いている間に、もっと新しい知らせを受けて比べ終えている
	}
	u.setMark(now)
	u.follow()
	return nil
}

// fetch は、リリースの一覧を取り直します。自分の版が消えていれば、資格の覚えを捨てます。
func (u *Updater) fetch() ([]domain.Release, error) {
	rs, err := u.Releases.List()
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.releases, u.listed, u.needList = rs, true, false
	if _, ok := domain.FindRelease(rs, u.Version); !ok {
		if u.mem.Qualified.Result == domain.Qualified {
			u.mem.Qualified = Checked{}
		}
	} else if u.mem.Qualified.Result == domain.NotInRelease {
		u.mem.Qualified = Checked{} // 取り下げた版が、また公開された：確かめ直す
	}
	if _, ok := domain.FindRelease(rs, domain.ParseVersion(u.mem.Replaced.Version)); !ok {
		u.mem.Replaced = Checked{} // 取り下げられた版で起動し直したときに、資格を引き継がない
	}
	if u.qualification() == domain.Unknown {
		// 印と同じ版なら確かめずに同期を始めるので、一覧を得たついでに確かめて、状態に示せるようにする（REQ-0007-08）。
		u.mem.Qualified = Checked{Version: u.Version.String(), Digest: u.running.String(), Result: domain.Qualify(rs, u.Version, u.Asset, u.running)}
	}
	if f := u.mem.Failed; f != nil {
		_, ok := domain.FindRelease(rs, domain.ParseVersion(f.Version))
		f.Withdrawn = !ok
		if u.rollout.State() == domain.Held && u.rollout.Cause() == domain.CauseFailed {
			u.reason = f.text()
		}
	}
	return rs, nil
}

// check は、リリースの見回りです（POL-0501）。
func (u *Updater) check() {
	u.mu.Lock()
	target := ""
	if u.required != nil {
		target = u.required.Version.String()
	}
	u.askedFor = target
	u.mu.Unlock()
	if _, err := u.fetch(); err != nil {
		// 見に行けなかっただけでは、入れ替えの失敗にしない（INV-0508・REQ-0007-14）。
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.rollout.State() == domain.Held {
			// 上がった印の後の一覧をまだ取れていないときだけ、10 分後に取り直す（上限で断られたら 30 分ごとの見回りまで待つ）。
			u.needList = (!u.listed || u.listedFor != target) && !errors.Is(err, domain.ErrRateLimit)
			u.nextRetry = u.Now().Add(RetryInterval)
			if u.rollout.Cause() == domain.CauseOlder && u.required != nil {
				u.reason = u.olderReason() + "（" + waitingFor(err) + "）"
			}
		}
		u.sync()
		return
	}
	u.mu.Lock()
	u.listedFor = target
	u.mu.Unlock()
	u.replace()
}

// candidate は、直前に得た一覧から、入れ替える先を選びます。mu を取って呼びます。
func (u *Updater) candidate() (domain.Release, bool) {
	return domain.PickRelease(u.releases, u.Version, domain.ReplaceFloors(u.required, u.mem.Failed.version())...)
}

// replace は、入れ替える先があれば入れ替えます（INV-0504）。
func (u *Updater) replace() {
	u.mu.Lock()
	st := u.rollout.State()
	if !u.listed || st != domain.Running && st != domain.Held {
		u.mu.Unlock()
		return
	}
	u.nextRetry = u.Now().Add(RetryInterval)
	rel, ok := u.candidate()
	if !ok {
		defer u.mu.Unlock()
		if st == domain.Running {
			u.move(u.rollout.CheckRelease())
		} else if f := u.mem.Failed; f != nil && f.Withdrawn {
			u.reason = f.text()
		} else if u.olderThanMark() && u.listedFor == u.required.Version.String() {
			u.failLocked(u.required.Version, domain.ErrNoRelease)
		}
		u.sync()
		return
	}
	u.mu.Unlock()

	err := u.prepare(rel)
	u.mu.Lock()
	if u.closing.Load() || !u.active() {
		u.mu.Unlock()
		u.Install.Discard()
		return // 加わっていない・常駐が終わるところ：名前を付け替えている途中で終わらないよう始めず、失敗ともしない
	}
	u.mu.Unlock()
	if err != nil {
		u.fail(rel.Version, err)
		return
	}
	u.mu.Lock()
	again, ok := u.candidate()
	st = u.rollout.State()
	if st != domain.Running && st != domain.Held || !ok || again.Version.Compare(rel.Version) != 0 {
		// 取ってきている間に、つながり直した・印が上がった：今の様子で選び直す。
		u.nextRetry = time.Time{}
		if st == domain.Running || st == domain.Confirming {
			u.nextCheck = time.Time{} // confirming なら、比べ終えてすぐに見に行く
		}
		u.mu.Unlock()
		u.Install.Discard()
		return
	}
	if u.closing.Load() || !u.active() {
		u.mu.Unlock()
		u.Install.Discard()
		return // 加わっていない・常駐が終わるところ：名前を付け替えている途中で終わらないよう、始めない
	}
	syncing := st == domain.Running
	if err := u.rollout.Replace(); err != nil {
		u.mu.Unlock()
		u.report(err)
		u.Install.Discard()
		return
	}
	u.mem.Replaced = Checked{Version: rel.Version.String(), Digest: u.staged(rel), Result: domain.Qualified}
	err = u.syncHold()
	u.save()
	u.mu.Unlock()
	if err != nil {
		u.Install.Discard()
		u.report(err)
		u.fail(rel.Version, domain.ErrReplace) // 同期を止められないうちは置き換えない
		return
	}
	if u.closing.Load() {
		u.Install.Discard() // 同期が止まるのを待つ間に、終了を頼まれた：まだ置き換えていないので、始めずに終わる
		u.stopWithoutRestart()
		if syncing { // 自分が止めた分を戻す（残すと、常駐が動いていない間、端末のコマンドを断り続ける）。前から止まっていたなら、そのまま
			u.giveUp()
		}
		return
	}
	if err := u.Install.Swap(); err != nil {
		u.Install.Discard()
		u.report(err)
		u.fail(rel.Version, domain.ErrReplace)
		return
	}
	if !u.askRestart() {
		// 終了を頼まれた：置き換えた実行ファイルは残し、起動し直さずに終わる。自分が止めた分は戻す（INV-0XFAMDYP）。
		u.stopWithoutRestart()
		if syncing {
			u.giveUp()
		}
		return
	}
	if err := u.Install.Restart(); err != nil {
		u.qmu.Lock()
		u.asking = false
		u.qmu.Unlock()
		u.report(err)
		u.report(u.Install.Rollback())
		u.fail(rel.Version, domain.ErrRestart)
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.move(u.rollout.ExitForRestart())
	u.save()
	close(u.done)
}

func (u *Updater) staged(rel domain.Release) string {
	a, _ := rel.AssetFor(u.Asset)
	d, _ := domain.ParseReleaseDigest(a.Digest)
	return d.String()
}

// prepare は、取ってきて、GitHub の値と比べ、試しに動かします。
func (u *Updater) prepare(rel domain.Release) error {
	a, ok := rel.AssetFor(u.Asset)
	if !ok {
		return domain.ErrNoAsset
	}
	want, ok := domain.ParseReleaseDigest(a.Digest)
	if !ok {
		return domain.ErrDigest
	}
	bin, err := u.Releases.Download(a)
	if err != nil {
		u.report(err)
		return domain.ErrFetch
	}
	if !want.Matches(domain.DigestOf(bin)) {
		return domain.ErrDigest
	}
	if err := u.Install.Stage(bin); err != nil {
		u.report(err)
		return domain.ErrReplace
	}
	got, err := u.Install.Trial()
	if v := domain.ParseVersion(got); err != nil || v.IsDev() || v.Compare(rel.Version) != 0 {
		u.report(err)
		u.Install.Discard()
		return domain.ErrTrial
	}
	return nil
}

func (u *Updater) fail(v domain.AppVersion, reason error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.failLocked(v, reason)
	u.sync()
}

// failLocked は、入れ替えの失敗で止め、その版について 1 回だけ通知を頼みます（INV-0505・INV-0508）。
func (u *Updater) failLocked(v domain.AppVersion, reason error) {
	if u.rollout.State() == domain.Confirming {
		// 取ってきている間につながり直した：失敗を覚えて、確かめから止める。
		u.move(u.rollout.StartHeld(domain.CauseFailed))
	}
	ev, err := u.rollout.Fail(v, reason)
	if err != nil {
		u.report(err)
		return
	}
	v = ev.Version
	u.reason, u.failed = ev.Reason.Error(), v.String()
	u.nextRetry = u.Now().Add(RetryInterval)
	if reason != domain.ErrNoRelease {
		u.mem.Failed = &Failure{Version: v.String(), Reason: ev.Reason.Error()}
	}
	for _, n := range u.mem.Notified {
		if n == v.String() {
			return
		}
	}
	u.mem.Notified = append(u.mem.Notified, v.String())
	u.save() // 通知した覚えを先に書く（通知した直後に落ちても、2 回目を出さない）
	where := "tomonari status"
	if u.Tray {
		where = "タスクトレイの tomonari の画面の「状態」"
	}
	u.notices = append(u.notices, fmt.Sprintf("%s：%s。同期を止めています。%s で確かめてください", v, ev.Reason, where))
}

// notify は、ためた通知を頼みます。同期を止めるよう頼んだ後に、ロックを放して呼びます（通知の命令が遅くても、常駐を待たせないため）。
func (u *Updater) notify() {
	u.mu.Lock()
	list := u.notices
	u.notices = nil
	u.mu.Unlock()
	for _, body := range list {
		u.report(u.Notifier.Notify("tomonari を新しい版に入れ替えられません", body))
	}
}

// Quit は、常駐でないプロセスからの終了の頼みを受けられるかを返します。受けたら、新しい入れ替えは始めず、
// 置き換えている途中なら起動し直さずに終わります。起動し直しを頼むところなら受けず、起動した常駐に任せます。
func (u *Updater) Quit() (accepted bool) {
	u.qmu.Lock()
	defer u.qmu.Unlock()
	if u.asking {
		return false
	}
	u.quit = true
	u.closing.Store(true)
	return true
}

// askRestart は、終了の頼みを受けていなければ、起動し直しを頼むところに入ります。
func (u *Updater) askRestart() bool {
	u.qmu.Lock()
	defer u.qmu.Unlock()
	u.asking = !u.quit
	return u.asking
}

// Close は、常駐を終えることを伝えます。もう置き換え始めていれば true を返すので、Step が終わるまで待ちます。
func (u *Updater) Close() (replacing bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closing.Store(true)
	return u.rollout.State() == domain.Restarting
}
