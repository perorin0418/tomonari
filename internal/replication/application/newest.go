package application

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// placeClass は、置き場所の今の中身を、覚えているそろった版と比べた結果です。
type placeClass int

const (
	same    placeClass = iota // そろった版のまま
	empty                     // そろった版が無く、ファイルも無い（写す先）
	fresh                     // そろった版が無く、ファイルがある
	changed                   // そろった版から変わった（項目の記載と除外の記載では、消したことを含む）
	stale                     // そろった版をまだ書けていない（書き直す）
	absent                    // 中身のあるそろった版があるのに、ファイルが無い（消したとはみなさない。INV-0150・POL-0151）
)

func (e *Engine) classify(rf *domain.ReplicaFile, ls localState) placeClass {
	p, v := rf.Place(ls.loc), ls.version()
	switch {
	case p.Base == nil && !ls.exists:
		return empty
	case p.Base == nil:
		return fresh
	case p.Base.Same(v):
		return same
	case !ls.exists && rf.Kind == domain.ConfigFile:
		return absent // 設定ファイルが無いことは、消したとはみなさない（INV-0150・INV-0115）
	case !ls.exists && rf.Kind == domain.FolderMember && !rf.Relisted && !p.Paused:
		return absent // フォルダーの中のファイルが無いことも、消したとはみなさない（POL-0151）
	case p.Stale != nil && p.Stale.Same(v):
		return stale
	case !ls.exists && (rf.Relisted || p.Paused):
		// 外れている間・同期していなかった間に無くなったファイルは、消したとはみなさない（INV-0115・POL-0149）。
		// 除外の記載で、それ以外の間に無くなったものは changed（消した）とする。
		return empty
	}
	return changed
}

// changeOf は、変わった置き場所の版を、比べる時刻を付けて作ります（INV-0125）。
func (e *Engine) changeOf(rf *domain.ReplicaFile, ls localState) domain.Version {
	base := rf.Place(ls.loc).Base
	v := domain.Version{Exists: ls.exists, Hash: ls.hash, Maker: e.st.Membership.Name}
	if ls.exists {
		v.At = domain.CompareTime(ls.mod, e.st.Skew, e.now())
		return v
	}
	switch rf.Kind {
	case domain.ExcludeEntry:
		// 除外の記載が無くなった：最後にあると確かめた時刻（INV-0126。除外の記載の分だけ覚える）。
		v.At = domain.DeletionTime(e.lastSeen(ls.loc), base.At, e.now())
	default:
		// 項目の記載のファイルが無くなった：気づいた時刻を比べる時刻にする（最後にあると確かめた時刻は覚えない。INV-0126）。
		if v.At = e.now().Truncate(time.Second).UTC(); v.At.Before(base.At) {
			v.At = base.At
		}
	}
	v.Before = base.Hash
	return v
}

// noteChange は、手元の設定ファイルの、届けることになる変更の比べる時刻を、項目の記載に映しておきます（INV-0128・POL-0101）。
// 記載どうしを比べる前に行うので、書きかけでも見つけた時点で映します。
func (e *Engine) noteChange(it domain.SyncItem) {
	t := configTarget(it)
	e.migrate(t)
	rf := e.replica(t.kind, t.name)
	if string(it.State) == "removed" {
		e.syncPlaces(rf, t.locs)
		e.leaveList(t, rf)
		return
	}
	if string(it.State) != "listed" || len(t.locs) == 0 {
		return
	}
	e.backOnList(rf, t.locs)
	if rf.Pending != nil {
		return
	}
	if !rf.Compared() {
		return // 保管庫と一度もそろっていない：選ばせることになるかもしれない変更で、記載を先に進めない
	}
	var at time.Time
	if rf.Unsent != nil && !rf.Unsent.Resent {
		at = rf.Unsent.At
	}
	for _, ls := range e.observePlaces(t.name, t.locs, true) {
		if ls.blocked != "" || e.classify(rf, ls) != changed || rf.Place(ls.loc).Vault == nil {
			continue
		}
		if v := e.changeOf(rf, ls); !v.At.Before(rf.Place(ls.loc).Base.At) && v.At.After(at) {
			at = v.At
		}
	}
	e.touchEntry(t.name, at)
}

// backOnList は、外れていた項目が一覧に戻ったことを覚えます。外れている間に足した置き場所は、版が届く前でも選ばせます。
func (e *Engine) backOnList(rf *domain.ReplicaFile, locs []string) {
	if !rf.Removed {
		return
	}
	for _, l := range locs {
		if rf.Places[l] == nil {
			rf.Place(l).Ask = true
		}
	}
	rf.Relist(e.now())
}

// touchEntry は、項目の記載に、設定ファイルの変更の比べる時刻を映します。前へは戻しません。
func (e *Engine) touchEntry(name domain.ItemName, at time.Time) {
	file, ok := e.entryFiles[name]
	if !ok || at.IsZero() {
		return
	}
	if rf := e.replica(domain.ItemEntry, domain.ItemName(file)); at.After(rf.Touch) {
		rf.Touch = at
	}
}

// errNotSettled は、書きかけなので、次の見回りまで比べるのを待つことを表します。
var errNotSettled = errors.New("書きかけのファイル")

// reconcile は、1 つのファイルを、そろった版・保管庫の版と比べて写します（INV-0101）。
func (e *Engine) reconcile(t target, needVault bool) error {
	k := replicaKey(t.kind, t.name)
	err := e.tryReconcile(t, needVault || e.unread[k])
	switch {
	case errors.Is(err, errNotSettled):
		return nil // まだ比べていないので、読めなかったことの覚えも残す
	case isLocalRead(err):
		if e.unread == nil {
			e.unread = map[string]bool{}
		}
		e.unread[k] = true
		if t.kind == domain.ConfigFile {
			e.st.Unreadable[string(t.name)] = err.Error()
		}
	case err == nil:
		delete(e.unread, k)
		if t.kind == domain.ConfigFile {
			delete(e.st.Unreadable, string(t.name))
		}
	}
	return err
}

func (e *Engine) tryReconcile(t target, needVault bool) error {
	once := e.reconcileConfig
	if t.kind == domain.ItemEntry {
		once = e.reconcileEntry
	}
	for attempt := 0; attempt < 4; attempt++ {
		err := once(t, needVault)
		switch {
		case errors.Is(err, domain.ErrPrecondition):
			needVault = true // 取り込み直してから判定し直す（INV-0114）
			continue
		case errors.Is(err, domain.ErrOffline):
			e.wentOffline(err)
			return once(t, false)
		case errors.Is(err, domain.ErrRemoved):
			return nil
		}
		return err
	}
	delete(e.asked, replicaKey(t.kind, t.name)) // ほかの PC と書き合っている：次の見回りでやり直す
	return nil
}

// wentOffline は、保管庫につながらないことを覚えます。
func (e *Engine) wentOffline(err error) {
	e.online, e.linkTried, e.linkErr, e.failedSeq = false, true, err, e.connSeq
	e.reportLink(linkOf(err))
	e.staleExcludes()
}

// localsID は、手元の様子です。変わるまでは、知らせが無ければ保管庫と比べ直しません。
func localsID(locals []localState) string {
	var b strings.Builder
	for _, ls := range locals {
		fmt.Fprintf(&b, "%s=%v:%s\n", ls.loc, ls.exists, ls.hash)
	}
	return b.String()
}

func (e *Engine) reconcileConfig(t target, needVault bool) error {
	k := replicaKey(t.kind, t.name)
	rf := e.replica(t.kind, t.name)
	// 写せない置き場所（読めない・マウントが外れている）は、変わったとも消したともみなさず、書かずに待つ。
	// ほかの置き場所と保管庫との同期は続け、写せるようになったら保管庫と比べ直す（INV-0150）。
	var locals []localState
	var blocked error
	if t.kind == domain.ExcludeEntry {
		// 除外の記載は、フォルダーの同期の決まりのまま：読めなければ比べず、あると確かめた時刻を覚える（INV-0126）。
		var err error
		if locals, err = e.observe(t.locs); err != nil {
			return err
		}
		for _, ls := range locals {
			if ls.exists {
				e.sawFile(ls.loc)
			}
		}
	}
	for _, ls := range e.observeConfig(t) {
		if ls.blocked != "" {
			e.markUncopyable(t.name, ls.loc, ls.blocked)
			blocked = errors.Join(blocked, fmt.Errorf("%s：%w", ls.loc, ls.why))
			continue
		}
		e.clearUncopyable(ls.loc, true)
		locals = append(locals, ls)
	}
	if blocked != nil {
		blocked = localReadError{blocked}
		if len(locals) == 0 {
			return blocked
		}
	}
	if t.kind == domain.ExcludeEntry {
		for i := range locals {
			locals[i].settled = true // 記載は別名で書いてから置き換えるので、書きかけを待たない
		}
	}
	compared := true
	for _, ls := range locals {
		c := e.classify(rf, ls)
		if (c == changed || c == fresh) && !ls.settled {
			e.again = true
			return errNotSettled // 書きかけは写さない（INV-0104）
		}
		if ls.exists && c != stale {
			e.clearUncopyable(ls.loc, false) // 書く必要が無くなった
		}
		compared = compared && rf.Place(ls.loc).Compared
		if c == changed || c == fresh || (c == empty || c == absent) && rf.Relisted {
			needVault = needVault || e.asked[k] != localsID(locals)
		}
	}
	if !e.online {
		delete(e.asked, k)
		return errors.Join(e.alignInPC(rf, locals), blocked)
	}
	err := e.reconcileWithVault(t, rf, locals, compared, needVault)
	if err != nil || blocked == nil {
		return err
	}
	return blocked
}

// observeConfig は、設定ファイルの置き場所を、マウントを確かめて見ます（INV-0150）。設定ファイルの項目でなければ何もしません。
func (e *Engine) observeConfig(t target) []localState {
	if t.kind != domain.ConfigFile {
		return nil
	}
	return e.observePlaces(t.name, t.locs, true)
}

// reconcileWithVault は、写せる置き場所を、必要なら保管庫と比べてそろえます。
func (e *Engine) reconcileWithVault(t target, rf *domain.ReplicaFile, locals []localState, compared, needVault bool) error {
	k := replicaKey(t.kind, t.name)
	if !compared || rf.Unsent != nil && rf.Pending == nil || e.hasTentative(k) || rf.Pending != nil && e.asked[k] != localsID(locals) {
		needVault = true
	}
	if _, ok := e.st.Deleting[string(t.name)]; ok {
		needVault = true // 消す操作の途中の覚えがある：保管庫の版と比べて、当てはめるか捨てるかを決める（INV-0151）
	}
	if !needVault {
		if rf.Pending != nil {
			return nil
		}
		if err := e.markShared(rf); err != nil {
			return err
		}
		return e.refill(rf, locals)
	}
	e.wrote = false
	if err := e.compareWithVault(t, rf, locals); err != nil {
		return err
	}
	if e.asked == nil {
		e.asked = map[string]string{}
	}
	delete(e.asked, k)
	if !e.wrote { // 自分で書き換えたときは、比べたときの様子ではなくなっている
		e.asked[k] = localsID(locals)
	}
	return e.markShared(rf)
}

// refill は、書けていなかった置き場所と、無い置き場所を、この PC のそろった版で埋めます。
func (e *Engine) refill(rf *domain.ReplicaFile, locals []localState) error {
	floor, origin := floorOf(rf)
	if floor == nil {
		return nil
	}
	for _, ls := range locals {
		c := e.classify(rf, ls)
		if c == stale || c == fresh && floor.Same(ls.version()) || c == empty && floor.Exists && !rf.Relisted ||
			c == absent && floor.Exists && e.mayRestore(rf) && e.restoreDue(ls.loc) {
			e.writeLocals(rf, locals, *floor, rf.Contents[floor.Hash], origin)
			return nil
		}
	}
	return nil
}

// mayRestore は、ファイルが無い置き場所に、共有の今の中身を写し直してよい項目かを返します（INV-0150）。
// 選び待ち・止めている・一覧に戻って比べ終えていない・まだ保管庫とそろっていない項目は、写し直しません
// （PC が加わっていない間と、入れ替え待ちの停止の間は、見回りがここまで来ない）。
func (e *Engine) mayRestore(rf *domain.ReplicaFile) bool {
	return rf.State == domain.Syncing && rf.Pending == nil && !rf.Relisted && rf.Compared()
}

// floorOf は、この PC のそろった版のうち、いちばん新しいものと、その置き場所が保管庫と最後にそろったときの版です。
// 同じ秒のそろった版どうしは、作った PC の名前、置き場所の順に文字の並びで後の方を選びます（INV-0101）。
func floorOf(rf *domain.ReplicaFile) (floor, origin *domain.Version) {
	at := ""
	for loc, p := range rf.Places {
		if p.Base == nil {
			continue
		}
		later := floor == nil || p.Base.At.After(floor.At) ||
			p.Base.At.Equal(floor.At) && (p.Base.Maker > floor.Maker || p.Base.Maker == floor.Maker && loc > at)
		if later {
			floor, origin, at = p.Base, p.Vault, loc
		}
	}
	return floor, origin
}

// candidates は、この PC の側の変わった版を集めます。
func (e *Engine) candidates(rf *domain.ReplicaFile, locals []localState) []domain.Candidate {
	var out []domain.Candidate
	newer := false // 届いていない変更を見た後の、もっと新しい変更がある
	for _, ls := range locals {
		switch e.classify(rf, ls) {
		case fresh:
			v := e.changeOf(rf, ls)
			if floor, _ := floorOf(rf); floor != nil && floor.Same(v) {
				continue // ほかの置き場所と同じ中身：そろった版に結び付けるだけ
			}
			out = append(out, domain.Candidate{Version: v, Loc: ls.loc, Change: true})
		case changed:
			p := rf.Place(ls.loc)
			v := e.changeOf(rf, ls)
			after := p.Stale == nil && rf.Unsent != nil && p.Base.Same(*rf.Unsent)
			unseen := p.Stale != nil || after && rf.Unseen
			out = append(out, domain.Candidate{Version: v, Loc: ls.loc, Since: p.Base, Change: true, Unseen: unseen})
			newer = newer || after && !v.At.Before(p.Base.At)
		}
	}
	if rf.Unsent != nil && !newer {
		// 同じ置き場所を続けて書き換えたときは、後の変更だけを使う（途中の中身は、上書きに負けたものではない）。
		out = append(out, domain.Candidate{Version: *rf.Unsent, Change: !rf.Unsent.Resent, Unseen: rf.Unseen})
	}
	return out
}

// alignInPC は、保管庫と比べられない間に、同じ PC の中の置き場所だけをそろえます（POL-0102・INV-0127）。
func (e *Engine) alignInPC(rf *domain.ReplicaFile, locals []localState) error {
	if rf.Pending != nil {
		return nil
	}
	for i, ls := range locals {
		p := rf.Place(ls.loc)
		if e.classify(rf, ls) != fresh || p.Vault != nil {
			continue
		}
		for j, o := range locals {
			if i != j && o.exists && !o.version().Same(ls.version()) {
				return nil // 一度もそろったことの無い違うファイル：比べられるまで待つ
			}
		}
	}
	cands := e.candidates(rf, locals)
	news := false
	for _, c := range cands {
		news = news || c.Loc != ""
	}
	if !news {
		return e.refill(rf, locals)
	}
	floor, origin := floorOf(rf)
	d := domain.Decide(cands, floor, domain.VaultSide{})
	if !d.Found {
		return nil
	}
	content, err := e.winnerContent(rf, locals, d)
	if err != nil {
		return err
	}
	if err := e.keepLost(rf, locals, d); err != nil {
		return err
	}
	if d.Local && d.Loc != "" {
		rf.Unsent, rf.Unseen = copyOf(d.Winner), d.Unseen
		if origin = rf.Place(d.Loc).Vault; origin != nil {
			e.touchEntry(rf.Name, d.Winner.At)
		}
	}
	e.writeLocals(rf, locals, d.Winner, content, origin)
	e.announceLost(rf.Name, d)
	return nil
}

func (e *Engine) winnerContent(rf *domain.ReplicaFile, locals []localState, d domain.Conflict) ([]byte, error) {
	if !d.Winner.Exists {
		return nil, nil
	}
	for _, ls := range locals {
		if ls.loc == d.Loc {
			return e.contentOf(ls)
		}
	}
	return rf.Contents[d.Winner.Hash], nil
}

// keepLost は、選ばれなかった手元の変更の中身を、送り待ちに入れて残します（INV-0105）。
func (e *Engine) keepLost(rf *domain.ReplicaFile, locals []localState, d domain.Conflict) error {
	for _, c := range d.Lost {
		if !c.Exists {
			continue
		}
		content := rf.Contents[c.Hash]
		for _, ls := range locals {
			if ls.loc == c.Loc {
				b, err := e.contentOf(ls)
				if err != nil {
					return err
				}
				content = b
			}
		}
		b := BackupToSend{DeletedAt: e.now(), Content: content, Kind: keptAs(d.Winner), Maker: c.Maker}
		if rf.Kind == domain.FolderMember {
			b.Exec = rf.Exec != nil && rf.Exec.On
			if !d.Winner.Exists {
				b.By, b.ErasedAt = d.Winner.Maker, d.Winner.At
			}
		}
		e.queueBackup(rf, b)
	}
	return nil
}

func keptAs(win domain.Version) domain.BackupKind {
	if win.Exists {
		return domain.Overwritten
	}
	return domain.BeforeDelete
}

// announceLost は、自分の変更が負けたことを、この PC で知らせます。同じ種類は 1 回にまとめます（POL-0110）。
func (e *Engine) announceLost(name domain.ItemName, d domain.Conflict) {
	told := map[domain.OverwriteKind]bool{}
	for _, c := range d.Lost {
		kind := domain.NoticeOverwritten
		if !c.Exists {
			kind = domain.NoticeDeletionReverted
		}
		if !told[kind] {
			told[kind] = true
			e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: name, Kind: kind})
		}
	}
}

// vaultState は、設定ファイルの保管庫の今の様子です。
func (e *Engine) vaultState(t target, rf *domain.ReplicaFile) (vaultSide, error) {
	v, err := e.getVault(t.kind, t.name)
	if err != nil {
		return v, err
	}
	if !v.Known {
		if v.Shared, err = e.isShared(t.name); err != nil {
			return v, err
		}
		rf.VaultVersion = ""
		if !v.Shared && rf.Marked {
			// 印まで消えている：気づかない間に、外されて足し直された。選び待ちだったものは、版が届く前でも選ばせる。
			rf.Marked = false
			for _, p := range rf.Places {
				p.Ask = p.Ask || rf.Pending != nil && p.Vault == nil
			}
		}
		return v, nil
	}
	v.Based = v.tag == rf.VaultVersion
	for _, p := range rf.Places {
		if p.Vault != nil && p.Vault.Same(v.Version) {
			if p.Vault.At.IsZero() {
				p.Vault.At = v.At // 前の版から移した、時刻の分からない版（INV-0125）
			}
			// 中身が同じでも、時刻が違えば、ほかの PC が元に戻した別の変更：見た版ではない。
			v.Based = v.Based || p.Vault.At.Equal(v.At)
		}
		// 前の版から移したそろった版の比べる時刻は、保管庫の同じ中身の版の比べる時刻とする（INV-0125）。
		if p.Base != nil && p.Base.At.IsZero() && p.Base.Same(v.Version) {
			p.Base.At, p.Base.Maker = v.At, v.Maker
		}
	}
	return v, nil
}

func (e *Engine) compareWithVault(t target, rf *domain.ReplicaFile, locals []localState) error {
	v, err := e.vaultState(t, rf)
	if err != nil {
		return err
	}
	e.settleTentative(t, v)
	if rf.Pending != nil {
		for _, ls := range locals {
			if !ls.exists && !e.restoreDue(ls.loc) {
				// 選び待ちの置き場所でファイルが無いと見えてから 2 秒たっていない（ほかのプログラムの名前の付け替えの途中かもしれない）：
				// 選び待ちも、そろった版もそのままにして、2 秒たってから見回る（INV-0127・INV-0150）。
				e.again = true
				return errNotSettled
			}
		}
	}
	var sides []domain.LocalSide
	vanished := false
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		if !ls.exists && rf.Pending != nil {
			p.Base, p.Vault, p.Stale, p.Ask = nil, nil, nil, false // 選び待ちの間に無くなった：消したとはみなさない（INV-0127）
			vanished = true
		}
		p.Compared = true
		sides = append(sides, domain.LocalSide{Loc: ls.loc, Place: p, Now: ls.version()})
	}
	if vanished && rf.Unsent != nil && rf.Unsent.Exists && !rf.HasBase(*rf.Unsent) {
		rf.Unsent = nil // 届いていない変更の中身が、どの置き場所にも無くなった：手で消した中身を配らない
	}
	pending := domain.PendingReason("")
	if rf.Pending != nil {
		pending = rf.Pending.Reason
	}
	if reason := domain.PendingReasonOf(sides, v.VaultSide, rf.Migrated, pending); reason != "" && t.kind != domain.ExcludeEntry { // 除外の記載は選ばせず、時刻で決める（INV-0127・POL-0148）
		e.startPending(rf, reason)
		return nil
	}
	rf.Migrated = false
	if rf.Pending != nil {
		rf.ClearPending()
	}
	var cands []domain.Candidate
	for _, c := range e.candidates(rf, locals) {
		if c.Since != nil || c.Loc == "" || !v.Known || !c.Same(v.Version) {
			cands = append(cands, c) // 足した置き場所の、共有の中身と同じファイルは、変更ではない
		}
	}
	if rf.Unsent == nil {
		cands = append(cands, e.remembered(rf, locals, v)...)
	}
	floor, _ := floorOf(rf)
	if floor != nil && !v.Known && rf.Relisted {
		floor = nil // 共有の中身が届くまで、何もしない
	}
	d := domain.Decide(cands, floor, v.VaultSide)
	deleting := e.whileDeleting(t.name, v, &d)
	if !d.Found {
		if !v.Known && v.Shared {
			// 全 PC で消してから 30 日を過ぎている：「無い」をそろった版として覚える（INV-0115）。
			for _, ls := range locals {
				p := rf.Place(ls.loc)
				p.Base, p.Vault = &domain.Version{}, &domain.Version{}
			}
			rf.Relisted = false
		}
		return nil
	}
	late := d.Local && !d.Winner.Exists && e.now().Sub(d.Winner.At) > domain.Retention
	if late && !v.Exists {
		d.Put = false // 30 日より前に消したことは、保管庫に中身が無ければ送らない（INV-0107）
	}
	content := v.env.Content
	if d.Local || !v.Known {
		if content, err = e.winnerContent(rf, locals, d); err != nil {
			return err
		}
	}
	if err := e.keepLost(rf, locals, d); err != nil {
		return err
	}
	if deleting {
		d.Lost = nil // 消す操作が知らせるので、ここでは知らせない
	}
	if !d.Put {
		err := e.accept(t, rf, locals, v, d, content, late)
		if deleting && err == nil {
			delete(e.st.Deleting, string(t.name)) // 当てはめ終えた
		}
		return err
	}
	rf.Unseen = d.Unseen
	err = e.deliver(t, rf, locals, v, delivery{win: d.Winner, content: content, over: d.VaultLost, tell: d.VaultLost && !v.Resent, late: late})
	if err == nil || rf.Unsent != nil {
		e.announceLost(t.name, d)
	}
	return err
}

// remembered は、変わっていない置き場所の、覚えていた版を比べに加えます。保管庫の版がそろった版より古いとき（足し直した後に、
// 古い中身を持つ PC が先に送ったとき）と、項目が一覧にあるのに保管庫に何も無いときです（INV-0101）。
func (e *Engine) remembered(rf *domain.ReplicaFile, locals []localState, v vaultSide) []domain.Candidate {
	var out []domain.Candidate
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		if e.classify(rf, ls) != same || p.Vault == nil {
			continue
		}
		b := *p.Base
		b.Resent, b.Before = true, ""
		if b.Maker == "" {
			b.Maker = e.st.Membership.Name
		}
		older := v.Known && !v.Same(b) && !b.At.IsZero() && v.At.Before(b.At)
		absent := !v.Known && !v.Shared && b.Exists
		if older || absent {
			out = append(out, domain.Candidate{Version: b, Loc: ls.loc})
		}
	}
	return out
}

// accept は、保管庫へ送るものが無いときに、置き場所を勝った版にそろえます。
func (e *Engine) accept(t target, rf *domain.ReplicaFile, locals []localState, v vaultSide, d domain.Conflict, content []byte, late bool) error {
	told := false
	if rf.SelfRemoved && v.Known {
		// 自分で外した項目が一覧に戻って、手元の中身が置き換わる・消える：変えていなくても残して知らせる（INV-0105）。
		if !v.At.After(rf.RelistedAt) && v.Maker != e.st.Membership.Name {
			lost := map[string]bool{}
			for _, c := range d.Lost {
				lost[c.Hash] = true
			}
			for _, ls := range locals {
				if !ls.exists || lost[ls.hash] || d.Winner.Same(ls.version()) {
					continue
				}
				b, err := e.contentOf(ls)
				if err != nil {
					return err
				}
				maker := ""
				if p := rf.Place(ls.loc); p.Base != nil {
					maker = p.Base.Maker
				}
				lost[ls.hash], told = true, len(d.Lost) == 0
				e.queueBackup(rf, BackupToSend{DeletedAt: e.now(), Content: b, Kind: keptAs(d.Winner), Maker: maker})
			}
		}
		if v.Maker != e.st.Membership.Name {
			rf.SelfRemoved = false
		}
	}
	if !d.Winner.Exists && !late {
		// 両方で消した：この PC の側の消したこと（届いていない消した印。設定ファイルでは消す操作か、前の tomonari の版の PC が置いた
		// 消した印で起き、置き場所でファイルが無いことからは起きない。INV-0150・INV-0151）の、消す前の版も残す（AC-0002-09）。
		for _, c := range e.candidates(rf, locals) {
			if c.Exists || c.Before == "" || !c.Change || e.now().Sub(c.At) > domain.Retention {
				continue
			}
			if b, ok := rf.Contents[c.Before]; ok {
				e.queueBackup(rf, BackupToSend{DeletedAt: c.At, Content: b, Kind: domain.BeforeDelete, Maker: e.st.Membership.Name})
				break
			}
		}
	}
	win := d.Winner
	win.Before = ""
	rf.Unsent, rf.VaultVersion = nil, v.tag
	var origin *domain.Version
	if v.Known || v.Shared {
		origin = &win
		rf.Relisted = false
	}
	e.writeLocals(rf, locals, win, content, origin)
	if origin != nil {
		for _, ls := range locals {
			p := rf.Place(ls.loc)
			p.Vault, p.Ask = copyOf(win), false
		}
	}
	_ = e.save()
	e.announceLost(t.name, d)
	if told {
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeOverwritten})
	}
	return e.sendQueue(t)
}

// delivery は、保管庫へ送る版と、置き換える版の扱いです。
type delivery struct {
	win     domain.Version
	content []byte
	over    bool                 // もとにしていない保管庫の版を置き換える：その中身を残す
	tell    bool                 // 置き換えられた版を作った PC に知らせる（INV-0132）
	kind    domain.OverwriteKind // 知らせる種類（空なら、上書きか、消したことが戻った）
	late    bool                 // 消してから 30 日を過ぎて届いた（INV-0107）
	ask     bool                 // 利用者の操作（選んだ・戻した）：保管庫に書けてから、置き場所に書く
}

// deliver は、勝った版を、同じ PC の中の置き場所へ写してから、保管庫へ送ります（POL-0102）。
// 置き換えられる中身と負けた知らせは、書く前に送り待ちに覚え、書けたと確かめてから送ります（INV-0105・INV-0132）。
func (e *Engine) deliver(t target, rf *domain.ReplicaFile, locals []localState, v vaultSide, d delivery) error {
	id, now := newID(), e.now()
	win := d.win
	if v.Known && v.Exists && (d.over || !win.Exists) {
		b := BackupToSend{DeletedAt: now, Content: v.env.Content, Kind: keptAs(win), Maker: v.Maker, For: id}
		if !win.Exists && !d.over && !d.late {
			b.DeletedAt = win.At
			if c, ok := rf.Contents[win.Before]; ok && win.Before != v.Hash {
				// 送る前にもう一度書き換えてから消した（消したことは、消す操作か届いた消した印。置き場所でファイルが無いことからは
				// 起きない）：最後の中身を残す。
				b.Content, b.Maker = c, e.st.Membership.Name
			}
		}
		e.queueBackup(rf, b)
	} else if c, ok := rf.Contents[win.Before]; ok && !win.Exists && win.Before != "" && !d.late {
		e.queueBackup(rf, BackupToSend{DeletedAt: win.At, Content: c, Kind: domain.BeforeDelete, Maker: win.Maker, For: id})
	}
	if d.tell && v.Maker != "" && v.Maker != e.st.Membership.Name {
		kind := d.kind
		if kind == "" {
			kind = domain.NoticeOverwritten
			if !v.Exists {
				kind = domain.NoticeDeletionReverted
			}
		}
		e.queueNote(rf, NoteToSend{To: v.Maker, Kind: kind, At: now, For: id})
	}
	if !d.ask {
		var origin *domain.Version
		for _, ls := range locals {
			if p := rf.Place(ls.loc); origin == nil && p.Vault != nil {
				origin = p.Vault
			}
		}
		rf.Unsent = copyOf(win)
		e.writeLocals(rf, locals, win, d.content, origin)
	}
	if err := e.save(); err != nil {
		return err
	}
	if !win.Resent && t.kind != domain.ExcludeEntry { // 除外の変更は、記載の比べる時刻に映さない（POL-0148）
		// 記載の比べる時刻を先に進める。記載が、外した印に負けたら、設定ファイルは送らない（INV-0128・POL-0101）。
		listed, err := e.sendTouch(t.name, win.At)
		if err != nil {
			return err
		}
		if !listed {
			if d.ask {
				e.dropTentative(t, id)
				return fmt.Errorf("%s の一覧での扱いが、ほかの PC で変わりました。もう一度確かめてください", t.name)
			}
			return nil
		}
	}
	env := envelope{Kind: t.kind, Name: t.name, Exists: win.Exists, Content: d.content, At: atOf(win.At), Maker: win.Maker, Resent: win.Resent, ID: id}
	if !win.Exists {
		env.Content, env.DeletedAt = nil, win.At
		if d.late {
			env.DeletedAt = now
		}
	}
	tag, err := e.putEnvelope(t, env, v)
	if err != nil {
		if errors.Is(err, domain.ErrPrecondition) && d.ask {
			// 応答だけが途切れると、AWS の部品が自動で送り直し、書けているのに条件に外れる。自分の版なら、書けている。
			cur, gerr := e.getVault(t.kind, t.name)
			if gerr != nil {
				return gerr
			}
			if cur.env.ID != id {
				e.dropTentative(t, id)
				return err
			}
			tag = cur.tag
		} else {
			return err
		}
	}
	win.Before = ""
	rf.Unsent, rf.VaultVersion, rf.Relisted = nil, tag, false
	if d.ask {
		e.writeLocals(rf, locals, win, d.content, &win)
	}
	for _, ls := range locals {
		p := rf.Place(ls.loc)
		p.Vault, p.Ask, p.Compared = copyOf(win), false, true
	}
	e.confirm(t, id)
	rf.KeepContents()
	_ = e.save()
	if err := e.sendQueue(t); err != nil {
		return err
	}
	return nil
}

// atOf は、版に添える比べる時刻です。分からない時刻は、どの版よりも古い 1970 年にします。
func atOf(t time.Time) *time.Time {
	if t.IsZero() {
		t = time.Unix(0, 0).UTC()
	}
	return &t
}

const maxPrev = 16 // 置き換えてきた書き込みの識別を、いくつまで持ち回るか

func (e *Engine) putEnvelope(t target, env envelope, v vaultSide) (string, error) {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return "", err
	}
	w, err := e.envelopeWrite(t, env, v)
	if err != nil {
		return "", err
	}
	return e.Vault.Put(w.key, w.data, w.opt)
}

// envelopeWrite は、版か消した印を、保管庫の今の版 v をもとにした条件付きの書き込みの形にします。
func (e *Engine) envelopeWrite(t target, env envelope, v vaultSide) (vaultWrite, error) {
	if item, path, ok := domain.SplitMember(env.Name); ok {
		env.Name, env.Path = item, path
	}
	if v.env.ID != "" {
		env.Prev = append(append([]string{}, v.env.Prev...), v.env.ID)
		if n := len(env.Prev); n > maxPrev {
			env.Prev = env.Prev[n-maxPrev:]
		}
	}
	data, err := e.sealJSON(env)
	if err != nil {
		return vaultWrite{}, err
	}
	opt := domain.PutOptions{IfNoneMatch: !v.Known, IfMatch: v.tag}
	if !env.Exists {
		opt.Tags = map[string]string{ExpireTagKey: expireTag(env.DeletedAt, e.now())}
	}
	return vaultWrite{key: e.objectKey(t.kind, t.name), data: data, opt: opt}, nil
}

func expireTag(deletedAt, now time.Time) string {
	return fmt.Sprintf("expire-in-%d", domain.ExpiryTagDays(deletedAt, now))
}

// migrate は、ぶつかりで止めていた前の版の状態から、置き場所ごとのそろった版を作ります（INV-0115・INV-0125）。
func (e *Engine) migrate(t target) {
	k := replicaKey(t.kind, t.name)
	l := e.st.Legacy[k]
	if l == nil {
		return
	}
	delete(e.st.Legacy, k)
	rf := e.replica(t.kind, t.name)
	if l.Base == nil {
		return // 保管庫とそろったことが無い：新しく足した置き場所と同じに扱う
	}
	linked := l.Base.VaultVersion != ""
	rf.VaultVersion, rf.Migrated, rf.State = l.Base.VaultVersion, linked, domain.Syncing
	base := domain.Version{Exists: !l.Base.Deleted, Hash: l.Base.Hash}
	if base.Exists {
		rf.Contents = map[string][]byte{l.Base.Hash: l.Base.Content}
	} else {
		base.Hash = ""
	}
	has := func(xs []string, x string) bool {
		for _, y := range xs {
			if x == y {
				return true
			}
		}
		return false
	}
	var mod time.Time
	settled := l.State != "stopped" && l.LocalChanged
	for _, loc := range t.locs {
		rewrite := has(l.Rewrite, loc)
		if len(l.Confirmed) > 0 && !has(l.Confirmed, loc) && !rewrite {
			continue // そろった版と結び付いていない置き場所
		}
		p := rf.Place(loc)
		p.Base = copyOf(base)
		if linked {
			p.Vault = copyOf(base)
		}
		fi, err := e.FS.Stat(loc)
		if err != nil || !fi.Exists {
			settled = settled && !base.Exists
			continue
		}
		b, err := e.FS.Read(loc)
		if err != nil {
			settled = false
			continue
		}
		now := domain.Version{Exists: true, Hash: hashOf(b)}
		if rewrite && !now.Same(base) {
			p.Stale = &now
		} else if !now.Same(base) {
			settled = false
		}
		if fi.ModTime.After(mod) {
			mod = fi.ModTime
		}
	}
	if settled {
		// 前の版が、つながらない間に同じ PC の中でそろえた、まだ送っていない変更。
		at := mod
		if !base.Exists {
			at = l.LocalDeleted
		}
		u := base
		u.At, u.Maker = domain.CompareTime(at, e.st.Skew, e.now()), e.st.Membership.Name
		rf.Unsent = &u
	}
}

// whileDeleting は、消す操作が途中の項目で、その消した印を当てはめるときに、消す口が消す前の版として残す中身を、負けた変更から
// 外します（二重に残さない）。ほかの負けた変更は、ふつうに消す前の版として残します。保管庫の版が覚えた消した印でなければ、
// 覚えを捨てます（INV-0151）。
func (e *Engine) whileDeleting(name domain.ItemName, v vaultSide, d *domain.Conflict) bool {
	note, ok := e.st.Deleting[string(name)]
	if !ok || !v.Known {
		return false
	}
	if v.env.ID != note.ID {
		// 保管庫の版が覚えと違う：判定に使った版から替わったか、消す操作がもう置けない長さがたったなら、消す操作は置かなかったか、
		// 置いた後にほかの版に替わった（判定に使った版のままで、まだ置ける間は、別のプロセスの消す操作が置く前かもしれないので残す）。
		if v.tag != note.Base || e.Clock.Now().Sub(note.At) > DeleteLimit+DeleteCallLimit {
			delete(e.st.Deleting, string(name))
		}
		return false
	}
	if v.Exists || d.Local {
		return false
	}
	keep := map[string]bool{}
	for _, h := range note.Keep {
		keep[h] = true
	}
	var lost []domain.Candidate
	for _, c := range d.Lost {
		if !c.Exists || !keep[c.Hash] {
			lost = append(lost, c)
		}
	}
	d.Lost = lost
	return true
}

// startPending は、選び待ちにします（INV-0127）。
func (e *Engine) startPending(rf *domain.ReplicaFile, reason domain.PendingReason) {
	rf.Migrated = false
	rf.StartPending(reason, e.now())
	if reason == domain.PendingExpired {
		// 選ぶまでは、一度もそろったことの無いファイルと同じに扱う：ほかの PC が先に違う中身を配っても、時刻で決めない（INV-0127）。
		for _, p := range rf.Places {
			if p.Vault != nil && p.Vault.Exists {
				p.Base, p.Vault, p.Stale = nil, nil, nil
			}
		}
	}
}
