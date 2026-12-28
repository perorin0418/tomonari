package application

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// folderJob は、フォルダーの項目の、保管庫との 1 回のやり取りです。run はロックを放して、commit はロックを取り直して呼びます。
type folderJob struct {
	run    func(v domain.Vault) error
	commit func(f *domain.FolderReplica, r *folderRun, err error) error
	small  bool   // 区切りの数に数えない
	path   string // 送り受けする中のファイル（無ければ空）
}

// roundFolders は、フォルダーの項目を 1 回見回ります（POL-0154-FOLDER-ROUND）。保管庫とのやり取りは WorkFolders に任せます。
func (e *Engine) roundFolders(noticed map[string]bool, full bool) error {
	budget := folderSlice
	stop := time.Now().Add(folderSpan)
	seen := map[domain.ItemName]bool{}
	for _, it := range e.folders {
		seen[domain.ItemName(it.Name)] = true
		f, r, ok := e.tendFolder(it)
		if f != nil && f.Damaged != "" {
			e.noticeSealed(f, r) // 覚えを読めない項目でも、除外の送り受けは続ける（POL-0148）
		}
		if f == nil || f.Damaged != "" {
			continue
		}
		e.st.touchFolder(f.Item)
		for k := range noticed {
			r.noticed(e, f.Item, k)
		}
		if full {
			r.listed, r.full, r.markDue = false, true, true
		}
		if f.Removed {
			if !f.Purged || full || noticed[r.entryKey] {
				f.Purged, r.purging = false, true
			}
			continue
		}
		if !ok {
			continue
		}
		e.noticeSealed(f, r)
		if f.State == domain.Suspended {
			continue
		}
		if !f.EverRead || !r.exclude.read && !e.excludesKnown(f, r) {
			if e.online {
				e.again = true
			}
			continue
		}
		if !r.scanned(f) {
			e.scanFolder(f, r)
		}
		r.meet(f)
		e.fillBatch(f, r)
		e.dropExcluded(f, r)
		if e.online && r.exclude.read {
			e.judgeFirst(f, r)
		}
		f.Settle(len(r.roots), false)
		if f.Choice == nil {
			budget = e.alignFolder(f, r, budget, stop)
		}
		r.todo = nil
		r.halted = false
		e.countLeft(f, r)
	}
	for name, f := range e.st.Folders { // 種類が変わった・一覧から記載ごと無くなった
		if !seen[name] && !f.Removed && e.kindChanged(name) {
			if f.Damaged != "" {
				f = e.forgetDamaged(name)
			}
			e.leaveFolder(f, e.runOf(name), domain.NoticeKindChanged)
			e.runOf(name).purging = true
			e.st.touchFolder(name)
		}
	}
	return e.save()
}

// kindChanged は、フォルダーとして写していた項目が、今はファイルの項目かです（POL-0158-KIND-CONFLICT）。
func (e *Engine) kindChanged(name domain.ItemName) bool {
	_, listed := e.entryFiles[name]
	return listed
}

// excludesKnown は、保管庫と比べられない間も、同じ PC の中だけなら写してよいかです：前に一度でも読み終えていて、手元の記載を読める。
func (e *Engine) excludesKnown(f *domain.FolderReplica, r *folderRun) bool {
	return f.EverRead && !r.item.ExcludesUnreadable
}

func (r *folderRun) scanned(f *domain.FolderReplica) bool {
	for _, root := range r.roots {
		if p := f.Places[root]; r.trees[root] == nil && p.Mode != domain.PlaceDriveLost && p.Mode != domain.PlaceOverlapped && p.Error == "" {
			return false
		}
	}
	return true
}

// noticed は、保管庫の変更の知らせを、読み直すものとして覚えます。
func (r *folderRun) noticed(e *Engine, item domain.ItemName, key string) {
	switch {
	case strings.HasPrefix(key, e.folderPrefix(prefixMember, item)):
		delete(r.bad, key)
		if p, ok := r.keys[key]; ok {
			r.check[p] = true
		} else {
			r.strange[key] = true
		}
	case key == e.firstKey(item):
		r.markDue = true
	}
}

// keyOf は、中のファイルの保管庫での名前を返し、持ち主のパスを覚えます。
func (e *Engine) keyOf(f *domain.FolderReplica, r *folderRun, path string) string {
	k := e.objectKey(domain.FolderMember, domain.MemberName(f.Item, path))
	r.keys[k] = path
	delete(r.strange, k)
	return k
}

// dropExcluded は、除外に当たる中のファイルの同期をやめます。手元は変えません（POL-0156-EXCLUDED-PURGED）。
func (e *Engine) dropExcluded(f *domain.FolderReplica, r *folderRun) {
	for path, m := range f.Members {
		if !r.excluded(path, false) {
			continue
		}
		for _, p := range m.Places {
			p.Paused, p.Late, p.Stale, p.Absent, p.Gone = true, false, nil, nil, time.Time{}
			if p.Vault == nil {
				p.Base = nil // 一度も届いていない：同期に戻ったら、新しいファイルとして送る
			}
		}
		m.Unsent, m.Chosen, m.Back, m.Contents = nil, false, false, nil
		delete(e.st.Queue, replicaKey(domain.FolderMember, m.Name))
		if m.Meta != nil && (m.Meta.Tag != "" || m.Meta.Shared) {
			r.purge[path] = true
		}
		if f.Batch != nil {
			delete(f.Batch.Rest, path)
		}
	}
}

// alignFolder は、置き場所どうしと、分かっている保管庫の版とを、この PC の中でそろえます。消すことを先に済ませます（POL-0154）。
func (e *Engine) alignFolder(f *domain.FolderReplica, r *folderRun, budget int, stop time.Time) int {
	roots := r.active(f)
	if len(roots) == 0 {
		return budget
	}
	paths := slices.Sorted(maps.Keys(f.Members))
	for _, writes := range []bool{false, true} {
		for _, path := range paths {
			m := f.Members[path]
			if m == nil || r.excluded(path, false) {
				continue
			}
			if budget <= 0 || time.Now().After(stop) {
				e.again = true
				return budget
			}
			if e.alignMember(f, r, path, m, roots, writes) {
				budget--
			}
		}
	}
	return budget
}

// countLeft は、届け残りの数を数え、保管庫とやり取りするパスを並べます。消したことを先にします。
func (e *Engine) countLeft(f *domain.FolderReplica, r *folderRun) {
	f.Left, f.Out = 0, 0
	var gone, rest, later []string
	roots := r.active(f)
	for _, path := range slices.Sorted(maps.Keys(f.Members)) {
		m := f.Members[path]
		if r.excluded(path, false) {
			if r.purge[path] {
				f.Left++
			}
			continue
		}
		in, out := e.behind(f, r, path, m, roots)
		if out {
			f.Out++
		}
		if in || out {
			f.Left++
		}
		queued := e.st.Queue[replicaKey(domain.FolderMember, m.Name)] != nil
		if !in && !out && !queued && !r.check[path] {
			continue
		}
		if r.failed[path] {
			later = append(later, path) // いつも誤りになるもので、ほかを待たせない
		} else if m.Unsent != nil && !m.Unsent.Exists || m.Meta != nil && m.Meta.Tag != "" && !m.Meta.Now.Exists {
			gone = append(gone, path)
		} else {
			rest = append(rest, path)
		}
	}
	e.trimBatch(f, r)
	f.Left += len(r.strange)
	r.todo = slices.Concat(gone, rest, later)
}

// behind は、中のファイルに、取り込み残し（in）と送り残し（out）があるかです。
func (e *Engine) behind(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, roots []string) (in, out bool) {
	if m.Unsent != nil {
		return false, true
	}
	if m.Exec != nil && m.Exec.Unsent {
		out = true
	}
	for _, ls := range e.localsAt(f, r, path, m, roots) {
		p := m.Place(ls.loc)
		if ls.exists && !ls.settled {
			continue
		}
		if r.blocked[ls.loc][path] != "" {
			continue // 書く先に別のものがある：飛ばしたもの
		}
		c := e.classify(m, ls)
		out = out || c == changed || c == fresh
		if m.Meta != nil && m.Meta.Tag != "" {
			in = in || c == stale || c == empty && m.Meta.Now.Exists || c == same && !p.Base.Same(m.Meta.Now) || p.Vault == nil && c == same
		} else if r.listed && c == same && p.Base.Exists {
			out = out || m.Meta == nil || !m.Meta.Shared
		}
	}
	return in, out
}

// WorkFolders は、フォルダーの項目の、保管庫との送り受けを 1 区切り行います（POL-0155-BULK-IN-SLICES）。状態のロックは、
// やり取りの間は放します。続きがあれば more です。
func (e *Engine) WorkFolders() (more bool, err error) { return e.workFolders(nil) }

// workFolders は、WorkFolders の中身です。limit があれば、それが終わったときも送り受けを打ち切ります。
func (e *Engine) workFolders(limit context.Context) (more bool, err error) {
	if e.Vault == nil || !e.working.CompareAndSwap(false, true) {
		return false, nil
	}
	defer e.working.Store(false)
	start := e.Clock.Now()
	first := true
	var errs error
	for n := 0; n < folderSlice; {
		if n > 0 && e.Clock.Now().Sub(start) >= folderSpan {
			return true, errs
		}
		var item domain.ItemName
		var job *folderJob
		var v domain.Vault
		var ctx context.Context
		var cancel context.CancelFunc
		var seq uint64
		err := e.locked(func() error {
			for _, f := range e.folderList() {
				r := e.runOf(f.Item)
				if first {
					r.verified = false
				}
				if e.Clock.Now().Before(r.wait) {
					continue
				}
				j, err := e.nextJob(f, r)
				if err != nil {
					if errors.Is(err, domain.ErrOffline) || errors.Is(err, domain.ErrRemoved) {
						return err
					}
					errs = errors.Join(errs, fmt.Errorf("%s：%w", f.Item, err))
					continue
				}
				if j == nil {
					continue
				}
				item, job = f.Item, j
				break
			}
			first = false
			if job == nil {
				return nil
			}
			if err := e.save(); err != nil { // 送り待ちと残す中身を、送る前に覚える
				return err
			}
			base := e.ending
			if base == nil {
				base = context.Background()
			}
			ctx, cancel = context.WithCancel(base)
			if limit != nil {
				stop, off := context.AfterFunc(limit, cancel), cancel
				cancel = func() { stop(); off() }
			}
			e.cutWork, v, seq = cancel, e.realVault(), e.connSeq
			if iv, ok := v.(domain.InterruptibleVault); ok {
				v = iv.WithContext(ctx)
			}
			return nil
		})
		if errors.Is(err, domain.ErrOffline) || errors.Is(err, domain.ErrRemoved) || errors.Is(err, errNotNow) {
			return false, errs
		}
		if err != nil {
			return false, errors.Join(errs, err)
		}
		if job == nil {
			return false, errs
		}
		if !job.small {
			n++
		}
		ioErr := e.runJob(job, v)
		cut := ctx.Err() != nil
		cancel()
		err = e.locked(func() error {
			e.cutWork = nil
			f := e.st.Folders[item]
			if cut || f == nil || seq != e.connSeq {
				return errNotNow // 停止・参加をやめたなどで打ち切った：結果を使わず、後で比べ直す
			}
			if errors.Is(ioErr, domain.ErrOffline) {
				e.wentOffline(ioErr)
			}
			defer e.st.touchFolder(item)
			r := e.runOf(item)
			err := job.commit(f, r, ioErr)
			switch ok := ioErr == nil || err == nil; {
			case errors.Is(ioErr, domain.ErrOffline):
			case !ok:
				r.erred(e.Clock.Now())
			case job.path != "" && !r.failed[job.path]:
				r.fails = 0 // 送る前の確かめや、誤りになったものを読み直せただけでは、直ったとみなさない
			}
			if job.path != "" {
				if err != nil {
					r.failed[job.path] = true
				} else if m := f.Members[job.path]; m == nil || m.Unsent == nil {
					delete(r.failed, job.path)
				}
			}
			return err
		})
		switch {
		case err == nil:
		case errors.Is(err, errNotNow), errors.Is(err, domain.ErrOffline), errors.Is(err, domain.ErrRemoved):
			return false, errs
		default:
			errs = errors.Join(errs, fmt.Errorf("%s：%w", item, err))
		}
	}
	return true, errs
}

// runJob は、別のプロセスの送り受けと重ならないように、やり取りを 1 つ行います。
func (e *Engine) runJob(job *folderJob, v domain.Vault) error {
	if e.WorkLock != nil {
		unlock, err := e.WorkLock()
		if err != nil {
			return err
		}
		defer unlock()
	}
	return job.run(v)
}

// errNotNow は、今は保管庫とやり取りしないことを表します。
var errNotNow = errors.New("今はフォルダーの項目を届けません")

// locked は、ロックを取り、フォルダーの項目を写してよい間だけ op を呼びます。
func (e *Engine) locked(op func() error) error {
	done, err := e.begin()
	if err != nil {
		return err
	}
	defer done()
	if e.st.Membership.State != domain.Joined || e.st.Gate.Held || e.st.MarkUnsettled || !e.online || e.Cipher == nil {
		if e.cutWork != nil {
			e.cutWork = nil
		}
		return errNotNow
	}
	e.guard(true) // ロックを取っている間の保管庫の呼び出しも、印を見張りながら行い、長引いたら打ち切る（POL-0140）
	return op()
}

// nextJob は、項目の、次にするやり取りを決めます。無ければ nil です。
func (e *Engine) nextJob(f *domain.FolderReplica, r *folderRun) (*folderJob, error) {
	if f.Damaged != "" {
		return nil, nil
	}
	if r.purging {
		return e.purgeFolderJob(f, r, func() bool {
			return f.Removed && (r.item.State == ssdomain.Removed || r.item.Kind != ssdomain.FolderItem)
		})
	}
	if !f.Removed && f.State == domain.Untracked && (f.Batch != nil || f.Withdraw != "") {
		return e.withdrawJob(f), nil
	}
	if f.Removed || f.State == domain.Untracked || f.State == domain.Suspended || !r.exclude.read || r.exclude.stale || r.halted ||
		e.waitEntries[domain.ItemName(e.entryFiles[f.Item])] {
		return nil, nil
	}
	if j := e.markJob(f, r); j != nil {
		return j, nil
	}
	if !r.listed {
		return e.listJob(f, r), nil
	}
	for len(r.urgent) > 0 {
		p := r.urgent[0]
		r.urgent = r.urgent[1:]
		if r.check[p] {
			return e.getJob(f, r, p), nil
		}
	}
	if len(r.urgent) == 0 && e.judgeWaiting(f, r) {
		if e.judgeFirst(f, r); len(r.urgent) > 0 {
			return e.nextJob(f, r)
		}
		if f.Settle(len(r.roots), false); f.Choice == nil {
			r.meet(f)
			e.alignFolder(f, r, folderSlice, time.Now().Add(folderSpan))
		}
		e.countLeft(f, r)
		if j := e.markJob(f, r); j != nil {
			return j, nil
		}
	}
	if j := e.purgeMemberJob(f, r); j != nil {
		return j, nil
	}
	again := "" // 前に読み出せなかったもの：ほかを先にする
	for k := range r.strange {
		switch _, known := r.keys[k]; {
		case known || r.bad[k] != "":
			delete(r.strange, k)
		case r.missed[k] > 0:
			again = k
		default:
			return e.learnJob(f, r, k), nil // 結果を使うまで、覚えから外さない（打ち切られたら、続きで読み直す）
		}
	}
	if f.Choice != nil {
		return nil, nil // 選ぶまで、どのファイルも写さない（POL-0153）
	}
	for len(r.todo) > 0 {
		path := r.todo[0]
		r.todo = r.todo[1:]
		j, err := e.stepMember(f, r, path)
		if j != nil {
			j.path = path
		}
		if j != nil || err != nil || r.halted {
			return j, err
		}
		delete(r.content, path)
	}
	e.tellLost(f)
	if f.Batch != nil && len(f.Batch.Rest) == 0 {
		if j := e.markJob(f, r); j != nil {
			return j, nil
		}
	}
	if again != "" {
		return e.learnJob(f, r, again), nil
	}
	return nil, nil
}

// again は、途中のパスを、次の区切りの先頭に戻します。
func (r *folderRun) redo(path string) { r.todo = append([]string{path}, r.todo...) }

// verifyJob は、送る・消す前に、保管庫と手元の除外の記載が、読み終えたときのままかを確かめます（POL-0148）。
func (e *Engine) verifyJob(f *domain.FolderReplica, r *folderRun) *folderJob {
	prefix := e.folderPrefix(prefixExclude, f.Item)
	r.restart()
	var tags map[string]string
	return &folderJob{small: true, run: func(v domain.Vault) (err error) {
		tags, err = v.ListVersions(prefix)
		return err
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		_, id, lerr := e.localExcludes(f.Item)
		if err == nil && lerr == nil && id == r.exclude.local && maps.Equal(tags, r.exclude.tags) {
			r.verified = true
			e.countLeft(f, r)
			return nil
		}
		r.exclude.read, f.Unread = false, unreadYet
		e.again, e.lastLocalPoll = true, time.Time{}
		return err
	}}
}

// restart は、取り出しかけたやり取りをやめて、並びから決め直させます。
func (r *folderRun) restart() { r.urgent = nil }

// listJob は、保管庫の、項目の中のファイルと配った印を並べます。full なら、残した版と配った印の持ち主も調べます。
func (e *Engine) listJob(f *domain.FolderReplica, r *folderRun) *folderJob {
	members, shared, old := e.folderPrefix(prefixMember, f.Item), e.folderPrefix(prefixMemberShared, f.Item), e.folderPrefix(prefixMemberBackup, f.Item)
	full := r.full
	var tags, marks, kept map[string]string
	return &folderJob{small: true, run: func(v domain.Vault) (err error) {
		if tags, err = v.ListVersions(members); err != nil {
			return err
		}
		if marks, err = v.ListVersions(shared); err != nil {
			return err
		}
		if full {
			kept, err = v.ListVersions(old)
		}
		return err
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err != nil {
			return err
		}
		for path := range f.Members {
			e.keyOf(f, r, path)
		}
		r.tags, r.shared, r.listed = tags, map[string]bool{}, true
		ids := map[string]string{}
		for k, p := range r.keys {
			ids[strings.TrimPrefix(k, members)] = p
		}
		clear(r.stray)
		for k := range marks {
			id := strings.TrimPrefix(k, shared)
			r.shared[members+id] = true
			if _, ok := ids[id]; !ok && full {
				r.stray[id] = k
			}
		}
		for k := range kept {
			id, _, _ := strings.Cut(strings.TrimPrefix(k, old), "/")
			if p, ok := ids[id]; !ok {
				r.stray[id] = k
			} else if r.excluded(p, false) {
				r.purge[p] = true
			}
		}
		for k, tag := range tags {
			if p, ok := r.keys[k]; !ok {
				if r.bad[k] != tag {
					delete(r.bad, k)
					r.strange[k] = true
				}
			} else if m := f.Members[p]; r.excluded(p, false) {
				r.purge[p] = true
			} else if m == nil || m.Meta == nil || m.Meta.Tag != tag {
				r.check[p] = true
			}
		}
		for p, m := range f.Members {
			k := e.keyOf(f, r, p)
			if tags[k] == "" {
				m.Meta = &domain.VaultMeta{Shared: r.shared[k]}
				delete(r.check, p)
				if r.excluded(p, false) && r.shared[k] {
					r.purge[p] = true
				}
			}
		}
		if full {
			r.full = false
		}
		e.countLeft(f, r)
		return nil
	}}
}

// learnJob は、パスの分からない中のファイルを読みます。
func (e *Engine) learnJob(f *domain.FolderReplica, r *folderRun, key string) *folderJob {
	var obj domain.VaultObject
	return &folderJob{run: func(v domain.Vault) (err error) {
		obj, err = v.Get(key)
		return err
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			r.missed[key]++
			return err
		}
		delete(r.missed, key)
		delete(r.strange, key)
		if err != nil {
			return nil
		}
		var env envelope
		if err := e.openJSON(obj.Data, &env); err != nil {
			r.bad[key] = obj.Version
			e.broken(f.Item, fmt.Errorf("保管庫の中身を復号できません：%w", err))
			return nil
		}
		if env.Kind != domain.FolderMember || env.Name != f.Item || !domain.SafeMemberPath(env.Path) ||
			e.objectKey(domain.FolderMember, domain.MemberName(f.Item, env.Path)) != key {
			r.bad[key] = obj.Version // 使ってはいけないパスか、別の名前の場所に置いたもの（POL-0160-MEMBER-PATH）
			return nil
		}
		e.gotMember(f, r, env.Path, env, obj)
		return nil
	}}
}

// getJob は、中のファイルの保管庫の版を読みます。
func (e *Engine) getJob(f *domain.FolderReplica, r *folderRun, path string) *folderJob {
	key := e.keyOf(f, r, path)
	shared := e.sharedKey(domain.MemberName(f.Item, path))
	var obj domain.VaultObject
	var missing, marked bool
	return &folderJob{run: func(v domain.Vault) (err error) {
		obj, err = v.Get(key)
		if errors.Is(err, domain.ErrNotFound) {
			missing = true
			if _, err = v.Get(shared); errors.Is(err, domain.ErrNotFound) {
				return nil
			}
			marked = err == nil
		}
		return err
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err != nil {
			r.missed[path]++
			return err
		}
		delete(r.missed, path)
		if missing {
			delete(r.check, path)
			delete(r.tags, key)
			r.shared[key] = marked
			if m := f.Members[path]; m != nil {
				m.Meta = &domain.VaultMeta{Shared: marked}
				r.redo(path)
			}
			return nil
		}
		var env envelope
		if derr := e.openJSON(obj.Data, &env); derr != nil || env.Kind != domain.FolderMember || domain.MemberName(env.Name, env.Path) != domain.MemberName(f.Item, path) {
			delete(r.check, path)
			r.bad[key] = obj.Version
			if derr == nil {
				derr = errMisplaced
			}
			e.broken(f.Item, fmt.Errorf("%s の保管庫の中身を使えません：%w", path, derr))
			return nil
		}
		e.gotMember(f, r, path, env, obj)
		return nil
	}}
}

// gotMember は、読んだ版を覚えます。写すかは、もう一度決め直します（受け取っている間に、除外や置き場所が変わったかもしれないため）。
func (e *Engine) gotMember(f *domain.FolderReplica, r *folderRun, path string, env envelope, obj domain.VaultObject) {
	key := e.keyOf(f, r, path)
	delete(r.check, path)
	delete(r.bad, key)
	r.tags[key] = obj.Version
	if r.excluded(path, false) {
		r.purge[path] = true
		if f.Members[path] == nil {
			return
		}
	}
	m := f.Member(path)
	v := sideOf(env, obj)
	m.Meta = &domain.VaultMeta{Tag: obj.Version, Now: v.Version, Exec: env.Exec, ExecAt: env.ExecAt, ID: env.ID, Prev: env.Prev}
	delete(r.content, path)
	if env.Exists {
		r.content[path] = append([]byte{}, env.Content...)
	}
	if !r.excluded(path, false) {
		r.redo(path)
	}
}

// purgeMemberJob は、除外に当たった中のファイルを、保管庫から消します（配った印 → 版 → 残した版の順。POL-0156）。
func (e *Engine) purgeMemberJob(f *domain.FolderReplica, r *folderRun) *folderJob {
	for _, rf := range e.excludeFiles(f.Item) {
		if rf.Unsent != nil {
			return nil // この PC で足した除外が届いて勝ったと分かるまでは、消さない
		}
	}
	for path := range r.purge {
		if !r.excluded(path, false) {
			delete(r.purge, path)
			continue
		}
		return e.deleteMember(f, r, path)
	}
	for id, sample := range r.stray {
		var obj domain.VaultObject
		return &folderJob{small: true, run: func(v domain.Vault) (err error) {
			if obj, err = v.Get(sample); errors.Is(err, domain.ErrNotFound) {
				return nil
			}
			return err
		}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
			if err != nil {
				return err
			}
			delete(r.stray, id)
			var rec struct {
				Path string `json:"q"`
			}
			_ = e.openJSON(obj.Data, &rec) // 読めなければ、どのファイルのものか分からないまま残す
			if domain.SafeMemberPath(rec.Path) && e.memberID(f.Item, rec.Path) == id && r.excluded(rec.Path, false) {
				r.purge[rec.Path] = true
			}
			return nil
		}}
	}
	return nil
}

func (e *Engine) deleteMember(f *domain.FolderReplica, r *folderRun, path string) *folderJob {
	name := domain.MemberName(f.Item, path)
	key, shared, old := e.keyOf(f, r, path), e.sharedKey(name), e.backupPrefix(name)
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return nil
	}
	if !r.verified {
		return e.verifyJob(f, r)
	}
	return &folderJob{run: func(v domain.Vault) error { return deleteAll(v, []string{shared, key}, old) },
		commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
			if err != nil {
				return err
			}
			delete(r.purge, path)
			delete(r.tags, key)
			delete(r.shared, key)
			delete(r.check, path)
			if m := f.Members[path]; m != nil {
				m.Meta, m.VaultVersion = &domain.VaultMeta{}, ""
			}
			e.countLeft(f, r)
			return nil
		}}
}

// deleteAll は、あるものだけを、keys・prefix の下の順に消します。無いキーを消し直すと、消したことの知らせで消し合いが続くためです。
func deleteAll(v domain.Vault, keys []string, prefix string) error {
	for _, k := range keys {
		have, err := v.List(k)
		if err != nil {
			return err
		}
		if !slices.Contains(have, k) {
			continue
		}
		if err := v.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	if prefix == "" {
		return nil
	}
	old, err := v.List(prefix)
	if err != nil {
		return err
	}
	for _, k := range old {
		if err := v.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	return nil
}

// purgeFolderJob は、外した・種類の負けた項目の中身を、保管庫から区切って消します（POL-0105・POL-0158）。
func (e *Engine) purgeFolderJob(f *domain.FolderReplica, r *folderRun, still func() bool) (*folderJob, error) {
	current, err := e.entryIsCurrent(f.Item)
	if err != nil {
		return nil, err
	}
	if !current || !still() {
		r.purging = false // 記載をそろえてから、次の見回りで決め直す
		return nil, nil
	}
	if err := e.ensureNotRemovedForWrite(); err != nil {
		return nil, err
	}
	prefixes, mark := e.folderPrefixes(f.Item)
	left := false
	return &folderJob{run: func(v domain.Vault) (err error) {
		left, err = purgeSome(v, prefixes, mark)
		return err
	}, commit: func(f *domain.FolderReplica, r *folderRun, err error) error {
		if err == nil && !left {
			r.purging, f.Purged = false, true
		}
		return err
	}}, nil
}

func (e *Engine) folderPrefixes(item domain.ItemName) (prefixes []string, mark string) {
	for _, p := range []string{prefixMemberShared, prefixMember, prefixMemberBackup} {
		prefixes = append(prefixes, e.folderPrefix(p, item))
	}
	return prefixes, e.firstKey(item)
}

// purgeSome は、接頭辞の下を順に、1 区切り分だけ消します。残っていれば left です。
//
// 最初の分の印（mark）は、始めに見たときから変わっていなければ消します（足し直した項目で、ほかの PC が取り直した印を消さないため。POL-0105）。
func purgeSome(v domain.Vault, prefixes []string, mark string) (left bool, err error) {
	was, err := markVersion(v, mark)
	if err != nil {
		return true, err
	}
	n := 0
	for _, prefix := range prefixes {
		keys, err := v.List(prefix)
		if err != nil {
			return true, err
		}
		for _, k := range keys {
			if n++; n > folderSlice {
				return true, nil
			}
			if err := v.Delete(k); err != nil && !errors.Is(err, domain.ErrNotFound) {
				return true, err
			}
		}
	}
	if was == "" {
		return false, nil
	}
	if now, err := markVersion(v, mark); err != nil || now != was {
		return err != nil, err
	}
	if err := v.Delete(mark); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return true, err
	}
	return false, nil
}

// markVersion は、最初の分の印の、保管庫での版です。無ければ空です。
func markVersion(v domain.Vault, mark string) (string, error) {
	obj, err := v.Get(mark)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	return obj.Version, err
}

// purgeOtherKind は、一覧にある項目の、記載と違う種類の中身を保管庫から消します（POL-0158-KIND-CONFLICT）。
func (e *Engine) purgeOtherKind(files []domain.SyncItem, noticed map[string]bool, full bool) error {
	due := func(it domain.SyncItem) bool {
		return it.State == ssdomain.Listed && it.Kind != "" && (full || noticed[e.entryKeyOf(domain.ItemName(it.Name))])
	}
	for _, it := range files {
		if !due(it) {
			continue
		}
		name := domain.ItemName(it.Name)
		prefixes, mark := e.folderPrefixes(name)
		for left := true; left; {
			current, err := e.entryIsCurrent(name)
			if err != nil {
				return err
			}
			if !current {
				break
			}
			if err := e.ensureNotRemovedForWrite(); err != nil {
				return err
			}
			if left, err = purgeSome(e.Vault, prefixes, mark); err != nil {
				return err
			}
		}
	}
	for _, it := range e.folders {
		if !due(it) {
			continue
		}
		name := domain.ItemName(it.Name)
		k := replicaKey(domain.ConfigFile, name)
		if rf := e.st.Replicas[k]; rf != nil && !rf.Removed {
			delete(e.st.Queue, k)
			rf.RemoveItem(false)
		}
		if _, err := e.purgeVault(name); err != nil {
			return err
		}
	}
	return nil
}

// expireMembers は、30 日を過ぎた、中のファイルの消した印を消します。配ったことのある印を置いてから消します（INV-0129）。
func (e *Engine) expireMembers() error {
	for _, f := range e.folderList() {
		r := e.runOf(f.Item)
		if f.State != domain.Syncing || !r.listed || !r.exclude.read {
			continue
		}
		for path, m := range f.Members {
			if m.Meta == nil || m.Meta.Tag == "" || m.Meta.Now.Exists || m.Unsent != nil || e.now().Sub(m.Meta.Now.At) <= domain.Retention {
				continue
			}
			if err := e.ensureNotRemovedForWrite(); err != nil {
				return err
			}
			key := e.keyOf(f, r, path)
			if !r.shared[key] {
				if err := e.putMemberMark(e.Vault, m.Name); err != nil {
					return err
				}
				r.shared[key] = true
			}
			obj, err := e.Vault.Get(key)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			if err == nil && obj.Version != m.Meta.Tag {
				r.check[path] = true
				continue
			}
			if err == nil {
				if err := e.Vault.Delete(key); err != nil && !errors.Is(err, domain.ErrNotFound) {
					return err
				}
			}
			delete(r.tags, key)
			m.Meta = &domain.VaultMeta{Shared: true}
			e.st.touchFolder(f.Item)
		}
	}
	return nil
}

// putMemberMark は、中のファイルに、配ったことのある印を置きます。どのファイルのものかを、暗号化して添えます。
func (e *Engine) putMemberMark(v domain.Vault, name domain.ItemName) error {
	item, path, _ := domain.SplitMember(name)
	data, err := e.sealJSON(envelope{Kind: domain.FolderMember, Name: item, Path: path})
	if err != nil {
		return err
	}
	if _, err := v.Put(e.sharedKey(name), data, domain.PutOptions{IfNoneMatch: true}); err != nil && !errors.Is(err, domain.ErrPrecondition) {
		return err
	}
	return nil
}

// tellLost は、負けた変更があったことを、項目と種類ごとに 1 回にまとめて知らせます（REQ-0013-04）。
func (e *Engine) tellLost(f *domain.FolderReplica) {
	for _, kind := range slices.Sorted(maps.Keys(f.Lost)) {
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: f.Item, Kind: kind, Files: len(f.Lost[kind])})
	}
	if len(f.Lost) > 0 {
		f.Lost = nil
		e.st.touchFolder(f.Item)
	}
}

func sortedNotices(m map[domain.OverwriteNoticeRequested]int) []domain.OverwriteNoticeRequested {
	var out []domain.OverwriteNoticeRequested
	for n, files := range m {
		n.Files = files
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b domain.OverwriteNoticeRequested) int {
		return strings.Compare(string(a.Item)+"|"+string(a.Kind), string(b.Item)+"|"+string(b.Kind))
	})
	return out
}
