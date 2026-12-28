package application

import (
	"errors"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ここは、中のファイル 1 つを比べて写すところです。比べ方は、ファイルの項目と同じです（POL-0145-MEMBER-AS-FILE）。

func memberTarget(m *domain.ReplicaFile) target {
	return target{kind: domain.FolderMember, name: m.Name}
}

// metaSide は、最後に読んだ保管庫の版を、比べる形にします。もとにした版かも、ここで決めます。
func metaSide(m *domain.ReplicaFile) vaultSide {
	var v vaultSide
	if m.Meta == nil {
		return v
	}
	v.tag, v.Known, v.Shared, v.Version = m.Meta.Tag, m.Meta.Tag != "", m.Meta.Shared, m.Meta.Now
	v.env.ID, v.env.Prev = m.Meta.ID, m.Meta.Prev
	if v.Known {
		v.Based = v.tag == m.VaultVersion
		for _, p := range m.Places {
			if p.Vault != nil && p.Vault.Same(v.Version) && p.Vault.At.Equal(v.At) {
				v.Based = true
			}
			if p.Base != nil && p.Base.At.IsZero() && p.Base.Same(v.Version) {
				p.Base.At, p.Base.Maker = v.At, v.Maker // 時刻の分からない、同じ中身の版（INV-0125）
			}
		}
	}
	return v
}

// memberFloor は、この PC のそろった版のうち、いちばん新しいものです。同期していなかった置き場所の版は使いません（POL-0149）。
func memberFloor(m *domain.ReplicaFile, locals []localState) (floor, origin *domain.Version) {
	for _, ls := range locals {
		p := m.Place(ls.loc)
		if p.Base == nil || p.Paused && !p.Base.Same(ls.version()) {
			continue
		}
		if floor == nil || p.Base.At.After(floor.At) {
			floor, origin = p.Base, p.Vault
		}
	}
	return floor, origin
}

// unsettled は、書きかけか、後回しのまままだ比べていない置き場所があるかです。
func (e *Engine) unsettled(m *domain.ReplicaFile, locals []localState) bool {
	wait := false
	for _, ls := range locals {
		if c := e.classify(m, ls); (c == changed || c == fresh) && !ls.settled {
			e.again, wait = true, true
		}
		wait = wait || m.Place(ls.loc).Late
	}
	return wait
}

// memberContent は、版の中身を、保管庫に触れずに得ます。得られなければ ok=false です。
func (e *Engine) memberContent(r *folderRun, path string, m *domain.ReplicaFile, locals []localState, hash string) (b []byte, ok bool) {
	if c, have := m.Contents[hash]; have {
		return c, true
	}
	if c, have := r.content[path]; have && hashOf(c) == hash {
		return c, true
	}
	for _, ls := range locals {
		if ls.exists && ls.hash == hash {
			if c, err := e.contentOf(ls); err == nil && hashOf(c) == hash {
				return c, true
			}
		}
	}
	return nil, false
}

// alignMember は、中のファイル 1 つを、同じ PC の中の置き場所だけでそろえます。writes が偽なら消すことだけを、真なら書くことだけを
// します。何かをしたら真を返します。
func (e *Engine) alignMember(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, roots []string, writes bool) bool {
	locals := e.localsAt(f, r, path, m, roots)
	if len(locals) == 0 || e.unsettled(m, locals) {
		return false
	}
	if done, wait := e.settleClash(f, r, path, m, locals); done || wait {
		return done
	}
	e.noteExec(r, path, m, locals)
	cands, news := e.candidates(m, locals), false
	for _, c := range cands {
		news = news || c.Loc != "" && !(c.Since == nil && m.Meta != nil && m.Meta.Tag != "" && c.Same(m.Meta.Now))
	}
	floor, origin := memberFloor(m, locals)
	if !news {
		if !writes {
			return false
		}
		return e.refillMember(f, r, path, m, locals, floor, origin)
	}
	d := domain.Decide(cands, floor, domain.VaultSide{})
	if !d.Found || d.Winner.Exists != writes {
		return false
	}
	content, ok := []byte(nil), true
	if d.Winner.Exists {
		content, ok = e.memberContent(r, path, m, locals, d.Winner.Hash)
	}
	if !ok {
		return false // 見ている間に変わった
	}
	if err := e.keepLost(m, locals, d); err != nil {
		return false
	}
	if d.Local && d.Loc != "" {
		m.Unsent, m.Unseen, m.From, m.Chosen, m.Back = copyOf(d.Winner), d.Unseen, d.Loc, false, false
		origin = m.Place(d.Loc).Vault
	}
	e.writeMember(f, r, path, m, locals, d.Winner, content, origin)
	countLost(f, path, d)
	return true
}

// refillMember は、書けていなかった置き場所と、無い置き場所を、この PC のそろった版で埋めます。中身のあったファイルが無い置き場所は、
// 無いと見えてから 2 秒たってから、手元に持つ共有の中身を写し直します（POL-0151）。
func (e *Engine) refillMember(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, floor, origin *domain.Version) bool {
	if floor == nil {
		return false
	}
	for _, ls := range locals {
		c := e.classify(m, ls)
		due := c == absent && floor.Exists && e.mayRestoreMember(f, r, ls.loc, m) && e.restoreDue(memberLoc(ls.loc, path))
		if !(c == stale || c == fresh && floor.Same(ls.version()) || c == empty && floor.Exists && !m.Relisted || due) {
			continue
		}
		if r.blocked[ls.loc][path] != "" && e.inTheWay(ls.loc, path) != "" {
			continue
		}
		var content []byte
		if floor.Exists {
			var ok bool
			if content, ok = e.memberContent(r, path, m, locals, floor.Hash); !ok {
				if m.Meta != nil && m.Meta.Tag != "" && m.Meta.Now.Same(*floor) {
					r.check[path] = true // 中身は保管庫から読む
				}
				return false
			}
		}
		e.writeMember(f, r, path, m, locals, *floor, content, origin)
		return true
	}
	return false
}

// countLost は、負けた手元の変更を、後でまとめて知らせるために数えます。
func countLost(f *domain.FolderReplica, path string, d domain.Conflict) {
	told := map[domain.OverwriteKind]bool{}
	for _, c := range d.Lost {
		kind := domain.NoticeOverwritten
		if !c.Exists {
			kind = domain.NoticeDeletionReverted
		}
		if !told[kind] {
			told[kind] = true
			f.Lose(kind, path)
		}
	}
}

// inTheWay は、書く先に消せないものがあれば、その理由を返します。空のフォルダーは消します。
func (e *Engine) inTheWay(root, path string) string {
	fs := e.folderFS()
	t, ok, err := fs.StatIn(root, path)
	if errors.Is(err, domain.ErrInTheWay) {
		if fs.RemoveEmptyDir(root, path) == nil {
			t, ok, err = fs.StatIn(root, path)
		}
	}
	switch {
	case errors.Is(err, domain.ErrInTheWay):
		return skipInTheWay
	case ok && t.Path != path:
		return skipCase
	}
	return ""
}

// writeMember は、勝った版をそろった版として先に覚えてから、置き場所に当てます。書けなかった置き場所は、次の見回りで書き直します。
// 中身のあったファイルが無い置き場所は、無いと見えてから 2 秒たつまで書きません（POL-0151）。
func (e *Engine) writeMember(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, win domain.Version, content []byte, origin *domain.Version) {
	win.Before = ""
	wait, restore := map[string]bool{}, map[string]bool{}
	for _, ls := range locals {
		p := m.Place(ls.loc)
		if win.Exists && e.classify(m, ls) == absent {
			restore[ls.loc] = true
			wait[ls.loc] = !(e.mayRestoreMember(f, r, ls.loc, m) && e.restoreDue(memberLoc(ls.loc, path)))
		}
		p.Base, p.Stale, p.Paused = copyOf(win), nil, false
		if p.Vault == nil && origin != nil {
			p.Vault = copyOf(*origin)
		}
		if !win.Same(ls.version()) {
			p.Stale = copyOf(ls.version())
		}
	}
	if win.Exists && content != nil {
		e.keep(m, win.Hash, true, content)
	} else {
		m.KeepContents()
	}
	if !win.Exists {
		m.Exec = nil
	}
	for _, ls := range locals {
		if m.Place(ls.loc).Stale != nil && !wait[ls.loc] {
			e.applyMember(f, r, path, m, ls, win, content, restore[ls.loc])
		}
	}
	e.applyExec(f, r, path, m, locals)
}

// mayRestoreMember は、置き場所に無い中のファイルを写し直してよいかです（POL-0151）。フォルダーの写しが syncing で、除外を
// 読み終えていて、置き場所の最初の突き合わせが済んでいるときだけです（最初の突き合わせが済んでいない置き場所は、POL-0153 で写す）。
func (e *Engine) mayRestoreMember(f *domain.FolderReplica, r *folderRun, root string, m *domain.ReplicaFile) bool {
	pl := f.Places[root]
	return f.State == domain.Syncing && r.exclude.read && pl != nil && pl.First && !m.Relisted
}

// applyMember は、1 つの置き場所のファイルを書くか消します。並べたときから変わっていれば、次の見回りに回します（POL-0154）。
// restore なら、無くなったファイルの写し直しとして、同じ名前のファイルが無いときだけ置きます（POL-0151）。
func (e *Engine) applyMember(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, ls localState, win domain.Version, content []byte, restore bool) {
	root, fs, p := ls.loc, e.folderFS(), m.Place(ls.loc)
	tv := r.trees[root]
	if tv == nil || !e.mountOK(f, r, root) {
		return
	}
	now, there, err := fs.StatIn(root, path)
	was := ls.version()
	if err != nil || there != was.Exists || there && (now.Path != path || now.Size != ls.size || !now.ModTime.Equal(ls.mod)) {
		if !win.Exists {
			return
		}
		if why := e.inTheWay(root, path); why != "" {
			r.block(root, path, why)
			return
		}
		if there || was.Exists {
			return
		}
	}
	if win.Exists {
		var on *bool
		if tv.bits && m.Exec != nil {
			on = &m.Exec.On
		}
		mod := time.Time{}
		if win.At.Unix() > 0 {
			mod = win.At.Add(e.st.Skew)
		}
		if restore {
			err = e.placeMember(root, path, content, mod) // 同じ名前のファイルが無いときだけ置く（POL-0151）
			if err == nil && on != nil && *on {
				err = fs.SetExec(root, path, true)
			}
		} else {
			err = fs.WriteIn(root, path, content, mod, on)
		}
	} else {
		err = fs.RemoveIn(root, path)
	}
	switch {
	case errors.Is(err, domain.ErrExists):
		return // ほかのプログラムが先に置いた：次の見回りでふつうに判定する
	case errors.Is(err, domain.ErrInTheWay):
		r.block(root, path, skipInTheWay)
		return
	case err != nil:
		e.warn(err)
		e.markUncopyable(f.Item, root, unwritable)
		return
	}
	e.clearUncopyable(root, false)
	e.learnRootMount(f.Item, root)
	delete(r.blocked[root], path)
	delete(r.obs[root], path)
	p.Stale, p.Exec = nil, nil
	if !win.Exists {
		delete(tv.files, path)
		delete(tv.exec, path)
		for i := strings.LastIndexByte(path, '/'); i > 0; i = strings.LastIndexByte(path[:i], '/') {
			if err := fs.RemoveEmptyDir(root, path[:i]); err != nil {
				break
			}
		}
		return
	}
	if t, ok, err := fs.StatIn(root, path); err == nil && ok {
		tv.files[path] = localState{loc: root, path: path, exists: true, hash: win.Hash, size: t.Size, mod: t.ModTime, settled: true}
		tv.exec[path] = t.Exec
		if r.obs[root] != nil {
			r.obs[root][path] = seenFile{size: t.Size, mod: t.ModTime, changed: t.Changed, hash: win.Hash, read: e.Clock.Now()}
		}
	}
}

// noteExec は、置き場所で実行権が変わったことを見つけます（POL-0159-EXEC-BIT）。
func (e *Engine) noteExec(r *folderRun, path string, m *domain.ReplicaFile, locals []localState) {
	for _, ls := range locals {
		tv, p := r.trees[ls.loc], m.Place(ls.loc)
		if tv == nil || !tv.bits || !ls.exists || !ls.settled {
			continue
		}
		on, there := tv.exec[path]
		if !there || p.Exec != nil && *p.Exec == on {
			continue
		}
		switch {
		case p.Exec != nil, m.Exec == nil && (m.Meta == nil || m.Meta.Tag == "" || !m.Meta.Now.Exists):
			m.Exec = &domain.ExecMark{On: on, At: domain.CompareTime(e.now(), 0, e.now()), Unsent: p.Exec != nil}
			p.Exec = &on
		}
	}
}

// takeExec は、保管庫の実行権の方が新しければ、それを使います。
func takeExec(m *domain.ReplicaFile) {
	v := m.Meta
	if v == nil || v.Tag == "" || !v.Now.Exists {
		return
	}
	if m.Exec == nil || v.ExecAt.After(m.Exec.At) || !m.Exec.Unsent {
		m.Exec = &domain.ExecMark{On: v.Exec, At: v.ExecAt}
	} else if m.Exec.On == v.Exec {
		m.Exec.Unsent = false
	}
}

// applyExec は、置き場所の実行権を、決まった値にそろえます。
func (e *Engine) applyExec(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState) {
	if m.Exec == nil {
		return
	}
	for _, ls := range locals {
		tv, p := r.trees[ls.loc], m.Place(ls.loc)
		if tv == nil || !tv.bits || p.Stale != nil || p.Base == nil || !p.Base.Exists {
			continue
		}
		cur, there := tv.exec[path]
		if !there {
			continue
		}
		if cur != m.Exec.On {
			if !e.mountOK(f, r, ls.loc) {
				continue
			}
			if err := e.folderFS().SetExec(ls.loc, path, m.Exec.On); err != nil {
				e.warn(err)
				continue
			}
			tv.exec[path] = m.Exec.On
		}
		on := m.Exec.On
		p.Exec = &on
	}
}

// liveOf は、中のファイルの、今いちばん新しい版です。
func (e *Engine) liveOf(m *domain.ReplicaFile, locals []localState) domain.Version {
	v := metaSide(m)
	floor, _ := memberFloor(m, locals)
	if m.Relisted && !v.Known {
		floor = nil
	}
	return domain.Decide(e.candidates(m, locals), floor, v.VaultSide).Winner
}

// family は、同じパスがファイルでもフォルダーでもあるときの、相手のパスです。
func (r *folderRun) family(f *domain.FolderReplica, path string) (top string, below []string) {
	if r.under == nil || r.underOf != len(f.Members) {
		r.under, r.underOf = map[string][]string{}, len(f.Members)
		for p := range f.Members {
			for i := range len(p) {
				if p[i] == '/' && f.Members[p[:i]] != nil {
					r.under[p[:i]] = append(r.under[p[:i]], p)
				}
			}
		}
	}
	if len(r.under) == 0 {
		return "", nil
	}
	if b := r.under[path]; len(b) > 0 {
		return path, b
	}
	for i := range len(path) {
		if path[i] == '/' && len(r.under[path[:i]]) > 0 {
			return path[:i], r.under[path[:i]]
		}
	}
	return "", nil
}

// settleClash は、同じパスがファイルでもフォルダーでもあるとき、比べる時刻の新しい方を使い、負けた方を消した印に替えます
// （POL-0154-FOLDER-ROUND）。wait は、まだ読んでいない版があるので待つことです。
func (e *Engine) settleClash(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState) (done, wait bool) {
	top, below := r.family(f, path)
	if top == "" || r.excluded(top, false) {
		return false, false
	}
	roots := r.active(f)
	file := f.Members[top]
	fileAt := e.localsAt(f, r, top, file, roots)
	fv := e.liveOf(file, fileAt)
	if !fv.Exists {
		return false, false
	}
	var best domain.Version
	var live []string
	ready := !r.check[top] && !e.unsettled(file, fileAt)
	for _, p := range below {
		if r.excluded(p, false) {
			continue
		}
		bm := f.Members[p]
		ls := e.localsAt(f, r, p, bm, roots)
		v := e.liveOf(bm, ls)
		if !v.Exists {
			continue
		}
		ready = ready && !r.check[p] && !e.unsettled(bm, ls)
		live = append(live, p)
		if best.At.Before(v.At) || best.At.Equal(v.At) && best.Maker < v.Maker || !best.Exists {
			best = v
		}
	}
	if len(live) == 0 {
		return false, false
	}
	if !ready || len(r.strange) > 0 {
		return false, true
	}
	win, losers := best, []string{top}
	if fv.At.After(best.At) || fv.At.Equal(best.At) && fv.Maker > best.Maker {
		win, losers = fv, live
	}
	for _, p := range losers {
		e.loseTo(f, r, p, win, roots)
	}
	return true, false
}

// loseTo は、中のファイルを、勝った版の比べる時刻で消したことにします。中身は消す前の版として残します。
func (e *Engine) loseTo(f *domain.FolderReplica, r *folderRun, path string, win domain.Version, roots []string) {
	m := f.Members[path]
	locals := e.localsAt(f, r, path, m, roots)
	v := metaSide(m)
	kept := map[string]bool{v.Hash: v.Known && v.Exists} // 保管庫の版は、消した印を送るときに残す
	keep := func(hash string, maker string) {
		if hash == "" || kept[hash] {
			return
		}
		if b, ok := e.memberContent(r, path, m, locals, hash); ok {
			kept[hash] = true
			e.queueBackup(m, BackupToSend{DeletedAt: e.now(), Content: b, Kind: domain.BeforeDelete, Maker: maker, Exec: m.Exec != nil && m.Exec.On, By: win.Maker, ErasedAt: win.At})
		}
	}
	if m.Unsent != nil && m.Unsent.Exists {
		keep(m.Unsent.Hash, m.Unsent.Maker)
	}
	for _, ls := range locals {
		if ls.exists {
			keep(ls.hash, e.st.Membership.Name)
		}
	}
	gone := domain.Version{At: win.At, Maker: e.st.Membership.Name, Before: v.Hash}
	m.Unsent, m.Chosen, m.Unseen, m.Back, m.From, m.VaultVersion = &gone, true, false, false, "", v.tag
	e.writeMember(f, r, path, m, locals, gone, nil, nil)
}

// stepMember は、中のファイル 1 つを、保管庫の版と比べて、次にするやり取りを決めます。無ければ nil です。
func (e *Engine) stepMember(f *domain.FolderReplica, r *folderRun, path string) (*folderJob, error) {
	m := f.Members[path]
	if m == nil || r.excluded(path, false) {
		return nil, nil
	}
	key := e.keyOf(f, r, path)
	if m.Meta == nil {
		m.Meta = &domain.VaultMeta{Shared: r.shared[key]}
		if r.tags[key] != "" {
			r.check[path] = true
		}
	}
	if r.bad[key] != "" {
		return nil, nil // 保管庫の中身を使えない：替わるまで比べない
	}
	if r.check[path] {
		return e.getJob(f, r, path), nil
	}
	v := metaSide(m)
	t := memberTarget(m)
	e.settleTentative(t, v)
	if j, err := e.queueJob(f, r, path, m); j != nil || err != nil {
		return j, err
	}
	locals := e.localsAt(f, r, path, m, r.active(f))
	if len(locals) == 0 || e.unsettled(m, locals) {
		return nil, nil
	}
	if done, wait := e.settleClash(f, r, path, m, locals); wait {
		return nil, nil
	} else if done {
		if _, below := r.family(f, path); len(below) > 0 {
			r.todo = append(append([]string{}, below...), r.todo...)
		}
		r.redo(path)
		return nil, nil
	}
	e.noteExec(r, path, m, locals)
	takeExec(m)
	if e.mustAsk(f, r, path, m, locals, v) {
		return nil, nil
	}
	var cands []domain.Candidate
	for _, c := range e.candidates(m, locals) {
		if c.Since != nil || c.Loc == "" || !v.Known || !c.Same(v.Version) {
			cands = append(cands, c)
		}
	}
	if m.Unsent == nil {
		cands = append(cands, e.remembered(m, locals, v)...)
	}
	floor, _ := memberFloor(m, locals)
	if floor != nil && !v.Known && m.Relisted {
		floor = nil
	}
	d := domain.Decide(cands, floor, v.VaultSide)
	if !d.Found {
		for _, ls := range locals { // 共有にも無い：「無い」をそろった版として覚える（POL-0149）
			p := m.Place(ls.loc)
			if !ls.exists && (v.Shared || p.Paused) && (p.Base == nil || p.Base.Exists) {
				p.Base, p.Vault, p.Paused = &domain.Version{}, &domain.Version{}, false
			}
		}
		return nil, nil
	}
	late := d.Local && !d.Winner.Exists && e.now().Sub(d.Winner.At) > domain.Retention
	if late && !v.Exists {
		d.Put = false
	}
	content, have := []byte(nil), true
	if d.Winner.Exists {
		content, have = e.memberContent(r, path, m, locals, d.Winner.Hash)
	}
	if !have && (d.Put || writesNeeded(m, locals, d.Winner)) {
		if v.Known && v.Same(d.Winner) {
			return e.getJob(f, r, path), nil
		}
		return nil, nil // 手元の中身が、見ている間に変わった
	}
	if d.Put {
		return e.putPlan(f, r, path, m, locals, v, d, content, late)
	}
	if writesNeeded(m, locals, d.Winner) && e.excludesMoved(f, r) {
		r.exclude.stale, r.halted, e.again, e.lastLocalPoll = true, true, true, time.Time{}
		return nil, nil // 受け取っている間に除外が変わった：読み直すまで書かない（POL-0155）
	}
	if err := e.keepLost(m, locals, d); err != nil {
		return nil, nil
	}
	if err := e.keepUnsaid(f, m, locals, v, d); err != nil {
		return nil, nil
	}
	e.takeVault(f, r, path, m, locals, v, d.Winner, content)
	countLost(f, path, d)
	if e.execPending(m, v) {
		return e.execPlan(f, r, path, m, locals, v)
	}
	return e.queueJob(f, r, path, m)
}

// keepUnsaid は、負けた変更としては数えないが、このまま消すと戻せなくなる中身を残します（INV-0105）。
func (e *Engine) keepUnsaid(f *domain.FolderReplica, m *domain.ReplicaFile, locals []localState, v vaultSide, d domain.Conflict) error {
	exec := m.Exec != nil && m.Exec.On
	if m.SelfRemoved && v.Known && !v.At.After(m.RelistedAt) && v.Maker != e.st.Membership.Name {
		// 自分で外した項目が一覧に戻って、手元の中身が置き換わる・消える：変えていなくても残して知らせる。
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
			keep := BackupToSend{DeletedAt: e.now(), Content: b, Kind: keptAs(d.Winner), Exec: exec}
			if p := m.Place(ls.loc); p.Base != nil {
				keep.Maker = p.Base.Maker
			}
			if !d.Winner.Exists {
				keep.By, keep.ErasedAt = d.Winner.Maker, d.Winner.At
			}
			if len(lost) == 0 {
				_, path, _ := domain.SplitMember(m.Name)
				f.Lose(domain.NoticeOverwritten, path)
			}
			lost[ls.hash] = true
			e.queueBackup(m, keep)
		}
	}
	if m.Chosen {
		return nil
	}
	for _, c := range e.candidates(m, locals) { // この PC で消したことが負けた・両方で消した：消す前の版も残す
		if d.Winner.Exists && !e.unsentBefore(m, c.Before, d.Winner) {
			continue // 届いている中身か、勝った中身と同じ：残さなくても失われない
		}
		if c.Exists || c.Before == "" || !c.Change || e.now().Sub(c.At) > domain.Retention {
			continue
		}
		if b, ok := m.Contents[c.Before]; ok {
			me := e.st.Membership.Name
			e.queueBackup(m, BackupToSend{DeletedAt: c.At, Content: b, Kind: domain.BeforeDelete, Maker: me, Exec: exec, By: me, ErasedAt: c.At})
			break
		}
	}
	return nil
}

// unsentBefore は、消す前の版が、保管庫に届けたことのない中身かです。
func (e *Engine) unsentBefore(m *domain.ReplicaFile, before string, win domain.Version) bool {
	for _, p := range m.Places {
		if p.Vault != nil && p.Vault.Hash == before {
			return false
		}
	}
	return before != win.Hash
}

func writesNeeded(m *domain.ReplicaFile, locals []localState, win domain.Version) bool {
	for _, ls := range locals {
		if !win.Same(ls.version()) || m.Place(ls.loc).Stale != nil {
			return true
		}
	}
	return false
}

// takeVault は、保管庫へ送るものが無いときに、置き場所を勝った版にそろえます。
func (e *Engine) takeVault(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, v vaultSide, win domain.Version, content []byte) {
	win.Before = ""
	m.Unsent, m.Chosen, m.Back, m.From, m.VaultVersion = nil, false, false, "", v.tag
	var origin *domain.Version
	if v.Known || v.Shared {
		origin, m.Relisted, m.SelfRemoved = &win, false, false
	}
	e.writeMember(f, r, path, m, locals, win, content, origin)
	if origin != nil {
		for _, ls := range locals {
			p := m.Place(ls.loc)
			p.Vault, p.Ask, p.Compared = copyOf(win), false, true
		}
	}
}

// execPending は、実行権だけを送るかです。
func (e *Engine) execPending(m *domain.ReplicaFile, v vaultSide) bool {
	return v.Known && v.Exists && m.Unsent == nil && m.Exec != nil && m.Exec.Unsent && m.Exec.On != m.Meta.Exec
}

func (e *Engine) execPlan(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, v vaultSide) (*folderJob, error) {
	content, ok := e.memberContent(r, path, m, locals, v.Hash)
	if !ok {
		return e.getJob(f, r, path), nil
	}
	if !r.verified {
		return e.verifyJob(f, r), nil
	}
	return e.putJob(f, r, path, m, v, v.Version, content, newID(), time.Time{})
}

// putPlan は、勝った版を保管庫へ送る用意をします。置き換えられる中身と負けた知らせは、書く前に送り待ちに覚えます（INV-0105）。
func (e *Engine) putPlan(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, v vaultSide, d domain.Conflict, content []byte, late bool) (*folderJob, error) {
	win, over := d.Winner, d.VaultLost || m.Back && v.Known && v.Exists && !v.Same(d.Winner) // 戻す版は、いまの中身に必ず勝つ（REQ-0016-04）
	replaces := v.Known && v.Exists && (over || !win.Exists)
	var old []byte
	if replaces {
		var ok bool
		if old, ok = e.memberContent(r, path, m, locals, v.Hash); !ok {
			return e.getJob(f, r, path), nil // 残す中身を読んでから
		}
	}
	if !r.verified {
		return e.verifyJob(f, r), nil
	}
	if j := e.markFirst(f, r, win); j != nil {
		return j, nil
	}
	if !e.touchFor(f, r, win) {
		return nil, nil
	}
	if err := e.keepLost(m, locals, d); err != nil {
		return nil, nil
	}
	id, now := newID(), e.now()
	exec := v.Known && v.Exists && m.Meta.Exec
	switch before, had := m.Contents[win.Before]; {
	case replaces:
		b := BackupToSend{DeletedAt: now, Content: old, Kind: keptAs(win), Maker: v.Maker, For: id, Exec: exec}
		if !win.Exists {
			b.By, b.ErasedAt = win.Maker, win.At
			if !over && !late && !m.Chosen {
				b.DeletedAt = win.At
				if had && win.Before != "" && win.Before != v.Hash {
					b.Content, b.Maker = before, e.st.Membership.Name
				}
			}
		}
		e.queueBackup(m, b)
		if over && had && !win.Exists && !late && !m.Chosen && win.Before != "" && e.unsentBefore(m, win.Before, v.Version) {
			e.queueBackup(m, BackupToSend{DeletedAt: win.At, Content: before, Kind: domain.BeforeDelete, Maker: win.Maker, For: id, Exec: exec, By: win.Maker, ErasedAt: win.At}) // 届いていない書き換えの後に消した
		}
	case had && !win.Exists && win.Before != "" && !late:
		e.queueBackup(m, BackupToSend{DeletedAt: win.At, Content: before, Kind: domain.BeforeDelete, Maker: win.Maker, For: id, By: win.Maker, ErasedAt: win.At})
	}
	if over && !v.Resent && !m.Chosen && v.Maker != "" && v.Maker != e.st.Membership.Name {
		kind := domain.NoticeOverwritten
		if m.Back {
			kind = domain.NoticeRestoredOver
		} else if !v.Exists {
			kind = domain.NoticeDeletionReverted
		}
		e.queueNote(m, NoteToSend{To: v.Maker, Kind: kind, At: now, For: id})
	}
	var origin *domain.Version
	for _, ls := range locals {
		if p := m.Place(ls.loc); origin == nil && p.Vault != nil {
			origin = p.Vault
		}
	}
	if d.Loc != "" {
		m.From = d.Loc
	}
	m.Unsent, m.Unseen = copyOf(win), d.Unseen
	e.writeMember(f, r, path, m, locals, win, content, origin)
	countLost(f, path, d)
	erased := time.Time{}
	if !win.Exists {
		if erased = win.At; late || m.Chosen {
			erased = now
		}
	}
	return e.putJob(f, r, path, m, v, win, content, id, erased)
}

// touchFor は、項目の記載の比べる時刻を、これから届ける変更のうちいちばん新しいもので 1 回だけ進めます。記載がほかの PC の
// 新しい記載に置き換わったら、次の見回りで決め直します（INV-0128・POL-0154）。
func (e *Engine) touchFor(f *domain.FolderReplica, r *folderRun, win domain.Version) bool {
	at := time.Time{}
	if !win.Resent {
		at = win.At
	}
	for _, m := range f.Members {
		if m.Unsent != nil && !m.Unsent.Resent && m.Unsent.At.After(at) {
			at = m.Unsent.At
		}
	}
	if at.IsZero() {
		return true
	}
	listed, err := e.sendTouch(f.Item, at)
	if err != nil || !listed {
		r.halted = true
		if errors.Is(err, domain.ErrOffline) {
			e.wentOffline(err)
		}
		return false
	}
	return true
}

// putJob は、中のファイルの版を、条件付きで保管庫に書きます。書けたら、配ったことのある印も置きます。
func (e *Engine) putJob(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, v vaultSide, win domain.Version, content []byte, id string, erased time.Time) (*folderJob, error) {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return nil, err
	}
	key, shared := e.keyOf(f, r, path), e.sharedKey(m.Name)
	env := envelope{Kind: domain.FolderMember, Name: f.Item, Path: path, Exists: win.Exists, At: atOf(win.At), Maker: win.Maker, Resent: win.Resent, ID: id, DeletedAt: erased}
	if win.Exists {
		env.Content = content
		if m.Exec != nil {
			env.Exec, env.ExecAt = m.Exec.On, m.Exec.At
		}
	}
	if v.env.ID != "" {
		env.Prev = append(append([]string{}, v.env.Prev...), v.env.ID)
		env.Prev = env.Prev[max(0, len(env.Prev)-maxPrev):]
	}
	data, err := e.sealJSON(env)
	if err != nil {
		return nil, err
	}
	mark, err := e.sealJSON(envelope{Kind: domain.FolderMember, Name: f.Item, Path: path})
	if err != nil {
		return nil, err
	}
	opt := domain.PutOptions{IfNoneMatch: !v.Known, IfMatch: v.tag}
	if !win.Exists {
		opt.Tags = map[string]string{ExpireTagKey: expireTag(erased, e.now())}
	}
	needMark, marked, tag := !r.shared[key], false, ""
	return &folderJob{run: func(vault domain.Vault) (err error) {
		if tag, err = vault.Put(key, data, opt); err != nil || !needMark {
			return err
		}
		if _, merr := vault.Put(shared, mark, domain.PutOptions{IfNoneMatch: true}); merr == nil || errors.Is(merr, domain.ErrPrecondition) {
			marked = true // 置けなければ、次の見回りで置き直す
		}
		return nil
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		m := f.Members[path]
		if err != nil {
			r.check[path] = true // 届いたかもしれない・ほかの PC が先に書いた：読み直して決め直す
			if errors.Is(err, domain.ErrPrecondition) {
				r.redo(path)
				return nil
			}
			return err
		}
		r.tags[key] = tag
		if marked {
			r.shared[key] = true
		}
		if m == nil {
			return nil
		}
		sent := win
		sent.Before = ""
		m.Meta = &domain.VaultMeta{Tag: tag, Now: sent, Exec: env.Exec, ExecAt: env.ExecAt, ID: id, Prev: env.Prev}
		m.VaultVersion, m.Relisted = tag, false
		if m.Unsent != nil && m.Unsent.Same(sent) && m.Unsent.At.Equal(sent.At) {
			m.Unsent, m.Chosen, m.Back, m.From = nil, false, false, ""
		}
		if m.Exec != nil && m.Exec.At.Equal(env.ExecAt) {
			m.Exec.Unsent = false
		}
		for _, root := range r.active(f) {
			if p := m.Place(root); p.Base != nil {
				p.Vault, p.Ask, p.Compared = copyOf(sent), false, true
			}
		}
		e.confirm(memberTarget(m), id)
		m.KeepContents()
		r.redo(path)
		return nil
	}}, nil
}

// queueJob は、残した中身と負けた知らせを、1 つ送ります。配ったことのある印がまだなら、それも置きます。
func (e *Engine) queueJob(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile) (*folderJob, error) {
	k := replicaKey(domain.FolderMember, m.Name)
	key := e.keyOf(f, r, path)
	put := func(name string, data []byte, opt domain.PutOptions, done func(q *QueueEntry)) (*folderJob, error) {
		if err := e.ensureNotRemovedForWrite(); err != nil {
			return nil, err
		}
		if !r.verified {
			return e.verifyJob(f, r), nil
		}
		return &folderJob{small: true, run: func(v domain.Vault) error {
			_, err := v.Put(name, data, opt)
			if opt.IfNoneMatch && errors.Is(err, domain.ErrPrecondition) {
				return nil
			}
			return err
		}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
			if err != nil {
				return err
			}
			if q := e.st.Queue[k]; q != nil || done == nil {
				if done != nil {
					done(q)
					e.dropEmpty(k)
				} else {
					r.shared[key] = true
				}
			}
			r.redo(path)
			return nil
		}}, nil
	}
	if m.Meta != nil && m.Meta.Tag != "" && !r.shared[key] {
		mark, err := e.sealJSON(envelope{Kind: domain.FolderMember, Name: f.Item, Path: path})
		if err != nil {
			return nil, err
		}
		return put(e.sharedKey(m.Name), mark, domain.PutOptions{IfNoneMatch: true}, nil)
	}
	q := e.st.Queue[k]
	if q == nil {
		return nil, nil
	}
	defer e.dropEmpty(k)
	for i := 0; i < len(q.Backups); i++ {
		b := q.Backups[i]
		if b.For != "" {
			continue
		}
		if e.now().Sub(b.DeletedAt) > domain.Retention {
			q.Backups = append(q.Backups[:i:i], q.Backups[i+1:]...)
			i--
			continue
		}
		kind := b.Kind
		if kind == "" {
			kind = domain.BeforeDelete
		}
		name, data, opt, err := e.backupObject(m.Name, b, kind)
		if err != nil {
			return nil, err
		}
		return put(name, data, opt, func(q *QueueEntry) {
			for j, o := range q.Backups {
				if o.For == "" && o.DeletedAt.Equal(b.DeletedAt) && o.Kind == b.Kind && string(o.Content) == string(b.Content) {
					q.Backups = append(q.Backups[:j:j], q.Backups[j+1:]...)
					return
				}
			}
		})
	}
	for _, n := range q.Notes {
		if n.For != "" {
			continue
		}
		name, data, opt, err := e.noteObject(m.Name, n)
		if err != nil {
			return nil, err
		}
		return put(name, data, opt, func(q *QueueEntry) {
			for j, o := range q.Notes {
				if o == n {
					q.Notes = append(q.Notes[:j:j], q.Notes[j+1:]...)
					return
				}
			}
		})
	}
	return nil, nil
}
