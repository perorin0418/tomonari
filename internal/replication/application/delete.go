package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// 消す操作（INV-0149）の待ち方。
const (
	// DeleteLimit は、消す操作の全体で待つ長さです。消した印を置く前に超えたら断ります（置けた後は最後まで続ける）。
	DeleteLimit = 60 * time.Second
	// DeleteCallLimit は、保管庫とのやり取り 1 回で待つ長さです。
	DeleteCallLimit = 30 * time.Second
	// deleteRetries は、返事が切れたときの読み直しと、ほかの PC の書き込みとぶつかったときのやり直しの回数です。
	deleteRetries = 3
)

// DeleteKind は、消す操作の答えの種類です（INV-0149）。確かめの口では「〜する」、消す口では「〜した」の意味です。
type DeleteKind string

// 消す操作の答えの種類。
const (
	DeleteAll        DeleteKind = "delete"      // 全 PC から消す・消した
	DeleteThisPC     DeleteKind = "this-pc"     // この PC だけ消す・消した
	DeleteLocalNewer DeleteKind = "local-newer" // 手元の書き換えの方が新しいので消さない・消さなかった
	DeleteNothing    DeleteKind = "nothing"     // 消すファイルが無い
	DeleteRefused    DeleteKind = "refused"     // 断る・断った（Text が理由）
)

// noVersion は、保管庫に版が無かったことを表す版の識別です（空は、確かめていない --yes の消す口に使う）。
const noVersion = "-"

// DeletePreview は、確かめの口の答えです。Token は、そのときの保管庫の今の版の識別で、消す口へそのまま渡します。
type DeletePreview struct {
	Kind  DeleteKind
	Text  string // 確かめの文。消すファイルが無い・断るときは、その文か理由
	Token string
}

// DeleteAnswer は、消す口の答えです。Text は利用者に見せる文で、画面と端末はそのまま出します。
type DeleteAnswer struct {
	Kind DeleteKind
	Text string
}

// deleteOp は、消す操作の対象です。
type deleteOp struct {
	t        target
	rf       *domain.ReplicaFile
	unplaced bool // この PC に置き場所が無い（delete_file_unplaced）
}

// deletePlan は、(3)・(4) の判定の結果です。
type deletePlan struct {
	kind    DeleteKind
	locals  []localState // 写せる置き場所
	blocked []string     // 写せない置き場所（INV-0148。変えずに残す）
	keep    [][]byte     // 消す前の版として残す、手元の中身（指紋ごとに 1 つ）
	newest  *domain.Candidate
	content []byte             // newest の中身
	lost    []domain.Candidate // newest に負けた、手元の書き換え
	local   bool               // この PC の置き場所にファイルがある
}

// PreviewDelete は、消す操作の確かめの口です。(1)〜(4) の判定だけを行い、保管庫も置き場所も変えません（INV-0149）。
func (e *Engine) PreviewDelete(name domain.ItemName) DeletePreview {
	done, err := e.begin()
	if err != nil {
		return DeletePreview{Kind: DeleteRefused, Text: deleteRefusal(err)}
	}
	defer done()
	start, at := e.Clock.Now(), e.now()
	op, why := e.deleteTarget(name)
	if why != "" {
		return DeletePreview{Kind: DeleteRefused, Text: why}
	}
	defer e.limitCalls()() // 入れ替え待ちの見張りを付けた後に包み、見張りを外す前に戻す
	v, why := e.readForDelete(op.t, start)
	if why != "" {
		return DeletePreview{Kind: DeleteRefused, Text: why}
	}
	plan, err := e.planDelete(op, v, at)
	if err != nil {
		return DeletePreview{Kind: DeleteRefused, Text: deleteRefusal(err)}
	}
	text := confirmText(name, plan.kind, v.Known)
	if plan.kind == DeleteNothing {
		text = nothingText(name, !v.Known && plan.local)
	}
	token := v.tag
	if !v.Known {
		token = noVersion
	}
	return DeletePreview{Kind: plan.kind, Text: text, Token: token}
}

// DeleteFile は、消す操作の消す口です。token は、確かめの口が返した版の識別です（--yes で確かめていなければ空）。
// 比べる時刻は、この口が呼ばれた時刻です（INV-0125・INV-0149）。
func (e *Engine) DeleteFile(name domain.ItemName, token string) DeleteAnswer {
	done, err := e.begin()
	if err != nil {
		return DeleteAnswer{Kind: DeleteRefused, Text: deleteRefusal(err)}
	}
	defer done()
	start, at := e.Clock.Now(), e.now()
	op, why := e.deleteTarget(name)
	if why != "" {
		return DeleteAnswer{Kind: DeleteRefused, Text: why}
	}
	defer e.limitCalls()()
	for attempt := 0; ; attempt++ {
		v, why := e.readForDelete(op.t, start)
		if why != "" {
			return DeleteAnswer{Kind: DeleteRefused, Text: why}
		}
		plan, err := e.planDelete(op, v, at)
		if err != nil {
			return DeleteAnswer{Kind: DeleteRefused, Text: deleteRefusal(err)}
		}
		switch plan.kind {
		case DeleteNothing:
			return DeleteAnswer{Kind: DeleteNothing, Text: nothingText(name, !v.Known && plan.local)}
		case DeleteLocalNewer:
			return e.keepLocalNewer(op, v, plan)
		case DeleteThisPC:
			return e.deleteThisPC(op, v, plan, at)
		}
		placed, why, retry := e.placeTombstone(op, v, plan, token, start, at)
		if retry && attempt < deleteRetries {
			continue
		}
		if retry {
			why = "ほかの PC の書き込みとぶつかり続けたので、消せませんでした（何も変えていません）。少し待ってから、もう一度試してください。"
		}
		if why != "" {
			return DeleteAnswer{Kind: DeleteRefused, Text: why}
		}
		return e.finishDelete(op, v, plan, placed)
	}
}

// deleteTarget は、(1) の断る場面を確かめ、消す対象を返します。断るときは理由の文を返します。
func (e *Engine) deleteTarget(name domain.ItemName) (deleteOp, string) {
	m := e.st.Membership
	if m.State != domain.Joined {
		if m.RemovedBy {
			return deleteOp{}, domain.ErrRemoved.Error()
		}
		return deleteOp{}, ErrNotJoined.Error()
	}
	if err := e.refuse(); err != nil {
		return deleteOp{}, err.Error()
	}
	items, err := e.items()
	if err != nil {
		return deleteOp{}, deleteRefusal(err)
	}
	for _, it := range items {
		if domain.ItemName(it.Name) != name {
			continue
		}
		switch string(it.State) {
		case "removed":
			return deleteOp{}, fmt.Errorf("%s は%w。消すことはできません", name, ErrItemRemoved).Error()
		case "invalid":
			return deleteOp{}, fmt.Sprintf("%s の記載の形が誤っているので、消せません。tomonari item add %s で直してください", name, name)
		}
		t := configTarget(it)
		e.migrate(t)
		rf := e.replica(t.kind, t.name)
		e.syncPlaces(rf, t.locs)
		e.backOnList(rf, t.locs)
		return deleteOp{t: t, rf: rf, unplaced: len(t.locs) == 0}, ""
	}
	return deleteOp{}, fmt.Sprintf("%s は一覧にありません。tomonari item list で名前を確かめてください", name)
}

// readForDelete は、(2) 保管庫の今の版を読みます。返事が切れたら 3 回まで読み直し、読めなければ断る理由を返します。
func (e *Engine) readForDelete(t target, start time.Time) (vaultSide, string) {
	for tries := 0; ; tries++ {
		if e.overLimit(start) {
			return vaultSide{}, unreachableText
		}
		v, err := e.getVault(t.kind, t.name)
		switch {
		case err == nil:
			return v, ""
		case errors.Is(err, domain.ErrNoAnswer) && tries < deleteRetries && !e.interrupted():
			continue
		}
		return v, deleteRefusal(err)
	}
}

func (e *Engine) overLimit(start time.Time) bool { return e.Clock.Now().Sub(start) > DeleteLimit }

// planDelete は、(3)・(4) の判定をします。at は、口が呼ばれた時刻です。
func (e *Engine) planDelete(op deleteOp, v vaultSide, at time.Time) (deletePlan, error) {
	var plan deletePlan
	rf := op.rf
	for _, ls := range e.observePlaces(op.t.name, op.t.locs, true) {
		if ls.blocked != "" {
			e.markUncopyable(op.t.name, ls.loc, ls.blocked)
			plan.blocked = append(plan.blocked, ls.loc)
			continue
		}
		plan.locals = append(plan.locals, ls)
		plan.local = plan.local || ls.exists
	}
	if op.unplaced {
		plan.kind = DeleteNothing
		if v.Exists {
			plan.kind = DeleteAll
		}
		return plan, nil
	}
	seen := map[string]bool{v.Hash: v.Exists}
	keep := func(hash string, content []byte) {
		if !seen[hash] {
			seen[hash] = true
			plan.keep = append(plan.keep, append([]byte{}, content...))
		}
	}
	if rf.Pending != nil {
		// (3) 選び待ち：保管庫の今の版と違う手元の中身を、すべて残す。(4) は当てはめない。
		for _, ls := range plan.locals {
			if !ls.exists {
				continue
			}
			b, err := e.contentOf(ls)
			if err != nil {
				return plan, err
			}
			keep(ls.hash, b)
		}
		plan.kind = DeleteThisPC
		if v.Exists {
			plan.kind = DeleteAll
		}
		return plan, nil
	}
	if !v.Exists {
		plan.kind = DeleteNothing
		return plan, nil
	}
	// (4) まだ送っていない書き換え：消す操作より新しいものが 1 つでもあれば消さない（同じ秒なら消す操作を新しいとみなす）。
	opAt := domain.OperationTime(at, v.At)
	var changes []domain.Candidate
	for _, c := range e.candidates(rf, plan.locals) {
		if c.Change && c.Exists && !c.Same(v.Version) {
			changes = append(changes, c)
		}
	}
	for i := range changes {
		if c := &changes[i]; c.At.After(opAt) && (plan.newest == nil || c.At.After(plan.newest.At)) {
			plan.newest = c
		}
	}
	for _, c := range changes {
		b, err := e.candidateContent(rf, plan.locals, c)
		if err != nil {
			return plan, err
		}
		switch {
		case plan.newest == nil:
			keep(c.Hash, b)
		case c.Loc == plan.newest.Loc && c.Same(plan.newest.Version):
			plan.content = b
		default:
			plan.lost = append(plan.lost, c)
		}
	}
	plan.kind = DeleteAll
	if plan.newest != nil {
		plan.kind = DeleteLocalNewer
	}
	return plan, nil
}

func (e *Engine) candidateContent(rf *domain.ReplicaFile, locals []localState, c domain.Candidate) ([]byte, error) {
	for _, ls := range locals {
		if ls.loc == c.Loc {
			return e.contentOf(ls)
		}
	}
	return rf.Contents[c.Hash], nil
}

// placed は、置いた消した印です。
type placed struct {
	tag string
	ver domain.Version
	id  string // 消した印の書き込みの識別
}

// placeTombstone は、(5) 消す前の版を先に置き、続けて条件付きの書き込みで消した印を置きます。
// ほかの PC の書き込みとぶつかったら、先に置いた版を片付けて retry を返します。置けなければ、片付けて断る理由を返します。
func (e *Engine) placeTombstone(op deleteOp, v vaultSide, plan deletePlan, token string, start, at time.Time) (placed, string, bool) {
	t, rf, me := op.t, op.rf, e.st.Membership.Name
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return placed{}, deleteRefusal(err), false
	}
	if e.overLimit(start) {
		return placed{}, unreachableText, false
	}
	have, err := e.keptKinds(t.name)
	if err != nil {
		return placed{}, deleteRefusal(err), false
	}
	now := e.now()
	changed := token != "" && token != v.tag // 確かめた後に、ほかの PC の版が届いた（--yes で確かめていなければ空）
	kept := []BackupToSend{{DeletedAt: now, Content: v.env.Content, Kind: domain.BeforeDelete, Maker: v.Maker}}
	if changed {
		kept[0].Kind = domain.Overwritten
	}
	for _, b := range plan.keep {
		kept = append(kept, BackupToSend{DeletedAt: now, Content: b, Kind: domain.BeforeDelete, Maker: me})
	}
	var puts []string
	cleanup := func() {
		for _, k := range puts {
			if err := e.Vault.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
				e.warn(fmt.Errorf("先に置いた %s の消す前の版を片付けられません（戻せる版が残るだけです）：%w", t.name, err))
			}
		}
	}
	for _, b := range kept {
		if have[string(b.Kind)+hashOf(b.Content)] {
			continue // 片付けられずに残った版や、前から同じ中身の版は、置き直さない
		}
		if e.overLimit(start) {
			cleanup()
			return placed{}, unreachableText, false
		}
		key, err := e.putBackupKey(t.name, b)
		if err != nil {
			puts = append(puts, key) // 返事が切れただけで、置けているかもしれない
			cleanup()
			return placed{}, deleteRefusal(err), false
		}
		puts = append(puts, key)
	}
	id := newID()
	if changed && v.Maker != "" && v.Maker != me {
		e.queueNote(rf, NoteToSend{To: v.Maker, Kind: domain.NoticeOverwritten, At: now, For: id})
	}
	opAt := domain.OperationTime(at, v.At)
	tomb := domain.Version{At: opAt, Maker: me}
	if e.overLimit(start) {
		cleanup()
		e.dropTentative(t, id)
		return placed{}, unreachableText, false
	}
	tag, err := e.putEnvelope(t, envelope{Kind: t.kind, Name: t.name, DeletedAt: opAt, At: atOf(opAt), Maker: me, ID: id}, v)
	switch {
	case err == nil:
	case isPrecondition(err):
		cleanup()
		e.dropTentative(t, id)
		return placed{}, "", true
	default:
		// 返事が切れた：置けていれば続け、置けていなければ断る。
		cur, gerr := e.getVault(t.kind, t.name)
		if gerr != nil || cur.env.ID != id {
			cleanup()
			e.dropTentative(t, id)
			return placed{}, deleteRefusal(err), false
		}
		tag = cur.tag
	}
	return placed{tag: tag, ver: tomb, id: id}, "", false
}

// keptKinds は、保管庫にある残した版の、種類と指紋の組です。
func (e *Engine) keptKinds(name domain.ItemName) (map[string]bool, error) {
	bs, err := e.backups(name)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, b := range bs {
		have[string(b.Kind)+hashOf(b.Content)] = true
	}
	return have, nil
}

// finishDelete は、消した印を置けた後の (6) です。60 秒を超えても最後まで続けます。
func (e *Engine) finishDelete(op deleteOp, v vaultSide, plan deletePlan, p placed) DeleteAnswer {
	t, rf := op.t, op.rf
	e.confirm(t, p.id) // 印を置けたので、負けた知らせを送れる
	rf.VaultVersion, rf.Unsent, rf.Unseen, rf.Relisted = p.tag, nil, false, false
	if rf.Pending != nil {
		rf.ClearPending()
	}
	var kept []string
	if !op.unplaced {
		allowed := map[string]bool{}
		if v.Exists {
			allowed[v.Hash] = true
		}
		kept = e.removeLocals(rf, plan, p.ver, allowed)
	}
	_ = e.save()
	if _, err := e.sendTouch(t.name, p.ver.At); err != nil {
		e.warn(fmt.Errorf("%s の記載の比べる時刻を送れません（常駐が送り直します）：%w", t.name, err))
	}
	if err := e.markShared(rf); err != nil {
		e.warn(err)
	}
	if err := e.sendQueue(t); err != nil {
		e.warn(fmt.Errorf("%s の負けた知らせを送れません（常駐が送り直します）：%w", t.name, err))
	}
	if len(kept) > 0 {
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeDeletionReverted})
	}
	return DeleteAnswer{Kind: DeleteAll, Text: deletedText(t.name, plan.blocked, kept)}
}

// removeLocals は、写せる置き場所のそろった版を「無い」にして状態のファイルに書いてから、置き場所のファイルを消します。
// 消す直前の中身が、残す対象・allowed・その置き場所の操作の前のそろった版のどれとも違えば消さず、そのパスを返します
// （書き換えが消す操作より新しいとき。古いか同じ秒なら、消す前の版として残して消す）。写せない置き場所は変えません。
func (e *Engine) removeLocals(rf *domain.ReplicaFile, plan deletePlan, tomb domain.Version, allowed map[string]bool) []string {
	for _, b := range plan.keep {
		allowed[hashOf(b)] = true
	}
	before := map[string]string{}
	for _, ls := range plan.locals {
		p := rf.Place(ls.loc)
		if p.Base != nil && p.Base.Exists {
			before[ls.loc] = p.Base.Hash
		}
		base := tomb
		p.Base, p.Stale, p.Ask, p.Compared = copyOf(base), nil, false, true
		if rf.VaultVersion != "" {
			p.Vault = copyOf(base)
		} else {
			p.Vault = nil
		}
	}
	rf.KeepContents()
	if err := e.save(); err != nil {
		e.warn(fmt.Errorf("状態を書けないので、%s の置き場所のファイルは常駐が消します：%w", rf.Name, err))
		return nil
	}
	var kept []string
	for _, ls := range plan.locals {
		fi, err := e.FS.Stat(ls.loc)
		if err != nil {
			e.warn(err)
			continue
		}
		delete(e.st.Observed, ls.loc)
		if !fi.Exists {
			continue
		}
		b, err := e.FS.Read(ls.loc)
		if err != nil {
			e.warn(err)
			continue
		}
		if h := hashOf(b); !allowed[h] && before[ls.loc] != h {
			// 消す間に、ほかのプログラムが書き換えた。
			if domain.CompareTime(fi.ModTime, e.st.Skew, e.now()).After(tomb.At) {
				kept = append(kept, ls.loc) // ふつうの変更として、常駐が全 PC に届ける
				continue
			}
			e.queueBackup(rf, BackupToSend{DeletedAt: e.now(), Content: b, Kind: domain.BeforeDelete, Maker: e.st.Membership.Name})
		}
		if err := e.FS.Remove(ls.loc); err != nil {
			e.warn(err)
			e.markUncopyable(rf.Name, ls.loc, unwritable)
			continue
		}
		e.clearUncopyable(ls.loc, false)
	}
	return kept
}

// deleteThisPC は、(3) で保管庫の今の版が消した印か版が無いときに、消した印を置かずにこの PC だけを消します。
func (e *Engine) deleteThisPC(op deleteOp, v vaultSide, plan deletePlan, at time.Time) DeleteAnswer {
	t, rf := op.t, op.rf
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return DeleteAnswer{Kind: DeleteRefused, Text: deleteRefusal(err)}
	}
	have, err := e.keptKinds(t.name)
	if err != nil {
		return DeleteAnswer{Kind: DeleteRefused, Text: deleteRefusal(err)}
	}
	now := e.now()
	var puts []string
	for _, b := range plan.keep {
		if have[string(domain.BeforeDelete)+hashOf(b)] {
			continue
		}
		key, err := e.putBackupKey(t.name, BackupToSend{DeletedAt: now, Content: b, Kind: domain.BeforeDelete, Maker: e.st.Membership.Name})
		puts = append(puts, key)
		if err != nil {
			for _, k := range puts {
				if derr := e.Vault.Delete(k); derr != nil && !errors.Is(derr, domain.ErrNotFound) {
					e.warn(derr)
				}
			}
			return DeleteAnswer{Kind: DeleteRefused, Text: deleteRefusal(err)}
		}
	}
	tomb := domain.Version{At: domain.OperationTime(at, v.At)}
	if v.Known {
		tomb = v.Version
		rf.VaultVersion = v.tag
	} else {
		rf.VaultVersion = ""
	}
	rf.Unsent, rf.Unseen, rf.Relisted = nil, false, false
	rf.ClearPending()
	kept := e.removeLocals(rf, plan, tomb, map[string]bool{})
	_ = e.save()
	if len(kept) > 0 {
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeDeletionReverted})
	}
	return DeleteAnswer{Kind: DeleteThisPC, Text: thisPCText(t.name, v.Known)}
}

// keepLocalNewer は、(4) で消す操作より新しい書き換えがあるときに、消さずに書き換えを全 PC に届けます。
func (e *Engine) keepLocalNewer(op deleteOp, v vaultSide, plan deletePlan) DeleteAnswer {
	t, rf := op.t, op.rf
	win := plan.newest.Version
	if err := e.keepLost(rf, plan.locals, domain.Conflict{Winner: win, Lost: plan.lost}); err != nil {
		return DeleteAnswer{Kind: DeleteRefused, Text: deleteRefusal(err)}
	}
	if err := e.deliver(t, rf, plan.locals, v, delivery{win: win, content: plan.content, over: true}); err != nil {
		e.warn(fmt.Errorf("%s の書き換えを、まだ保管庫へ送れていません（常駐が送り直します）：%w", t.name, err))
	}
	e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeDeletionReverted})
	return DeleteAnswer{Kind: DeleteLocalNewer, Text: localNewerText(t.name)}
}

// limitCalls は、消す操作の間、保管庫とのやり取りを 1 回 DeleteCallLimit までにします。戻す関数を返します。
func (e *Engine) limitCalls() (restore func()) {
	iv, ok := e.realVault().(domain.InterruptibleVault)
	if !ok || e.Vault == nil {
		return func() {}
	}
	saved := e.Vault
	e.Vault = limitedVault{Vault: saved, real: iv, limit: DeleteCallLimit}
	return func() { e.Vault = saved }
}

// limitedVault は、呼び出しのたびに、待つ長さの上限を付けます。打ち切りの見張り（guard）は、そのまま引き継ぎます。
type limitedVault struct {
	domain.Vault // 外側（見張りで包んだもの）
	real         domain.InterruptibleVault
	limit        time.Duration
}

func (v limitedVault) with(call func(domain.Vault) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), v.limit)
	defer cancel()
	inner := v.real.WithContext(ctx)
	if w, ok := v.Vault.(interruptedVault); ok {
		if err := w.check(w.ctx.Err()); err != nil {
			return err
		}
		stop := context.AfterFunc(w.ctx, cancel)
		defer stop()
		return w.check(call(inner))
	}
	return call(inner)
}

func (v limitedVault) Get(key string) (o domain.VaultObject, err error) {
	err = v.with(func(in domain.Vault) error { o, err = in.Get(key); return err })
	return o, err
}

func (v limitedVault) Put(key string, data []byte, opt domain.PutOptions) (ver string, err error) {
	err = v.with(func(in domain.Vault) error { ver, err = in.Put(key, data, opt); return err })
	return ver, err
}

func (v limitedVault) Delete(key string) error {
	return v.with(func(in domain.Vault) error { return in.Delete(key) })
}

func (v limitedVault) List(prefix string) (keys []string, err error) {
	err = v.with(func(in domain.Vault) error { keys, err = in.List(prefix); return err })
	return keys, err
}

// ClockSkew は、元の保管庫で計った時計のずれです。
func (v limitedVault) ClockSkew() (time.Duration, bool) {
	if m, ok := v.real.(domain.SkewMeter); ok {
		return m.ClockSkew()
	}
	return 0, false
}
