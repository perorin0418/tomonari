package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// 消す操作（INV-0151）の待ち方。
const (
	// DeleteLimit は、消す操作の全体で待つ長さです。消した印を置く前に超えたら断ります（置けた後は最後まで続ける）。
	DeleteLimit = 60 * time.Second
	// DeleteCallLimit は、保管庫とのやり取り 1 回で待つ長さです。
	DeleteCallLimit = 30 * time.Second
	// deleteRetries は、返事が切れたときの読み直しと、ほかの PC の書き込みとぶつかったときのやり直しの回数です。
	deleteRetries = 3
)

// DeleteKind は、消す操作の答えの種類です（INV-0151）。確かめの口では「〜する」、消す口では「〜した」の意味です。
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
	// Refused は、断ったことです。Ask は、確かめの窓・問いを出して消す口を呼ぶことです（消すファイルが無い・断るときは出さない）。
	// 画面と端末は、これをそのまま使い、答えの種類から自分で決めません（POL-0009・INV-0311）。
	Refused bool
	Ask     bool
}

func preview(kind DeleteKind, text, token string) DeletePreview {
	return DeletePreview{Kind: kind, Text: text, Token: token, Refused: kind == DeleteRefused, Ask: kind != DeleteRefused && kind != DeleteNothing}
}

// DeleteAnswer は、消す口の答えです。Text は利用者に見せる文で、画面と端末はそのまま出します。
type DeleteAnswer struct {
	Kind    DeleteKind
	Text    string
	Refused bool // 断った（端末は終了コード 1）
	Partial bool // フォルダーの項目で、一部の中のファイルを消せなかった（端末は終了コード 1。REQ-0017-21）
}

func answer(kind DeleteKind, text string) DeleteAnswer {
	return DeleteAnswer{Kind: kind, Text: text, Refused: kind == DeleteRefused}
}

func refusedAnswer(text string) DeleteAnswer { return answer(DeleteRefused, text) }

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
	blocked []string     // 写せない置き場所（INV-0150。変えずに残す）
	keep    [][]byte     // 消す前の版として残す、手元の中身（指紋ごとに 1 つ）
	newest  *domain.Candidate
	content []byte             // newest の中身
	lost    []domain.Candidate // newest に負けた、手元の書き換え
	local   bool               // この PC の置き場所にファイルがある
}

// lockedDelete は、状態のロックを取って f を行います（ほかのプロセスが書き換えていれば読み直してから）。
// 保管庫とのやり取りは、なるべくこの外で行います（spec/detail/model-replication.md の消す操作の口）。
// ロックを取れなければ、断る理由を返します。
func (e *Engine) lockedDelete(f func() string) string {
	done, err := e.begin()
	if err != nil {
		return deleteRefusal(err)
	}
	defer done()
	return f()
}

// PreviewDelete は、消す操作の確かめの口です。(1)〜(4) の判定だけを行い、保管庫も置き場所も変えません（INV-0151）。
// 確かめの口が「手元の書き換えの方が新しいので消さない」と答えるときも、確かめの文はふだんの文（全 PC から消します）にします
// （消す口が判定し直すため。spec/detail/features.md の STORY-0006 の決め）。
// フォルダーの項目では、中のパス（paths。無ければ中のすべて）も受け取ります（INV-0152）。
func (e *Engine) PreviewDelete(name domain.ItemName, paths ...string) DeletePreview {
	switch folder, clean, why := e.deleteFolderOf(name, paths); {
	case why != "":
		return preview(DeleteRefused, why, "")
	case folder:
		return e.previewFolder(name, clean)
	}
	var io deleteIO
	var key string
	var at time.Time
	if why := e.lockedDelete(func() string {
		at = e.now()
		op, why := e.deleteTarget(name)
		if why == "" {
			io, key = e.deleteIO(e.Clock.Now(), nil), e.objectKey(op.t.kind, op.t.name)
		}
		return why
	}); why != "" {
		return preview(DeleteRefused, why, "")
	}
	got, why := io.read(key)
	if why != "" {
		return preview(DeleteRefused, why, "")
	}
	var p DeletePreview
	if why := e.lockedDelete(func() string {
		op, why := e.deleteItem(name)
		if why != "" {
			return why
		}
		v, err := e.decodeVault(domain.ConfigFile, name, got.obj, got.err)
		if err != nil {
			return deleteRefusal(err)
		}
		plan, err := e.planDelete(op, v, at)
		if err != nil {
			return deleteRefusal(err)
		}
		text := confirmText(name, plan.kind, v.Known)
		if plan.kind == DeleteNothing {
			text = nothingText(name, !v.Known && plan.local)
		}
		token := v.tag
		if !v.Known {
			token = noVersion
		}
		p = preview(plan.kind, text, token)
		return ""
	}); why != "" {
		return preview(DeleteRefused, why, "")
	}
	return p
}

// DeleteFile は、消す操作の消す口です。token は、確かめの口が返した版の識別です。空は、確かめの口を経ない呼び出し（テストの
// 道具など）です（端末は --yes でも確かめの口を呼んで、その識別を渡します）。
// 比べる時刻は、この口が呼ばれた時刻です（INV-0125・INV-0151）。保管庫を読むことと (5) で置くことはロックの外で行い、
// 判定・状態を書くこと・置き場所を消すことだけをロックの中で行います。
// フォルダーの項目では、中のパス（paths。無ければ中のすべて）も受け取ります（INV-0152）。
func (e *Engine) DeleteFile(name domain.ItemName, token string, paths ...string) DeleteAnswer {
	switch folder, clean, why := e.deleteFolderOf(name, paths); {
	case why != "":
		return refusedAnswer(why)
	case folder:
		return e.deleteFolder(name, token, clean)
	}
	var start, at time.Time
	left := map[string]bool{} // この操作の中で置いて、片付けられずに残った版（種類と指紋）。置き直さない（INV-0151 の (5)）
	var watch *deleteWatch    // ロックの外のやり取りを、求める版の印が変わったら打ち切る見張り（REQ-0007-17）
	defer func() {
		if watch != nil {
			watch.stop()
		}
	}()
	for attempt := 0; ; attempt++ {
		// (1) 断る場面を確かめる。
		var io deleteIO
		var key string
		if why := e.lockedDelete(func() string {
			if start.IsZero() {
				start, at = e.Clock.Now(), e.now()
			}
			op, why := e.deleteTarget(name)
			if why != "" {
				return why
			}
			if err := e.ensureNotRemovedForWrite(); err != nil {
				return deleteRefusal(err)
			}
			if watch == nil {
				watch = e.deleteWatch()
			}
			io, key = e.deleteIO(start, watch), e.objectKey(op.t.kind, op.t.name)
			return ""
		}); why != "" {
			return refusedAnswer(why)
		}
		// (2) 保管庫の今の版を読む（ロックの外）。
		got, why := io.read(key)
		if why != "" {
			return refusedAnswer(why)
		}
		// (3)・(4) の判定と、(5) で置くものの用意（ロックの中）。
		var prep deletePrep
		var done *DeleteAnswer
		if why := e.lockedDelete(func() string {
			op, why := e.deleteItem(name)
			if why != "" {
				return why
			}
			v, err := e.decodeVault(domain.ConfigFile, name, got.obj, got.err)
			if err != nil {
				return deleteRefusal(err)
			}
			plan, err := e.planDelete(op, v, at)
			if err != nil {
				return deleteRefusal(err)
			}
			switch plan.kind {
			case DeleteNothing:
				a := answer(DeleteNothing, nothingText(name, !v.Known && plan.local))
				done = &a
				return ""
			case DeleteLocalNewer:
				a := e.keepLocalNewer(op, v, plan) // 書き換えを送る（ふつうの送りと同じく、ロックの中で行う）
				done = &a
				return ""
			}
			prep, err = e.prepareDelete(op, v, plan, token, at, left)
			if err != nil {
				return deleteRefusal(err)
			}
			return ""
		}); why != "" {
			return refusedAnswer(why)
		}
		if done != nil {
			return *done
		}
		// (5) 消す前の版を置き、続けて消した印を置く（ロックの外。置く直前には、ロックを取り直して確かめ直す）。
		r := e.placeOutside(io, prep)
		// (6) 置けたら、状態を書いてから置き場所を消す（ロックの中。ほかのプロセスが書いた状態を読み直してから）。
		var out DeleteAnswer
		lockErr := e.lockedErr(func() {
			if r.unsure {
				cur, err := e.decodeVault(domain.ConfigFile, name, r.got.obj, r.got.err)
				switch {
				case err != nil || r.got.err != nil && !errors.Is(r.got.err, domain.ErrNotFound):
					r.why, r.keep = unsureText, true // 読み直せない：置けたか分からないので、片付けない
				case cur.env.ID == prep.id:
					r.tag, r.unsure = cur.tag, false // 返事が切れただけで、置けていた
				default:
					r.why = deleteRefusal(r.cause) // 置けていなかった
				}
			}
			if r.why != "" || r.retry {
				if !r.keep { // 置けたか分からないときは、書けたかの確かめを常駐（settleTentative）に任せ、覚えも残す
					e.dropTentative(target{kind: domain.ConfigFile, name: name}, prep.id)
					delete(e.st.Deleting, string(name))
				}
				return
			}
			op, why := e.deleteItem(name)
			if why != "" {
				// 置いた後に一覧での扱いが変わった：置き場所は変えず、記載の比べ合いと POL-0105 に任せる。
				op = deleteOp{t: target{kind: domain.ConfigFile, name: name}, rf: e.replica(domain.ConfigFile, name), unplaced: true}
			}
			if prep.kind == DeleteThisPC {
				if why := e.stillAllowed(); why != "" {
					r.why = why // 置き場所を消す前に、断る場面になった：先に置いた版を片付けて断る
					return
				}
				if placesSig(op.rf) != prep.sig {
					r.retry = true // 判定したときからそろった版が変わった：先に置いた版を片付けて (2) からやり直す
					return
				}
				out = e.finishThisPC(op, prep)
				return
			}
			out = e.finishDelete(op, prep, r.tag)
		})
		placed := prep.tomb != nil && r.why == "" && !r.retry && !r.unsure
		if lockErr != nil && placed {
			// 消した印は置けた：この PC の置き場所は、常駐が届いた消した印を当てはめて消す。
			return answer(DeleteAll, deletedText(name, nil, nil)+"この PC の置き場所は、常駐が消します。")
		}
		if (r.why != "" && !r.keep) || r.retry {
			io.cleanup(r.puts, left, e.warn) // その回に先に置いた版を片付ける
		}
		switch {
		case lockErr != nil:
			return refusedAnswer(deleteRefusal(lockErr))
		case r.retry && attempt < deleteRetries:
			continue
		case r.retry:
			return refusedAnswer("ほかの PC の書き込みとぶつかり続けたので、消せませんでした（何も変えていません）。少し待ってから、もう一度試してください。")
		case r.why != "":
			return refusedAnswer(r.why)
		}
		return out
	}
}

// lockedErr は、状態のロックを取って f を行います。ロックを取れなければ、その誤りを返します。
func (e *Engine) lockedErr(f func()) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	f()
	return nil
}

// stillAllowed は、ロックを取り直したときに、(1) の断る場面のうち、ロックの外にいる間に変わりうるもの（加わっているか・
// 入れ替え待ちの停止・求める版の印を常駐が比べ終えていないこと・ほかの PC から外されたこと）を確かめ直します。
func (e *Engine) stillAllowed() string {
	if why := e.notJoined(); why != "" {
		return why
	}
	if err := e.st.refuse(); err != nil {
		return err.Error()
	}
	if e.HoldForUpdate && e.st.MarkUnsettled {
		return heldError{domain.DefaultHoldReason, holdHint}.Error()
	}
	e.removedCheck = false // 外されたことは、保管庫で確かめ直す
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return deleteRefusal(err)
	}
	return ""
}

// deleteTarget は、(1) の断る場面を確かめ、消す対象を返します。断るときは理由の文を返します。
func (e *Engine) deleteTarget(name domain.ItemName) (deleteOp, string) {
	if why := e.notJoined(); why != "" {
		return deleteOp{}, why
	}
	if err := e.refuse(); err != nil {
		return deleteOp{}, err.Error()
	}
	return e.deleteItem(name)
}

func (e *Engine) notJoined() string {
	m := e.st.Membership
	if m.State == domain.Joined {
		return ""
	}
	if m.RemovedBy {
		return domain.ErrRemoved.Error()
	}
	return ErrNotJoined.Error()
}

// deleteItem は、同期の一覧の今の SyncItem から、消す対象を求めます（ロックを取り直したときにも使う）。
func (e *Engine) deleteItem(name domain.ItemName) (deleteOp, string) {
	if why := e.notJoined(); why != "" {
		return deleteOp{}, why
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

// unwritable は、書けないと分かっている置き場所かを返します（INV-0150 の写せない置き場所の 1 つ）。
func (e *Engine) unwritable(loc string) bool {
	u := e.uncopy[loc]
	return u != nil && u.reason == unwritable
}

// planDelete は、(3)・(4) の判定をします。at は、口が呼ばれた時刻です。
func (e *Engine) planDelete(op deleteOp, v vaultSide, at time.Time) (deletePlan, error) {
	var plan deletePlan
	rf := op.rf
	for _, ls := range e.observePlaces(op.t.name, op.t.locs, true) {
		if ls.blocked != "" {
			e.markUncopyable(op.t.name, ls.loc, ls.blocked)
		}
		if ls.blocked != "" || e.unwritable(ls.loc) {
			plan.blocked = append(plan.blocked, ls.loc) // 書けない置き場所も、写せない置き場所として変えずに残す（INV-0150）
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
		if c := &changes[i]; c.At.After(opAt) && (plan.newest == nil || laterChange(*c, *plan.newest)) {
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

// laterChange は、変わった版 c が o より新しいかを返します。同じ秒なら、作った PC の名前、置き場所の順に文字の並びで後の方です
// （INV-0101）。
func laterChange(c, o domain.Candidate) bool {
	switch {
	case !c.At.Equal(o.At):
		return c.At.After(o.At)
	case c.Maker != o.Maker:
		return c.Maker > o.Maker
	}
	return c.Loc > o.Loc
}

// deletePrep は、(5) で置くものを、ロックの中で前もって作ったものです。
type deletePrep struct {
	kind    DeleteKind // DeleteAll か DeleteThisPC
	v       vaultSide  // 判定に使った保管庫の今の版
	writes  []vaultWrite
	tomb    *vaultWrite // 消した印（この PC だけ消すときは無い）
	tombVer domain.Version
	id      string // 消した印の書き込みの識別
	keep    [][]byte
	before  map[string]string // 置き場所ごとの、操作の前のそろった版の指紋
	sig     string            // 判定したときの、置き場所ごとのそろった版
	opAt    time.Time
	name    domain.ItemName
	locs    []string // 判定したときの置き場所（(6) で消すのは、今も指定している置き場所のうち、これにあるものだけ）
}

// prepareDelete は、(5) で置く消す前の版と消した印を、暗号化して前もって作ります。left にある版（この操作の中で置いて、
// 片付けられずに残ったもの）は置き直しません。前からある同じ中身の版は、この操作の版として置きます。
func (e *Engine) prepareDelete(op deleteOp, v vaultSide, plan deletePlan, token string, at time.Time, left map[string]bool) (deletePrep, error) {
	me, now := e.st.Membership.Name, e.now()
	p := deletePrep{kind: plan.kind, v: v, keep: plan.keep, before: map[string]string{}, sig: placesSig(op.rf), opAt: domain.OperationTime(at, v.At),
		name: op.t.name, locs: append([]string{}, op.t.locs...)}
	for _, l := range op.t.locs {
		if pl := op.rf.Places[l]; pl != nil && pl.Base != nil && pl.Base.Exists {
			p.before[l] = pl.Base.Hash
		}
	}
	var kept []BackupToSend
	changed := token != "" && token != v.tag // 確かめた後に、ほかの PC の版が届いた（token が空なのは、確かめの口を経ない呼び出し）
	if plan.kind == DeleteAll {
		b := BackupToSend{DeletedAt: now, Content: v.env.Content, Kind: domain.BeforeDelete, Maker: v.Maker}
		if changed {
			b.Kind = domain.Overwritten
		}
		kept = append(kept, b)
	}
	for _, c := range plan.keep {
		kept = append(kept, BackupToSend{DeletedAt: now, Content: c, Kind: domain.BeforeDelete, Maker: me})
	}
	for _, b := range kept {
		w, err := e.backupWrite(op.t.name, b)
		if err != nil {
			return p, err
		}
		if !left[w.kind] {
			p.writes = append(p.writes, w)
		}
	}
	if plan.kind != DeleteAll {
		return p, nil
	}
	p.id = newID()
	if changed && v.Maker != "" && v.Maker != me {
		e.queueNote(op.rf, NoteToSend{To: v.Maker, Kind: domain.NoticeOverwritten, At: now, For: p.id})
	}
	p.tombVer = domain.Version{At: p.opAt, Maker: me}
	w, err := e.envelopeWrite(op.t, envelope{Kind: op.t.kind, Name: op.t.name, DeletedAt: p.opAt, At: atOf(p.opAt), Maker: me, ID: p.id}, v)
	if err != nil {
		return p, err
	}
	p.tomb = &w
	if e.st.Deleting == nil {
		e.st.Deleting = map[string]DeletingNote{}
	}
	// 置く前に覚える（常駐が先に当てはめても、消す口が残す中身を二重に残さず、知らせもしない）。
	note := DeletingNote{ID: p.id, Base: v.tag, At: e.Clock.Now()}
	if v.Exists {
		note.Keep = append(note.Keep, v.Hash)
	}
	for _, c := range plan.keep {
		note.Keep = append(note.Keep, hashOf(c))
	}
	// 操作の前のそろった版は、保管庫の今の版か残す対象と同じときにしか消す前の版として置かないので、覚えに入れない
	// （入れると、判定の後に別の置き場所へ現れた同じ中身の書き換えを、どこにも残さずに捨ててしまう）。
	e.st.Deleting[string(op.t.name)] = note
	return p, nil
}

// placeLocs は、(6) で消す置き場所です。判定したときにも、今も指定している置き場所だけにします。
func placeLocs(p deletePrep, now []string) []string {
	was := map[string]bool{}
	for _, l := range p.locs {
		was[l] = true
	}
	var out []string
	for _, l := range now {
		if was[l] {
			out = append(out, l)
		}
	}
	return out
}

// placesSig は、置き場所ごとのそろった版と選び待ちを、比べられる文字にします。
func placesSig(rf *domain.ReplicaFile) string {
	var locs []string
	for l := range rf.Places {
		locs = append(locs, l)
	}
	sort.Strings(locs)
	s := fmt.Sprintf("pending=%v;", rf.Pending != nil)
	for _, l := range locs {
		if b := rf.Places[l].Base; b != nil {
			s += fmt.Sprintf("%s=%v:%s:%d;", l, b.Exists, b.Hash, b.At.Unix())
		} else {
			s += l + "=-;"
		}
	}
	return s
}

// placeResult は、(5) を行った結果です。
type placeResult struct {
	puts   []vaultWrite // この回に置いた（置けたかもしれない）消す前の版
	retry  bool         // ほかの PC の書き込みとぶつかったか、そろった版が変わった：(2) からやり直す
	why    string       // 断る理由
	keep   bool         // 消した印を置けたか分からない：先に置いた版を片付けない
	unsure bool         // 消した印の返事が切れた：読み直した got で、置けたかを確かめる
	got    fetched
	cause  error
	tag    string
}

// recheckPlace は、ロックを取り直して、(1) の断る場面と、判定したときからそろった版が変わっていないかを確かめ直します。
func (e *Engine) recheckPlace(p deletePrep, r *placeResult) bool {
	changed := false
	why := e.lockedDelete(func() string {
		if why := e.stillAllowed(); why != "" {
			return why
		}
		rf := e.st.Replicas[replicaKey(domain.ConfigFile, p.name)]
		changed = rf == nil || placesSig(rf) != p.sig
		return ""
	})
	switch {
	case why != "":
		r.why = why
	case changed:
		r.retry = true
	default:
		return true
	}
	return false
}

// placeOutside は、ロックの外で、消す前の版を置き、続けて条件付きの書き込みで消した印を置きます。消す前の版を置く直前と、
// 消した印を置く直前にロックを取り直して確かめ直し、断る場面になっていれば断り、そろった版が変わっていれば (2) からやり直します。
func (e *Engine) placeOutside(io deleteIO, p deletePrep) placeResult {
	var r placeResult
	if len(p.writes) > 0 && !e.recheckPlace(p, &r) {
		return r
	}
	for _, w := range p.writes {
		if io.over() {
			r.why = unreachableText
			return r
		}
		err := io.call(callLimited, func(v domain.Vault) error { _, err := v.Put(w.key, w.data, w.opt); return err })
		r.puts = append(r.puts, w) // 返事が切れただけで、置けているかもしれない
		if err != nil {
			r.why = deleteRefusal(err)
			return r
		}
	}
	if p.tomb == nil || !e.recheckPlace(p, &r) {
		return r
	}
	if io.over() {
		r.why = unreachableText
		return r
	}
	err := io.call(callLimited, func(v domain.Vault) error {
		var err error
		r.tag, err = v.Put(p.tomb.key, p.tomb.data, p.tomb.opt)
		return err
	})
	switch {
	case err == nil:
	case isPrecondition(err):
		r.retry = true
	default:
		// 返事が切れた：読み直して、置けていれば続け、置けていなければ断る（読み直せなければ、置けたか分からない）。
		r.unsure, r.cause = true, err
		r.got.err = io.call(callConfirm, func(v domain.Vault) error {
			var err error
			r.got.obj, err = v.Get(p.tomb.key)
			return err
		})
	}
	return r
}

// finishDelete は、消した印を置けた後の (6) です。60 秒を超えても最後まで続けます。
func (e *Engine) finishDelete(op deleteOp, p deletePrep, tag string) DeleteAnswer {
	t, rf := op.t, op.rf
	e.confirm(t, p.id) // 印を置けたので、負けた知らせを送れる
	rf.VaultVersion, rf.Unsent, rf.Unseen, rf.Relisted = tag, nil, false, false
	e.settleState(op)
	var kept, blocked []string
	if !op.unplaced {
		allowed := map[string]bool{}
		if p.v.Exists {
			allowed[p.v.Hash] = true
		}
		kept, blocked = e.removeLocals(rf, placeLocs(p, t.locs), p, p.tombVer, true, allowed)
	}
	delete(e.st.Deleting, string(t.name))
	_ = e.save()
	if _, err := e.sendTouch(t.name, p.tombVer.At); err != nil {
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
	return answer(DeleteAll, deletedText(t.name, blocked, kept))
}

// settleState は、消した項目の状態を、遷移のとおりにします（選び待ちを終え、置き場所のある untracked は syncing にする）。
func (e *Engine) settleState(op deleteOp) {
	rf := op.rf
	if rf.Pending != nil {
		rf.ClearPending()
	}
	if rf.State == domain.Untracked && !op.unplaced {
		rf.State = domain.Syncing
	}
}

// finishThisPC は、(3) で保管庫の今の版が消した印か版が無いときに、消した印を置かずにこの PC だけを消します。
func (e *Engine) finishThisPC(op deleteOp, p deletePrep) DeleteAnswer {
	t, rf := op.t, op.rf
	tomb := domain.Version{At: p.opAt}
	if p.v.Known {
		tomb = p.v.Version
		rf.VaultVersion = p.v.tag
	} else {
		rf.VaultVersion = ""
	}
	rf.Unsent, rf.Unseen, rf.Relisted = nil, false, false
	e.settleState(op)
	kept, _ := e.removeLocals(rf, placeLocs(p, t.locs), p, tomb, p.v.Known, map[string]bool{})
	_ = e.save()
	if len(kept) > 0 {
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeDeletionReverted})
	}
	return answer(DeleteThisPC, thisPCText(t.name, p.v.Known))
}

// placeNow は、消す直前の置き場所の見え方を、5 秒の見切りとマウントの覚えとの比べを通して求めます（INV-0150）。
func (e *Engine) placeNow(loc string) (domain.LocalFile, uncopyable, error) {
	fi, m, err := e.inspect(loc)
	if err != nil {
		return fi, unreadable, err
	}
	if memo, ok := e.st.Mounts[loc]; ok && m != nil && memo.MountRecord != *m {
		return fi, mountGone, errMountGone
	}
	if e.unwritable(loc) {
		return fi, unwritable, nil
	}
	return fi, "", nil
}

// removeLocals は、写せる置き場所のそろった版を「無い」（tomb）にして状態のファイルに書いてから、置き場所のファイルを消します。
// 消す直前に見え方を問い（5 秒の見切りとマウントの覚えとの比べ）、写せない置き場所は、ファイルもそろった版も変えずに blocked に
// 返します。消す直前の中身が、残す対象・allowed・その置き場所の操作の前のそろった版のどれとも違えば、書き換えが消す操作より
// 新しいときは消さずに kept に返し、古いか同じ秒なら、消す前の版として残して消します。
func (e *Engine) removeLocals(rf *domain.ReplicaFile, locs []string, p deletePrep, tomb domain.Version, vaultSet bool, allowed map[string]bool) (kept, blocked []string) {
	for _, b := range p.keep {
		allowed[hashOf(b)] = true
	}
	var ready []string
	for _, loc := range locs {
		if _, why, err := e.placeNow(loc); why != "" {
			if why != unwritable {
				e.markUncopyable(rf.Name, loc, why)
			}
			if err != nil {
				e.warn(fmt.Errorf("%s：%w", loc, err))
			}
			blocked = append(blocked, loc)
			continue
		}
		ready = append(ready, loc)
	}
	for _, loc := range ready {
		pl := rf.Place(loc)
		pl.Base, pl.Stale, pl.Ask, pl.Compared = copyOf(tomb), nil, false, true
		if vaultSet {
			pl.Vault = copyOf(tomb)
		} else {
			pl.Vault = nil
		}
	}
	rf.KeepContents()
	if err := e.save(); err != nil {
		e.warn(fmt.Errorf("状態を書けないので、%s の置き場所のファイルは常駐が消します：%w", rf.Name, err))
		return nil, blocked
	}
	for _, loc := range ready {
		fi, why, err := e.placeNow(loc)
		if why != "" || err != nil {
			e.warn(fmt.Errorf("%s を消す前に見え方が変わったので、常駐に任せます：%v", loc, err))
			continue
		}
		delete(e.st.Observed, loc)
		if !fi.Exists {
			continue
		}
		b, err := e.FS.Read(loc)
		if err != nil {
			e.warn(err)
			continue
		}
		if h := hashOf(b); !allowed[h] && p.before[loc] != h {
			// 消す間に、ほかのプログラムが書き換えた。
			if domain.CompareTime(fi.ModTime, e.st.Skew, e.now()).After(tomb.At) {
				kept = append(kept, loc) // ふつうの変更として、常駐が全 PC に届ける
				continue
			}
			e.queueBackup(rf, BackupToSend{DeletedAt: e.now(), Content: b, Kind: domain.BeforeDelete, Maker: e.st.Membership.Name})
		}
		if err := e.FS.Remove(loc); err != nil {
			e.warn(err)
			e.markUncopyable(rf.Name, loc, unwritable)
			continue
		}
		e.clearUncopyable(loc, false)
	}
	return kept, blocked
}

// keepLocalNewer は、(4) で消す操作より新しい書き換えがあるときに、消さずに書き換えを全 PC に届けます。
func (e *Engine) keepLocalNewer(op deleteOp, v vaultSide, plan deletePlan) DeleteAnswer {
	t, rf := op.t, op.rf
	win := plan.newest.Version
	if err := e.keepLost(rf, plan.locals, domain.Conflict{Winner: win, Lost: plan.lost}); err != nil {
		return refusedAnswer(deleteRefusal(err))
	}
	if err := e.deliver(t, rf, plan.locals, v, delivery{win: win, content: plan.content, over: true}); err != nil {
		e.warn(fmt.Errorf("%s の書き換えを、まだ保管庫へ送れていません（常駐が送り直します）：%w", t.name, err))
	}
	e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: t.name, Kind: domain.NoticeDeletionReverted})
	return answer(DeleteLocalNewer, localNewerText(t.name))
}

// fetched は、保管庫から読んだ中身と誤り（ErrNotFound なら版が無い）です。復号はロックの中で行います。
type fetched struct {
	obj domain.VaultObject
	err error
}

// deleteIO は、消す操作がロックの外で保管庫とやり取りする部品です。ロックの中で作り、状態には触れません。
type deleteIO struct {
	real  domain.Vault    // 入れ替え待ちの見張りで包む前の保管庫
	down  error           // つながらないと分かっている（印の確かめでつながらなかった）
	cut   context.Context // 求める版の印が変わったら終わる（見張りが無ければ終わらない）
	clock domain.Clock
	start time.Time
}

func (e *Engine) deleteIO(start time.Time, w *deleteWatch) deleteIO {
	io := deleteIO{real: e.realVault(), clock: e.Clock, start: start, cut: context.Background()}
	if w != nil {
		io.cut = w.ctx
	}
	if v, ok := e.Vault.(interruptedVault); ok && v.ctx.Err() != nil {
		io.down = v.why
	}
	return io
}

func (io deleteIO) over() bool { return io.clock.Now().Sub(io.start) > DeleteLimit }

// callMode は、保管庫とのやり取り 1 回の待ち方です。
type callMode int

const (
	callLimited callMode = iota // DeleteCallLimit と操作全体の残りの短い方まで。印が変わったら打ち切る
	callConfirm                 // 消した印を置けたかの読み直し：DeleteCallLimit まで。読むだけなので、印が変わっても打ち切らない
	callCleanup                 // 先に置いた版の片付け：DeleteCallLimit まで。印が変わっても片付ける
)

// call は、保管庫とのやり取りを 1 回行います。
func (io deleteIO) call(mode callMode, f func(domain.Vault) error) error {
	if io.down != nil {
		return io.down
	}
	base := io.cut
	if mode != callLimited {
		base = context.Background() // 置けたかの読み直しと片付けは、印が変わっても行う（書かない・消した版を戻すだけ）
	}
	cut := fmt.Errorf("%w：%w", domain.ErrOffline, errInterrupted)
	if base.Err() != nil {
		return cut
	}
	limit := DeleteCallLimit
	if rest := DeleteLimit - io.clock.Now().Sub(io.start); mode == callLimited && rest < limit {
		limit = rest
	}
	if limit <= 0 {
		return fmt.Errorf("%w（%w）", domain.ErrOffline, domain.ErrNoAnswer)
	}
	iv, ok := io.real.(domain.InterruptibleVault)
	if !ok {
		return f(io.real)
	}
	ctx, cancel := context.WithTimeout(base, limit)
	defer cancel()
	err := f(iv.WithContext(ctx))
	if err != nil && base.Err() != nil && !errors.Is(err, domain.ErrNotFound) && !isPrecondition(err) {
		return cut // 印が変わったので打ち切った
	}
	return err
}

// deleteWatch は、消す操作がロックの外にいる間、求める版の印を見張る流れです（REQ-0007-17・POL-0141）。
type deleteWatch struct {
	ctx  context.Context
	stop func()
}

// deleteWatch は、印が最後に読んだものから変わったら、ロックの外のやり取りを打ち切る見張りを始めます（ロックの中で呼ぶ）。
// 停止して始める常駐の組み立て（HoldForUpdate）で、打ち切れる保管庫のときだけ見張ります。
func (e *Engine) deleteWatch() *deleteWatch {
	iv, ok := e.realVault().(domain.InterruptibleVault)
	if !ok || !e.HoldForUpdate || e.Cipher == nil {
		return nil
	}
	call, cut := context.WithCancel(context.Background())
	watch, stop := context.WithCancel(context.Background())
	g := &markGuard{now: e.Clock.Now, last: e.st.Mark, cut: cut, stop: stop, done: make(chan struct{})}
	key, cipher := e.markKey(), e.Cipher
	g.read = func(ctx context.Context) (domain.VersionMark, error) { return readMark(ctx, iv, cipher, key) }
	g.lastTry, g.okAt = g.now(), g.now()
	every := e.Every
	if every == nil {
		every = func(d time.Duration) (<-chan time.Time, func()) { t := time.NewTicker(d); return t.C, t.Stop }
	}
	tick, stopTick := every(guardInterval)
	go func() {
		defer close(g.done)
		defer stopTick()
		g.watch(watch, tick)
	}()
	return &deleteWatch{ctx: call, stop: func() { stop(); <-g.done; cut() }}
}

// read は、(2) 保管庫の今の版を読みます。返事が切れたら 3 回まで読み直し、読めなければ断る理由を返します。
func (io deleteIO) read(key string) (fetched, string) {
	for tries := 0; ; tries++ {
		if io.over() {
			return fetched{}, unreachableText
		}
		var got fetched
		err := io.call(callLimited, func(v domain.Vault) error {
			var err error
			got.obj, err = v.Get(key)
			return err
		})
		switch {
		case err == nil || errors.Is(err, domain.ErrNotFound):
			got.err = err
			return got, ""
		case errors.Is(err, domain.ErrNoAnswer) && tries < deleteRetries:
			continue
		}
		return fetched{}, deleteRefusal(err)
	}
}

// cleanup は、先に置いた消す前の版を片付けます。片付けられなかった版は left に覚え、この操作の中では置き直しません
// （戻せる版が残るだけで害は無いので、ログに残す）。
func (io deleteIO) cleanup(puts []vaultWrite, left map[string]bool, warn func(error)) {
	for _, w := range puts {
		err := io.call(callCleanup, func(v domain.Vault) error { return v.Delete(w.key) })
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			left[w.kind] = true
			warn(fmt.Errorf("先に置いた消す前の版を片付けられません（戻せる版が残るだけです）：%w", err))
		}
	}
}
