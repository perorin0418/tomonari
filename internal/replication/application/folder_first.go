package application

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// ここは、置き場所のフォルダーの最初の突き合わせ（POL-0147・POL-0153）と、最初の分の印（POL-0152）です。

// firstMark は、最後に読んだ、保管庫の最初の分の印です。tag が空なら、印はありません。
type firstMark struct {
	domain.FirstMark
	tag string
}

func (m firstMark) sending() bool { return m.tag != "" && !m.Done }

func (e *Engine) firstKey(item domain.ItemName) string {
	return prefixFirst + e.objectName("folder", string(item))
}

// judgeWaiting は、読み終えるのを待っていた、最初の突き合わせの判定があるかです。
func (e *Engine) judgeWaiting(_ *domain.FolderReplica, r *folderRun) bool { return r.judging }

// finishFirst は、置き場所の最初の突き合わせを済ませます。後回しにしたものは「まだ比べていない」と覚えます。
func (e *Engine) finishFirst(f *domain.FolderReplica, r *folderRun, root string) {
	pl := f.Place(root)
	pl.First, pl.StartNow, pl.WaitingOn = true, false, ""
	e.leaveLate(f, r, root)
}

// leaveLate は、まだ比べて選ばせていないファイルを、後回しと覚えます。写し始める前に呼びます（最初の突き合わせを済ませるとき・最初の分の印を取ったとき）。
func (e *Engine) leaveLate(f *domain.FolderReplica, r *folderRun, root string) {
	pl, tv := f.Place(root), r.trees[root]
	if tv == nil {
		return
	}
	late := func(path string) {
		if p := f.Member(path).Place(root); p.Vault == nil {
			p.Late = true
		}
	}
	for path := range tv.unsure {
		late(path)
	}
	for path, ls := range tv.files {
		if !ls.settled || r.bad[e.keyOf(f, r, path)] != "" || r.check[path] {
			late(path)
		}
	}
	for path, m := range f.Members { // 無くなっていたファイルも、保管庫の中身を読めるまで決められない：書き戻さずに待つ
		p := m.Places[root]
		if p == nil || p.Was == nil {
			continue
		}
		// 続けて読めなかった回数は、別のプロセスでは分からない。比べた後に読めるようになったものも、まだ選んでいない。
		left := !tv.files[path].exists && !tv.unsure[path] && !pl.Unknown && tv.skipped(path) == "" && !r.excluded(path, false)
		if left || r.bad[e.keyOf(f, r, path)] != "" || r.check[path] {
			p.Late = true
		}
	}
}

// unreachable は、保管庫の中身を続けて読み出せなかった中のファイルかです：後回しにして、ほかを先に進めます（POL-0147）。
func (r *folderRun) unreachable(path string) bool { return r.check[path] && r.missed[path] >= 3 }

// askReason は、置き場所のファイルを、時刻で決めずに選ばせる理由です。空なら選ばせません（INV-0127・POL-0153）。
func askReason(first bool, m *domain.ReplicaFile, p *domain.Place, ls localState, v vaultSide) domain.PendingReason {
	switch {
	case !ls.exists || ls.ghost || m.Chosen && !p.Late: // 選んだときに読めなかった置き場所の中身は、選んでいない
		return ""
	case m.Chosen && m.Unsent != nil && ls.version().Same(*m.Unsent): // 選んだ中身と同じ
		return ""
	case !v.Known && v.Shared && (p.Vault != nil && p.Vault.Exists || p.Vault == nil && (!first || p.Late)):
		return domain.PendingExpired
	case v.Known && p.Vault == nil && (!first || p.Late) && !ls.version().Same(v.Version):
		return domain.PendingDiffers
	}
	return ""
}

// mustAsk は、届ける途中で見つかった、選ばせるべきファイルを集めます。
func (e *Engine) mustAsk(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, locals []localState, v vaultSide) bool {
	for _, ls := range locals {
		if why := askReason(f.Place(ls.loc).First, m, m.Place(ls.loc), ls, v); why != "" {
			if f.Choice == nil {
				f.Choice = &domain.FolderChoice{Since: e.now()}
			}
			if f.Choice.Differs == nil {
				f.Choice.Differs = map[string]domain.PendingReason{}
			}
			f.Choice.Differs[path] = why
			f.Settle(len(r.roots), false)
			return true
		}
	}
	return false
}

// judgeFirst は、最初の突き合わせが済んでいない置き場所を、保管庫と比べます。選ぶものがあれば選び待ちにします。
func (e *Engine) judgeFirst(f *domain.FolderReplica, r *folderRun) {
	r.judging = false
	if !r.listed {
		return
	}
	differs, missing := map[string]domain.PendingReason{}, map[string]bool{}
	var ready []string
	for _, root := range r.usable(f) {
		pl, tv := f.Places[root], r.trees[root]
		if pl.First || f.Batch != nil && slices.Contains(f.Batch.Places, root) {
			pl.WaitingOn = ""
			continue
		}
		if tv.looks < 2 || len(tv.unread) > 0 {
			e.again = true // 書きかけかを見分けるには、2 回見る
			return
		}
		files := len(tv.files) + len(tv.unsure)
		if files == 0 && !hadBefore(f, root) {
			e.finishFirst(f, r, root)
			continue
		}
		if !r.markRead {
			r.markDue, r.judging = true, true
			return
		}
		if files > 0 && !pl.StartNow && (f.Batch != nil || r.mark.sending()) {
			if pl.WaitingOn = r.mark.Device; pl.WaitingOn == "" {
				pl.WaitingOn = e.st.Membership.Name
			}
			continue
		}
		pl.WaitingOn = ""
		ready = append(ready, root)
	}
	if !e.fetchForFirst(f, r, ready) {
		r.judging = len(r.urgent) > 0
		return
	}
	send := map[string]bool{}
	for _, root := range ready {
		e.compareFirst(f, r, root, ready, differs, missing, send)
	}
	e.askAgain(f, r, differs, missing)
	for path := range differs { // 別の置き場所に違う中身があるなら、尋ねるのはどちらを使うかだけ：選んだ中身を「消す」で消さない
		delete(missing, path)
	}
	if len(differs)+len(missing) > 0 {
		c := f.Choice
		if c == nil {
			c = &domain.FolderChoice{Since: e.now()}
			f.Choice = c
		}
		if !maps.Equal(c.Differs, differs) {
			c.DiffersLocation, c.DiffersShared = "", false
		}
		if !maps.Equal(c.Missing, missing) {
			c.MissingAnswer = ""
		}
		c.Differs, c.Missing = differs, missing
		return
	}
	f.Choice = nil
	for _, root := range ready {
		if send[root] && r.mark.tag == "" {
			r.take = append(r.take, root)
			continue
		}
		e.finishFirst(f, r, root)
	}
}

// hadBefore は、加え直す前に、この置き場所で写していたファイルがあるかです。
func hadBefore(f *domain.FolderReplica, root string) bool {
	for _, m := range f.Members {
		if p := m.Places[root]; p != nil && p.Was != nil {
			return true
		}
	}
	return false
}

// fetchForFirst は、手元と同じパスの、保管庫の版を読み終えているかです。まだなら、先に読むものとして並べます。
func (e *Engine) fetchForFirst(f *domain.FolderReplica, r *folderRun, ready []string) bool {
	want := map[string]bool{}
	for _, root := range ready {
		tv := r.trees[root]
		for path := range tv.files {
			want[path] = true
		}
		for path := range tv.unsure {
			want[path] = true
		}
		for path, m := range f.Members {
			if p := m.Places[root]; p != nil && p.Was != nil {
				want[path] = true
			}
		}
	}
	done := true
	r.urgent = nil
	for _, path := range slices.Sorted(maps.Keys(want)) {
		if r.excluded(path, false) {
			continue
		}
		key := e.keyOf(f, r, path)
		if r.bad[key] != "" || r.unreachable(path) {
			continue
		}
		m := f.Members[path]
		if r.tags[key] == "" && !r.check[path] { // 並べた後に知らせが来たものは、読みに行く
			if m != nil || r.shared[key] {
				f.Member(path).Meta = &domain.VaultMeta{Shared: r.shared[key]}
			}
		} else if m == nil || m.Meta == nil || m.Meta.Tag != r.tags[key] || r.check[path] {
			r.check[path] = true
			r.urgent = append(r.urgent, path)
		}
		if m != nil && m.Unsent != nil && !m.Chosen {
			done = false // 同じ PC のほかの置き場所の変更を、先に届ける
		}
	}
	return done && len(r.urgent) == 0
}

// compareFirst は、置き場所 1 つを保管庫と比べ、選ばせるものと、送るものがあるかを集めます。
func (e *Engine) compareFirst(f *domain.FolderReplica, r *folderRun, root string, ready []string, differs map[string]domain.PendingReason, missing, send map[string]bool) {
	tv, pl := r.trees[root], f.Place(root)
	for path, ls := range tv.files {
		if !ls.settled || r.bad[e.keyOf(f, r, path)] != "" || r.unreachable(path) || r.excluded(path, false) {
			continue // 後回し
		}
		m, p, v := f.Members[path], &domain.Place{}, vaultSide{}
		if m != nil {
			p, v = m.Place(root), metaSide(m)
		} else {
			m = &domain.ReplicaFile{}
		}
		if why := askReason(false, m, p, ls, v); why != "" {
			differs[path] = why
			continue
		}
		if v.Known {
			if p.Vault == nil && ls.version().Same(v.Version) { // 同じ中身：あったと覚え、選び待ちの間に消したら、消したこととして届ける（POL-0153）
				p.Base, p.Was = copyOf(ls.version()), nil
				m.VaultVersion = v.tag // 見た版をもとにした変更は、上書きとして知らせない（INV-0132）
				e.st.touchFolder(f.Item)
			}
			continue
		}
		send[root] = true
		for _, o := range ready {
			if ot, there := r.trees[o].files[path]; there && ot.settled && ot.hash != ls.hash && !m.Chosen {
				differs[path] = domain.PendingDiffers
			}
		}
	}
	for path, m := range f.Members {
		p := m.Places[root]
		if p == nil || p.Was == nil || r.excluded(path, false) || r.bad[e.keyOf(f, r, path)] != "" || r.unreachable(path) || tv.unsure[path] || tv.skipped(path) != "" {
			continue
		}
		if _, there := tv.files[path]; there || pl.Unknown {
			continue
		}
		if v := metaSide(m); v.Known && v.Exists {
			missing[path] = true
		} else {
			p.Was = nil
		}
	}
}

// askAgain は、最初の突き合わせが済んだ置き場所と、最初の分を送っている置き場所で、選ばせるものを集めます。
func (e *Engine) askAgain(f *domain.FolderReplica, r *folderRun, differs map[string]domain.PendingReason, missing map[string]bool) {
	roots := r.active(f)
	for path, m := range f.Members {
		if r.excluded(path, false) || r.check[path] || r.bad[e.keyOf(f, r, path)] != "" {
			continue
		}
		v := metaSide(m)
		for _, root := range roots {
			p := m.Places[root]
			if p == nil || !p.Late && !(v.Shared && !v.Known) && (f.Places[root].First || !v.Known) {
				continue
			}
			ls, there := r.trees[root].files[path]
			if there && !ls.settled || r.trees[root].unsure[path] {
				continue
			}
			if !there && p.Late && p.Was != nil { // 後回しにしていた、無くなっていたファイル
				if f.Places[root].Unknown || r.trees[root].skipped(path) != "" {
					continue
				}
				if v.Known && v.Exists {
					missing[path] = true
				} else {
					p.Was, p.Late = nil, false
				}
				continue
			}
			if why := askReason(f.Places[root].First, m, p, ls, v); why != "" {
				differs[path] = why
			} else {
				p.Late = false
			}
		}
	}
}

// markFirst は、中のファイルを初めて送る前に、最初の分の印を確かめます。無ければ取ります（POL-0152-FIRST-BATCH-MARK）。
func (e *Engine) markFirst(f *domain.FolderReplica, r *folderRun, win domain.Version) *folderJob {
	if f.Batch != nil || r.markRead && (r.mark.tag != "" || !win.Exists) {
		return nil
	}
	if !r.markRead {
		r.markDue = true
	} else {
		r.take = r.active(f)
	}
	return e.markJob(f, r)
}

// fillBatch は、印を取った後に最初に並べたときにあった中のファイルを、最初の分とします。
func (e *Engine) fillBatch(f *domain.FolderReplica, r *folderRun) {
	b := f.Batch
	if b == nil || b.Rest != nil {
		return
	}
	for _, root := range b.Places {
		if r.trees[root] == nil {
			return
		}
	}
	b.Rest = map[string]bool{}
	for _, root := range b.Places {
		for path := range r.trees[root].files {
			b.Rest[path] = true
		}
	}
}

// trimBatch は、最初の分のうち、送り終えたもの・無くなったもの・後回しになったものを除きます。
func (e *Engine) trimBatch(f *domain.FolderReplica, r *folderRun) {
	b := f.Batch
	if b == nil || b.Rest == nil {
		return
	}
	for _, root := range b.Places {
		if p := f.Places[root]; p != nil && p.Mode == domain.PlaceUsable && slices.Contains(r.roots, root) && (p.Error != "" || r.trees[root] == nil) {
			return // 今は並べられていない：送っていないファイルが分からないので、減らさない
		}
	}
	roots := r.active(f)
	for path := range b.Rest {
		m := f.Members[path]
		if m == nil || r.excluded(path, false) || r.bad[e.keyOf(f, r, path)] != "" || r.unreachable(path) {
			delete(b.Rest, path)
			continue
		}
		wait := r.check[path]
		for _, root := range b.Places {
			if tv := r.trees[root]; tv != nil { // 初めて見たファイルは、落ち着いたか分からない：除くのは、一度試した後だけ
				ls, there := tv.files[path]
				wait = wait || tv.unread[path] || there && ls.first && !ls.settled
			}
		}
		if _, out := e.behind(f, r, path, m, roots); !out && !wait {
			delete(b.Rest, path)
		}
	}
}

// batchAlive は、最初の分を送っている置き場所が、まだ写せるかです。
func (e *Engine) batchAlive(f *domain.FolderReplica, r *folderRun) bool {
	return slices.ContainsFunc(f.Batch.Places, func(root string) bool {
		p := f.Places[root]
		return p != nil && p.Mode == domain.PlaceUsable && slices.Contains(r.roots, root)
	})
}

// markJob は、最初の分の印について、次にするやり取りを決めます。無ければ nil です。
func (e *Engine) markJob(f *domain.FolderReplica, r *folderRun) *folderJob {
	if f.Batch != nil && !e.batchAlive(f, r) {
		f.Withdraw, f.Batch = f.Batch.Tag, nil // 送っている置き場所が無くなった：取り下げる
	}
	waiting := false
	for _, p := range f.Places {
		waiting = waiting || p.WaitingOn != "" && f.Batch == nil
	}
	switch {
	case f.Withdraw != "":
		return e.dropMarkJob(f)
	case r.markDue || waiting && e.Clock.Now().Sub(r.markAt) >= firstMarkPoll:
		return e.readMarkJob(f)
	case len(r.take) > 0:
		return e.takeMarkJob(f, r)
	case f.Batch != nil && f.Batch.Rest != nil && len(f.Batch.Rest) == 0:
		return e.doneMarkJob(f, r)
	}
	return nil
}

// withdrawJob は、置き場所の指定がすべて無くなった項目の、この PC が置いた「送っている」の印を取り下げます（POL-0152）。
// 済むまで印を覚えておくので、つながらない間に外しても、つながったときに取り下げます。
func (e *Engine) withdrawJob(f *domain.FolderReplica) *folderJob {
	if f.Batch != nil {
		f.Withdraw = f.Batch.Tag
	}
	j := e.dropMarkJob(f)
	if j == nil {
		return nil
	}
	commit := j.commit
	j.commit = func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err == nil && f.State == domain.Untracked {
			f.Batch = nil
		}
		return commit(f, r, err)
	}
	return j
}

func (e *Engine) dropMarkJob(f *domain.FolderReplica) *folderJob {
	key, tag := e.firstKey(f.Item), f.Withdraw
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return nil
	}
	return &folderJob{small: true, run: func(v domain.Vault) error {
		obj, err := v.Get(key) // 消す直前に読み直す
		if errors.Is(err, domain.ErrNotFound) || err == nil && obj.Version != tag {
			return nil
		}
		if err != nil {
			return err
		}
		if err := v.Delete(key); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		return nil
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err == nil {
			f.Withdraw, r.markDue, r.judging = "", true, true
		}
		return err
	}}
}

func (e *Engine) readMarkJob(f *domain.FolderReplica) *folderJob {
	key, cipher := e.firstKey(f.Item), e.Cipher
	open := func(data []byte, v any) bool {
		b, err := cipher.Open(data)
		return err == nil && json.Unmarshal(b, v) == nil
	}
	self := e.st.Membership
	var mark firstMark
	gone := false // 印を置いた PC が、もう加わっていない
	return &folderJob{small: true, run: func(v domain.Vault) error {
		obj, err := v.Get(key)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		mark.tag = obj.Version
		if !open(obj.Data, &mark.FirstMark) {
			mark.Done = true // 読めない印では待たない
			return nil
		}
		if mark.Done || mark.DeviceID == self.DeviceID {
			return nil
		}
		if _, err := v.Get(prefixRemove + string(cipher.ObjectName("removed", mark.DeviceID))); err == nil {
			gone = true
			return nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		keys, err := v.List(prefixDevice)
		if err != nil {
			return err
		}
		for _, k := range keys {
			d, err := v.Get(k)
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			var rec deviceRecord
			if !open(d.Data, &rec) || rec.DeviceID == mark.DeviceID {
				return nil
			}
		}
		gone = true
		return nil
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err != nil {
			return err
		}
		r.mark, r.markRead, r.markDue, r.markAt, r.judging = mark, true, false, e.Clock.Now(), true
		f.Done = mark.Done
		mine := mark.DeviceID == self.DeviceID
		switch {
		case f.Batch != nil && (mark.tag != f.Batch.Tag):
			f.Batch = nil // 取り下げられていた：初めと同じに取り直す
		case f.Batch == nil && mark.sending() && (mine || mark.Device == self.Name || gone):
			f.Withdraw = mark.tag
		}
		return nil
	}}
}

func (e *Engine) putMark(f *domain.FolderReplica, done bool, opt domain.PutOptions, commit func(f *domain.FolderReplica, r *folderRun, m firstMark, err error) error) *folderJob {
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return nil
	}
	m := firstMark{FirstMark: domain.FirstMark{Device: e.st.Membership.Name, DeviceID: e.st.Membership.DeviceID, Done: done}}
	data, err := e.sealJSON(m.FirstMark)
	if err != nil {
		return nil
	}
	key := e.firstKey(f.Item)
	return &folderJob{small: true, run: func(v domain.Vault) (err error) {
		m.tag, err = v.Put(key, data, opt)
		return err
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err != nil {
			r.markDue = true // 書けたのに応答だけが途切れたのかもしれない：読み直す
		}
		return commit(f, r, m, err)
	}}
}

func (e *Engine) takeMarkJob(f *domain.FolderReplica, r *folderRun) *folderJob {
	if r.mark.tag != "" {
		r.take = nil
		return nil
	}
	if !r.verified {
		return e.verifyJob(f, r)
	}
	places := r.take
	return e.putMark(f, false, domain.PutOptions{IfNoneMatch: true}, func(f *domain.FolderReplica, r *folderRun, m firstMark, err error) error {
		r.take = nil
		if errors.Is(err, domain.ErrPrecondition) {
			return nil // ほかの PC が先に取った
		}
		if err != nil {
			return err
		}
		r.mark, r.markAt = m, e.Clock.Now()
		places := slices.DeleteFunc(slices.Clone(places), func(root string) bool { return r.trees[root] == nil }) // 今は見えない置き場所は、見えてから比べ直す
		f.Done, f.Batch = false, &domain.FirstBatch{Places: places, Tag: m.tag}
		for _, root := range places { // ここから写し始める
			if !f.Place(root).First {
				e.leaveLate(f, r, root)
			}
		}
		e.again, e.lastLocalPoll = true, time.Time{}
		return nil
	})
}

func (e *Engine) doneMarkJob(f *domain.FolderReplica, _ *folderRun) *folderJob {
	return e.putMark(f, true, domain.PutOptions{IfMatch: f.Batch.Tag}, func(f *domain.FolderReplica, r *folderRun, m firstMark, err error) error {
		b := f.Batch
		if b == nil {
			return nil
		}
		if errors.Is(err, domain.ErrPrecondition) {
			f.Batch = nil // 取り下げられていた：読み直して、取り直す
			return nil
		}
		if err != nil {
			return err
		}
		r.mark, f.Done, f.Batch, r.judging = m, true, nil, true
		for _, root := range b.Places {
			if !f.Place(root).First {
				e.finishFirst(f, r, root)
			}
		}
		return nil
	})
}

// dropFirstMarks は、参加をやめる前に、この PC が置いた「送っている」の印を消します（POL-0152）。
func (e *Engine) dropFirstMarks() {
	for _, f := range e.folderList() {
		tag := f.Withdraw
		if f.Batch != nil {
			tag = f.Batch.Tag
		}
		if tag == "" || e.Vault == nil || e.Cipher == nil {
			continue
		}
		key := e.firstKey(f.Item)
		if obj, err := e.Vault.Get(key); err == nil && obj.Version == tag {
			if err := e.Vault.Delete(key); err != nil {
				continue // 残っても、ほかの PC が、一覧に無いと気づいて消す
			}
		}
		f.Batch, f.Withdraw = nil, ""
		e.st.touchFolder(f.Item)
	}
}

// StartNow は、ほかの PC が最初の分を送り終えるのを待たずに、置き場所を今の保管庫の中身と比べ始めます（REQ-0014-07）。
func (e *Engine) StartNow(name domain.ItemName, root string) error {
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
	f := e.st.Folders[name]
	if f == nil || f.Places[root] == nil || f.Places[root].WaitingOn == "" {
		return ErrNotWaiting
	}
	f.Places[root].StartNow, f.Places[root].WaitingOn = true, ""
	e.st.touchFolder(name)
	return nil
}

// ErrNotWaiting は、最初の分を待っていない置き場所なので、待たずに始められないことを表します。
var ErrNotWaiting = errors.New("最初の分を待っている置き場所ではありません。tomonari status で確かめてください")
