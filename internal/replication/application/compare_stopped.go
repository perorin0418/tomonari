package application

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ここは、常駐が動いていないときに、gui-serve が常駐の代わりに比べる仕事です（REQ-0009-11・INV-0127）。
// 判定は、常駐が使うものと同じです（ファイルは PendingReasonOf、フォルダーは judgeFirst）。

// comparison は、このプロセスが比べた結果です。done は比べ終えて選ぶものが無かった項目、why はまだ比べられない項目の理由です。
type comparison struct {
	done map[domain.ItemName]bool
	why  map[domain.ItemName]WaitingItem
}

func (c *comparison) waiting(name domain.ItemName, reason string, stuck bool) {
	c.why[name] = WaitingItem{Name: name, Reason: reason, Stuck: stuck}
}

// apply は、常駐が比べていないことだけを見た答えに、このプロセスで比べた結果を当てます。
func (c *comparison) apply(rep PendingReport) PendingReport {
	if c == nil {
		return rep
	}
	listed := map[domain.ItemName]bool{}
	for _, it := range rep.Items {
		listed[it.Name] = true
	}
	var out []WaitingItem
	for _, w := range rep.Waiting {
		if c.done[w.Name] {
			continue
		}
		if mine, ok := c.why[w.Name]; ok {
			w = mine
		}
		listed[w.Name] = true
		out = append(out, w)
	}
	for name, w := range c.why {
		if !listed[name] {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b WaitingItem) int { return cmpName(a.Name, b.Name) })
	rep.Waiting = out
	return rep
}

func cmpName(a, b domain.ItemName) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareStopped は、names の項目（空ならすべて）を保管庫と比べ、利用者が選ぶものがあれば選び待ちにします。
// 同期はしません：置き場所には書かず、保管庫への書き込みは、比べる前にそろえる除外の記載だけです。
// retry は、書きかけか、ほかの PC が送っている途中か、つながらないので、後でもう一度比べることです。
// 1 つの項目を比べられなくても、理由を覚えて、ほかの項目を続けます。
func (e *Engine) compareStopped(names []domain.ItemName) (retry bool, c *comparison, err error) {
	c = &comparison{done: map[domain.ItemName]bool{}, why: map[domain.ItemName]WaitingItem{}}
	end, err := e.begin()
	if err != nil {
		return false, c, err
	}
	defer end()
	if e.st.Membership.State != domain.Joined || e.Cipher == nil {
		return false, c, nil
	}
	items, err := e.items()
	if err != nil {
		return false, c, err
	}
	wanted := func(it domain.SyncItem) bool {
		return it.State == ssdomain.Listed && len(configTarget(it).locs) > 0 &&
			(len(names) == 0 || slices.Contains(names, domain.ItemName(it.Name)))
	}
	folders := slices.Clone(e.folders)
	compare := func(name domain.ItemName, f func() (bool, error)) (offline bool) {
		again, err := f()
		switch {
		case errors.Is(err, domain.ErrOffline):
			return true
		case isLocalRead(err):
			c.waiting(name, "ファイルを読めません："+err.Error(), true)
		case err != nil:
			c.waiting(name, "保管庫の中身と比べられません："+err.Error(), true)
		}
		retry = retry || again
		return false
	}
	for _, it := range items {
		t := configTarget(it)
		if wanted(it) && compare(t.name, func() (bool, error) { return e.compareFileStopped(t, c) }) {
			return true, c, e.save()
		}
	}
	for _, it := range folders {
		name := domain.ItemName(it.Name)
		if wanted(it) && compare(name, func() (bool, error) { return e.compareFolderStopped(it, c) }) {
			return true, c, e.save()
		}
	}
	return retry, c, e.save()
}

func (e *Engine) compareFileStopped(t target, c *comparison) (retry bool, err error) {
	e.migrate(t)
	rf := e.replica(t.kind, t.name)
	e.syncPlaces(rf, t.locs)
	e.backOnList(rf, t.locs)
	if rf.State == domain.Untracked || rf.State == domain.Suspended {
		rf.Resume()
	}
	if rf.Pending != nil || !e.uncompared(rf, t) {
		return false, nil
	}
	var sides []domain.LocalSide
	for _, ls := range e.observeConfig(t) {
		if ls.blocked != "" { // 読めない置き場所がある：選ばせない（INV-0150）
			c.waiting(t.name, "ファイルを読めません："+ls.why.Error(), true)
			return false, nil
		}
		p := rf.Place(ls.loc)
		if k := e.classify(rf, ls); (k == changed || k == fresh) && !ls.settled {
			return true, nil // 書きかけ（INV-0104）
		}
		sides = append(sides, domain.LocalSide{Loc: ls.loc, Place: p, Now: ls.version()})
	}
	v, err := e.vaultState(t, rf)
	if err != nil {
		return false, err
	}
	if why, bad := e.st.Broken[string(t.name)]; bad {
		c.waiting(t.name, "保管庫の中身と比べられません："+why, true)
		return false, nil
	}
	if reason := domain.PendingReasonOf(sides, v.VaultSide, rf.Migrated, ""); reason != "" {
		for _, s := range sides {
			s.Place.Compared = true
		}
		e.startPending(rf, reason)
		return false, nil
	}
	c.done[t.name] = true
	return false, nil
}

// compareFolderStopped は、常駐と同じ順（除外の記載、保管庫の版の一覧、2 回の並べ、最初の分の印、judgeFirst）で比べます。
// 判定は覚えの写しに行い、選ぶものがあったときだけ、写しを覚えに戻します（置き場所を比べ終えたとは覚えません）。
func (e *Engine) compareFolderStopped(it domain.SyncItem, c *comparison) (retry bool, err error) {
	name := domain.ItemName(it.Name)
	f, r, ok := e.tendFolder(it)
	if f == nil {
		return false, nil
	}
	if f.Damaged != "" {
		c.waiting(name, "この PC の中の同期の覚えを読めません。tomonari status で直し方を確かめてください", true)
		return false, nil
	}
	if !ok || f.State == domain.Suspended || f.Choice != nil {
		return false, nil
	}
	if e.st.Gate.Held {
		c.waiting(name, e.st.Gate.Why(), true)
		return false, nil
	}
	online := e.online
	e.online = true
	defer func() { e.online = online }()

	// 除外の記載を保管庫から読み終えるまでは、比べない（POL-0148）。
	r.exclude.read = false
	wrote, err := e.syncExcludesOf(f, r, nil, false)
	if err != nil {
		return false, err
	}
	if !e.online {
		return false, domain.ErrOffline
	}
	if wrote {
		if _, err := e.items(); err != nil {
			return false, err
		}
		i := slices.IndexFunc(e.folders, func(o domain.SyncItem) bool { return domain.ItemName(o.Name) == name })
		if i < 0 {
			return false, nil
		}
		if f, r, ok = e.tendFolder(e.folders[i]); !ok {
			return false, nil
		}
	}
	if r.item.ExcludesUnreadable || len(f.Sealed) > 0 {
		c.waiting(name, "除外の指定を読めないので、比べられません", true)
		return false, nil
	}
	if !r.exclude.read {
		c.waiting(name, f.Unread, false)
		return true, nil
	}

	list := e.listJob(f, r)
	err = list.run(e.Vault)
	if errors.Is(err, domain.ErrOffline) {
		return false, err
	}
	if err := list.commit(f, r, err); err != nil {
		return false, err
	}
	for e.scanFolder(f, r); slices.ContainsFunc(r.usable(f), func(root string) bool { return len(r.trees[root].unread) > 0 }); {
		e.scanFolder(f, r)
	}
	r.meet(f)
	var first []string
	for _, root := range r.usable(f) {
		if f.Places[root].First {
			continue
		}
		first = append(first, root)
		tv := r.trees[root]
		if tv.looks < 2 || len(tv.unsure) > 0 {
			return true, nil
		}
		for _, ls := range tv.files {
			if !ls.settled {
				return true, nil // 書きかけ（INV-0104）
			}
		}
	}
	if len(first) == 0 {
		return false, nil // 置き場所の理由は、folderWaiting が出す
	}

	g, err := cloneFolder(f)
	if err != nil {
		return false, err
	}
	mark := e.readMarkJob(g)
	r.markRead = false
	err = mark.run(e.Vault)
	if errors.Is(err, domain.ErrOffline) {
		return false, err
	}
	if err := mark.commit(g, r, err); err != nil {
		return false, err
	}
	defer func() { r.take, r.judging = nil, false }()
	for range 3 { // 先に読むものがあれば、読んでから判定し直す
		e.judgeFirst(g, r)
		if !r.judging || len(r.urgent) == 0 {
			break
		}
		for _, path := range slices.Clone(r.urgent) {
			if err := e.fetchNow(g, r, path); err != nil {
				return false, err
			}
		}
	}
	if g.Choice != nil {
		g.Settle(len(r.roots), false)
		e.st.Folders[name] = g
		e.st.touchFolder(name)
		return false, nil
	}
	for _, root := range first {
		if device := g.Places[root].WaitingOn; device != "" {
			c.waiting(name, device+" が最初の分を送り終えるのを待っています", false)
			return true, nil
		}
	}
	if why, bad := e.st.Broken[string(name)]; bad {
		c.waiting(name, "保管庫の中身と比べられません："+why, true)
		return false, nil
	}
	if !e.fetchForFirst(g, r, first) {
		return len(r.urgent) > 0, nil // 同じ PC のほかの置き場所の変更を先に届ける：常駐に任せる
	}
	c.done[name] = true
	return false, nil
}

func cloneFolder(f *domain.FolderReplica) (*domain.FolderReplica, error) {
	b, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	g := &domain.FolderReplica{}
	return g, json.Unmarshal(b, g)
}

// cutOff は、常駐が残したつながりの様子で、保管庫を呼ばずに切れていると扱うかです。
// 常駐が動いていなければ、残った様子は古いので信じず、呼んで確かめます。
func (e *Engine) cutOff() bool {
	return e.st.Link.cut() && (e.DaemonRunning == nil || e.DaemonRunning())
}
