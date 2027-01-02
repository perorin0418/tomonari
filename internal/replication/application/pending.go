package application

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// pendingNoticeAfter は、選び待ちを画面でも端末でも見せていないときに、通知を頼むまでの時間です（POL-0110）。
const pendingNoticeAfter = 60 * time.Second

// PendingSide は、選び待ちで見せる、置き場所か共有の中身の 1 つです。
type PendingSide struct {
	Location string // 置き場所（共有の中身なら空）
	Exists   bool
	Content  []byte
	At       time.Time // 更新時刻（この PC の時計での表示用。分からなければゼロ）
	Maker    string    // 共有の中身を作った PC の名前
}

// PendingItem は、選び待ちの項目です。
type PendingItem struct {
	Name     domain.ItemName
	Reason   domain.PendingReason
	Locals   []PendingSide
	Shared   PendingSide
	SharedOK bool   // 共有の中身を読めた（つながっていないときは false）
	Token    string // 見せた版の識別。選ぶときに添える（変わっていれば見せ直す）
	// Folder は、フォルダーの項目の選び待ちです（ファイルの項目なら nil）。
	Folder *PendingFolder
}

// WaitingItem は、まだ保管庫と比べていない項目と、その理由の文です。
type WaitingItem struct {
	Name   domain.ItemName
	Reason string
	// Stuck は、待っていても比べられるようにならないこと（読めないファイル・形の誤り）です。画面と端末はこれを待ちません。
	Stuck bool
}

// PendingReport は、選び待ちを問う口の答えです。どちらも空なら、違いはありません（POL-0110）。
type PendingReport struct {
	Items   []PendingItem
	Waiting []WaitingItem
	// TimedOut は、比べ終わらないまま、待つのをやめたことです。
	TimedOut bool
}

// Choice は、選び待ちで利用者が選んだものです。
type Choice struct {
	Shared   bool   // 共有の中身を使う
	Location string // 手元のこの置き場所の中身を使う
	Token    string // 見ていた PendingItem の Token（空なら、最後に見せた版と比べる。一度も見せていなければ確かめない）
	// Overwrite は、共有の中身がまだ届いていないときに、ほかの PC に残っている中身を置き換えて戻せなくなることを、
	// 利用者が承知したことです（AC-0009-42）。
	Overwrite bool
}

// NotSeen は、共有の中身を見ていないことを表す Choice の Token です。
const NotSeen = "-"

// 選ぶ操作を断る誤り（INV-0127・REQ-0009-06）。
var (
	ErrNotPending   = errors.New("選び待ちではありません。もう選んだか、同じ中身になっています")
	ErrNotShown     = errors.New("示していない版です。tomonari pending で、選べるものを確かめてください")
	ErrPendingStale = errors.New("見た後に中身が変わったか、共有の中身をまだ見ていません。もう一度見てから選んでください")
	ErrNotArrived   = errors.New("共有の中身がまだ届いていないので、選べません。中身を持っている PC がつながるまで待つか、この PC の中身を選んでください")
	ErrNeedsConfirm = errors.New("共有の中身がまだ届いていません。この PC の中身を使うと、ほかの PC に残っている中身を置き換え、置き換えた中身は戻せません")
	ErrChoiceOnline = errors.New("保管庫につながっていないので、共有の中身と比べられません。つながってから選んでください（選び待ちのまま残っています）")
)

// Seen は、見せた選び待ちの項目と、そのとき見せた版の識別です。
type Seen struct {
	Name  domain.ItemName
	Token string // 共有の中身を見せられなかったときは空
}

// Seen は、この項目を見せたことを覚えさせる値です。
func (p PendingItem) Seen() Seen { return Seen{Name: p.Name, Token: p.Token} }

func (e *Engine) sharedSide(v vaultSide) PendingSide {
	s := PendingSide{Exists: v.Exists, Content: v.env.Content, Maker: v.Maker}
	if v.At.Unix() > 0 {
		s.At = v.At.Add(e.st.Skew)
	}
	return s
}

func pendingToken(v vaultSide, locals []localState) string {
	return hashOf([]byte(v.tag + "\n" + localsID(locals)))[:16]
}

func (e *Engine) pendingItem(rf *domain.ReplicaFile, t target) (PendingItem, error) {
	it := PendingItem{Name: rf.Name, Reason: rf.Pending.Reason}
	locals, err := e.observe(t.locs)
	if err != nil {
		return it, err
	}
	for _, ls := range locals {
		b, err := e.contentOf(ls)
		if err != nil {
			return it, err
		}
		it.Locals = append(it.Locals, PendingSide{Location: ls.loc, Exists: ls.exists, Content: b, At: ls.mod})
	}
	if e.cutOff() {
		return it, nil // つながっていない：応答を待たずに、手元の側だけを見せる
	}
	v, err := e.getVault(t.kind, t.name)
	if errors.Is(err, domain.ErrOffline) {
		return it, nil
	}
	if err != nil {
		return it, err
	}
	it.Shared, it.SharedOK, it.Token = e.sharedSide(v), true, pendingToken(v, locals)
	return it, nil
}

// PendingChoices は、選び待ちの項目と、まだ比べていない項目を返します（REL-0005 の公開の口）。
func (e *Engine) PendingChoices() (PendingReport, error) {
	done, err := e.begin()
	if err != nil {
		return PendingReport{}, err
	}
	defer done()
	return e.pendingReport()
}

// pendingReport は、PendingChoices の中身です（状態のロックと保存は、呼ぶ側がします）。
func (e *Engine) pendingReport() (PendingReport, error) {
	var rep PendingReport
	if e.st.Membership.State != domain.Joined || e.Cipher == nil {
		return rep, nil
	}
	items, err := e.items()
	if err != nil {
		return rep, err
	}
	for _, it := range items {
		t := configTarget(it)
		if string(it.State) == "removed" || len(t.locs) == 0 {
			continue
		}
		rf := e.st.Replicas[replicaKey(t.kind, t.name)]
		if string(it.State) == "invalid" {
			if e.uncompared(rf, t) {
				rep.Waiting = append(rep.Waiting, WaitingItem{Name: t.name, Reason: "項目の記載の形が誤っているので、比べられません", Stuck: true})
			}
			continue
		}
		if rf != nil && rf.Pending != nil {
			p, err := e.pendingItem(rf, t)
			if isLocalRead(err) {
				rep.Waiting = append(rep.Waiting, WaitingItem{Name: t.name, Reason: "ファイルを読めません：" + err.Error(), Stuck: true})
				continue
			}
			if err != nil { // この項目だけ：ほかの選び待ちは選べる
				rep.Waiting = append(rep.Waiting, WaitingItem{Name: t.name, Reason: "保管庫の中身と比べられません：" + err.Error(), Stuck: true})
				continue
			}
			rep.Items = append(rep.Items, p)
			if !e.uncompared(rf, t) {
				continue
			}
		}
		if why, bad := e.st.Unreadable[string(t.name)]; bad {
			rep.Waiting = append(rep.Waiting, WaitingItem{Name: t.name, Reason: "ファイルを読めません：" + why, Stuck: true})
		} else if why, bad := e.st.Broken[string(t.name)]; bad {
			rep.Waiting = append(rep.Waiting, WaitingItem{Name: t.name, Reason: "保管庫の中身と比べられません：" + why, Stuck: true})
		} else if e.uncompared(rf, t) {
			rep.Waiting = append(rep.Waiting, WaitingItem{Name: t.name, Reason: e.waitReason()})
		}
	}
	e.pendingFolders(&rep)
	sort.Slice(rep.Items, func(i, j int) bool { return rep.Items[i].Name < rep.Items[j].Name })
	return rep, nil
}

func (e *Engine) uncompared(rf *domain.ReplicaFile, t target) bool {
	if rf == nil {
		return true
	}
	for _, l := range t.locs {
		if p := rf.Places[l]; p == nil || !p.Compared {
			return true
		}
	}
	return false
}

func (e *Engine) waitReason() string {
	switch {
	case e.DaemonRunning != nil && !e.DaemonRunning():
		return "常駐が動いていない"
	case e.st.Gate.Held:
		return e.st.Gate.Why()
	case e.cutOff():
		return e.st.Link.Text
	}
	return "保管庫の中身と比べているところ"
}

// MarkPendingShown は、選び待ちの一覧を画面か端末で見せたことを覚えます。見せた項目は、通知を頼みません（POL-0110）。
func (e *Engine) MarkPendingShown(seen ...Seen) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	for _, s := range seen {
		if rf := e.st.Replicas[replicaKey(domain.ConfigFile, s.Name)]; rf != nil && rf.Pending != nil {
			rf.Pending.Shown, rf.Pending.Token = true, s.Token
		}
		if f := e.st.Folders[s.Name]; f != nil && f.Choice != nil {
			f.Choice.Shown, f.Choice.Token = true, s.Token
			e.st.touchFolder(s.Name)
		}
	}
	return nil
}

// noticePending は、見せないまま 60 秒たった選び待ちについて、1 回だけ通知を頼みます。
func (e *Engine) noticePending() {
	for _, rf := range e.st.Replicas {
		p := rf.Pending
		if p == nil || p.Shown || p.Noticed || rf.State != domain.AwaitingChoice || e.now().Sub(p.Since) < pendingNoticeAfter {
			continue
		}
		p.Noticed = true
		_ = e.save()
		e.events().PendingChoiceNoticeRequested(domain.PendingChoiceNoticeRequested{Item: rf.Name})
	}
	for _, f := range e.folderList() {
		c := f.Choice
		if c == nil || c.Shown || c.Noticed || f.State != domain.AwaitingChoice || e.now().Sub(c.Since) < pendingNoticeAfter {
			continue
		}
		c.Noticed = true
		e.st.touchFolder(f.Item)
		_ = e.save()
		e.events().PendingChoiceNoticeRequested(domain.PendingChoiceNoticeRequested{Item: f.Item})
	}
}

// Choose は、選び待ちの項目で、利用者が選んだものを使います（INV-0127・REQ-0009-05）。
func (e *Engine) Choose(name domain.ItemName, c Choice) error {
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
	if f := e.st.Folders[name]; f != nil && !f.Removed {
		return e.chooseFolder(name, c)
	}
	it, err := e.listedItem(name)
	if err != nil {
		return err
	}
	t := configTarget(it)
	rf := e.replica(t.kind, t.name)
	e.syncPlaces(rf, t.locs)
	if rf.Pending == nil {
		return fmt.Errorf("%s は%w", name, ErrNotPending)
	}
	locals, err := e.observe(t.locs)
	if err != nil {
		return err
	}
	v, err := e.getVault(t.kind, t.name)
	if errors.Is(err, domain.ErrOffline) {
		return ErrChoiceOnline
	}
	if err != nil {
		return err
	}
	if c.Token == "" && rf.Pending.Shown {
		if c.Token = rf.Pending.Token; c.Token == "" {
			return ErrPendingStale // 見せたときは、共有の中身を見せられなかった
		}
	}
	if c.Token != "" && c.Token != pendingToken(v, locals) {
		return ErrPendingStale
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return err
	}
	notArrived := !v.Known && rf.Pending.Reason == domain.PendingNotArrived
	if c.Shared {
		if notArrived {
			return ErrNotArrived
		}
		return e.chooseShared(t, rf, locals, v)
	}
	var pick *localState
	for i := range locals {
		if locals[i].loc == c.Location {
			pick = &locals[i]
		}
	}
	if pick == nil || !pick.exists { // ファイルが無いこと（消したこと）は選べない（REQ-0009-05）
		return ErrNotShown
	}
	if notArrived && !c.Overwrite {
		return ErrNeedsConfirm
	}
	content, err := e.contentOf(*pick)
	if err != nil {
		return err
	}
	win := domain.Version{Exists: pick.exists, Hash: pick.hash, At: domain.OperationTime(e.now(), v.At), Maker: e.st.Membership.Name}
	if err := e.keepOthers(rf, locals, win); err != nil {
		return err
	}
	over := v.Exists && !v.Same(win)
	err = e.deliver(t, rf, locals, v, delivery{win: win, content: content, over: over, ask: true})
	if isPrecondition(err) {
		return ErrPendingStale
	}
	if errors.Is(err, domain.ErrOffline) {
		return ErrChoiceOnline
	}
	if err != nil {
		return err
	}
	return e.chosen(rf, locals)
}

// keepOthers は、選ばれなかった手元の中身を残します。通知はしません（利用者が自分で選んだため）。
func (e *Engine) keepOthers(rf *domain.ReplicaFile, locals []localState, win domain.Version) error {
	kept := map[string]bool{}
	for _, ls := range locals {
		if !ls.exists || kept[ls.hash] || ls.version().Same(win) {
			continue
		}
		b, err := e.contentOf(ls)
		if err != nil {
			return err
		}
		kept[ls.hash] = true
		e.queueBackup(rf, BackupToSend{DeletedAt: e.now(), Content: b, Kind: keptAs(win), Maker: e.st.Membership.Name})
	}
	return nil
}

// chooseShared は、共有の中身を使います。保管庫の版も、記載の比べる時刻も変えません。
func (e *Engine) chooseShared(t target, rf *domain.ReplicaFile, locals []localState, v vaultSide) error {
	win := v.Version // 消した印か、30 日を過ぎて何も無ければ「無い」：この PC のファイルを消す
	if err := e.keepOthers(rf, locals, win); err != nil {
		return err
	}
	rf.Unsent, rf.VaultVersion, rf.Relisted = nil, v.tag, false
	e.writeLocals(rf, locals, win, v.env.Content, &win)
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		p.Vault, p.Ask, p.Compared = copyOf(win), false, true
	}
	if err := e.sendQueue(t); err != nil {
		e.warn(err) // 送り待ちに残り、常駐が送り直す
	}
	return e.chosen(rf, locals)
}

func (e *Engine) chosen(rf *domain.ReplicaFile, locals []localState) error {
	rf.ClearPending()
	_ = e.save()
	for _, ls := range locals {
		if rf.Place(ls.loc).Stale != nil {
			return fmt.Errorf("%w（%s）", domain.ErrLocalWrite, ls.loc)
		}
	}
	return nil
}

// PendingNames は、選び待ちの項目の名前です（保管庫には触れない）。
func (e *Engine) PendingNames() []domain.ItemName {
	done, err := e.begin()
	if err != nil {
		return nil
	}
	defer done()
	return e.pendingNames()
}

func (e *Engine) pendingNames() []domain.ItemName {
	var out []domain.ItemName
	for _, rf := range e.st.Replicas {
		if rf.Pending != nil {
			out = append(out, rf.Name)
		}
	}
	for _, f := range e.folderList() {
		if f.Choice != nil && f.State == domain.AwaitingChoice {
			out = append(out, f.Item)
		}
	}
	return out
}

// LastFull は、保管庫の全体といちばん新しく突き合わせた時刻です。
func (e *Engine) LastFull() time.Time {
	done, err := e.begin()
	if err != nil {
		return time.Time{}
	}
	defer done()
	return e.st.LastFull
}
