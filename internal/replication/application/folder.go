package application

import (
	"cmp"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
)

// ここから folder_*.go は、フォルダーの項目の写しです（POL-0145〜POL-0160）。中のファイル 1 つは、ファイルの項目の
// 設定ファイル 1 つと同じ ReplicaFile で、比べ方（domain.Decide）と、残す中身・負けた知らせの送り待ちは共通です。
// 保管庫との送り受けは、状態のロックを放して行います（folder_work.go）。

const (
	folderSlice   = 20              // 1 回の区切りで扱う、中のファイルの数（POL-0155）
	folderSpan    = time.Second     // 1 回の区切りの長さ
	rereadMargin  = 3 * time.Second // 更新時刻が、読んだ時刻よりこれだけ前でなければ、読み直す
	rehashEvery   = time.Hour       // 指紋をすべて計り直す間隔
	firstMarkPoll = 30 * time.Second
)

// 飛ばした理由の文（POL-0150-SKIPPED）。
const (
	skipLink     = "リンクなので同期しない"
	skipOther    = "普通のファイルでもフォルダーでもない"
	skipDenied   = "読めない"
	skipMount    = "別のドライブ（ファイルシステム）のフォルダー"
	skipName     = "この PC では使えない名前"
	skipCase     = "大文字と小文字だけが違う名前のファイルがある"
	skipInTheWay = "同じ名前のフォルダーか別のものが、この PC に残っている"
)

// seenFile は、前に読んだときの様子です。
type seenFile struct {
	size         int64
	mod, changed time.Time
	hash         string
	read         time.Time // 読んだ時刻（この PC の時計）
}

// treeView は、置き場所のフォルダーを並べた結果です。
type treeView struct {
	files  map[string]localState
	exec   map[string]bool
	unsure map[string]bool      // あるが、まだ中身が分からない（書きかけ・使用中・まだ読んでいない）
	unread map[string]bool      // unsure のうち、1 秒の区切りで読み切れなかったもの
	mods   map[string]time.Time // unsure の更新時刻（外したことと比べるのに使う）
	skip   map[string]string    // 飛ばしたもの → 理由。フォルダーなら、その下も飛ばす
	fold   bool
	bits   bool // 実行権を付け外しできる
	looks  int  // この置き場所を、続けて何回並べたか
	reads  int  // 今回読んだファイルの数
}

// folderRun は、フォルダーの項目 1 つについて、このプロセスが動いている間だけ覚えることです。
type folderRun struct {
	item     domain.SyncItem
	roots    []string                            // 写してよい種類の置き場所
	excluded func(path string, folder bool) bool // 除外に当たるか（決めるのは同期の一覧）
	setID    string
	trees    map[string]*treeView
	obs      map[string]map[string]seenFile
	hashed   map[string]time.Time
	blocked  map[string]map[string]string // 書こうとして書けなかったパス → 理由（置き場所ごと）
	entryKey string

	exclude excludeRun

	listed  bool              // 保管庫を並べた
	full    bool              // 次に並べるとき、残した版と配った印の持ち主も調べる
	keys    map[string]string // 保管庫での名前 → パス
	tags    map[string]string // 並べたときの、保管庫での名前 → 版の識別
	shared  map[string]bool   // 配ったことのある印のある、中のファイルの保管庫での名前（m/ の形）
	check   map[string]bool   // 保管庫の版を読み直すパス
	strange map[string]bool   // パスの分からない、保管庫での名前
	missed  map[string]int    // 保管庫から読み出せなかった、中のファイルのパスか保管庫での名前 → 続けて誤りになった回数
	bad     map[string]string // 読めない・名前の合わないもの → そのときの版の識別
	purge   map[string]bool   // 除外に当たったので、保管庫から消すパス
	stray   map[string]string // 持ち主の分からない、残した版か配った印の組 → その 1 つの名前
	content map[string][]byte // 読んだ版の中身（使い終えたら捨てる）
	todo    []string
	urgent  []string
	purging bool // 外した項目の中身を、保管庫から消しているところ

	mark     firstMark
	markRead bool
	markDue  bool
	markAt   time.Time
	take     []string            // 最初の分の印を取りたい置き場所
	judging  bool                // 読み終えたら、最初の突き合わせを判定し直す
	verified bool                // この区切りで、除外が読み終えたときのままと確かめた
	under    map[string][]string // 中のファイルのパス → その下にある、中のファイルのパス
	underOf  int
	lower    map[string][]string // 小文字にそろえた名前 → 中のファイルのパス
	lowerOf  int
	halted   bool // 記載が負けたなど：次の見回りまで送らない

	fails   int             // 保管庫の誤りが続いた回数
	erredAt time.Time       // 最後に誤りになった時刻
	wait    time.Time       // 誤りが続いたので、それまで保管庫とやり取りしない
	failed  map[string]bool // 誤りになった中のファイル：ほかを先に送り受けする
}

func newFolderRun() *folderRun {
	return &folderRun{excluded: domain.SyncItem{}.Excluder(), trees: map[string]*treeView{}, obs: map[string]map[string]seenFile{}, hashed: map[string]time.Time{},
		blocked: map[string]map[string]string{}, keys: map[string]string{}, tags: map[string]string{}, shared: map[string]bool{},
		check: map[string]bool{}, strange: map[string]bool{}, bad: map[string]string{}, missed: map[string]int{}, purge: map[string]bool{},
		stray: map[string]string{}, content: map[string][]byte{}, failed: map[string]bool{}}
}

// erred は、保管庫とのやり取りの誤りを数えます。1 分以内に 3 回続いたら、2 秒から 30 秒まで、だんだん間を空けます。
func (r *folderRun) erred(now time.Time) {
	if now.Sub(r.erredAt) > time.Minute {
		r.fails = 0
	}
	r.erredAt = now
	if r.fails++; r.fails >= 3 {
		r.wait = now.Add(min(2*time.Second<<min(r.fails-3, 4), 30*time.Second))
	}
}

func (e *Engine) folderFS() domain.FolderFS { return e.FS.(domain.FolderFS) }

// run は、項目の、このプロセスだけの覚えを返します。無ければ作ります。
func (e *Engine) runOf(name domain.ItemName) *folderRun {
	if e.fruns == nil {
		e.fruns = map[domain.ItemName]*folderRun{}
	}
	r := e.fruns[name]
	if r == nil {
		r = newFolderRun()
		e.fruns[name] = r
	}
	return r
}

// folderList は、フォルダーの写しを名前の順に返します。
func (e *Engine) folderList() []*domain.FolderReplica {
	var out []*domain.FolderReplica
	for _, n := range slices.Sorted(maps.Keys(e.st.Folders)) {
		out = append(out, e.st.Folders[n])
	}
	return out
}

func placeKey(item domain.ItemName, root string) string { return "folder|" + string(item) + "|" + root }

// tendFolder は、項目の記載と置き場所の指定に、フォルダーの写しの状態を合わせます（POL-0146-FOLDER-REPLICA）。
// 置き場所を並べてよければ ok=true です。
func (e *Engine) tendFolder(it domain.SyncItem) (f *domain.FolderReplica, r *folderRun, ok bool) {
	name := domain.ItemName(it.Name)
	f = e.st.Folders[name]
	if f == nil {
		if it.Kind != ssdomain.FolderItem {
			return nil, nil, false
		}
		f = &domain.FolderReplica{Item: name, State: domain.Untracked}
		e.st.Folders[name] = f
	}
	r = e.runOf(name)
	r.item, r.roots, r.entryKey = it, configTarget(it).locs, e.entryKeyOf(name)
	if f.Damaged != "" {
		if it.State != ssdomain.Removed && len(r.roots) > 0 {
			return f, r, false
		}
		f = e.forgetDamaged(name) // 外した・置き場所の指定をすべて外した：読めない覚えを捨てて、片付けか、指定し直しに進む（INV-0148）
	}
	if id := it.ExcludesID(); !it.ExcludesUnreadable && (id != r.setID || r.setID == "") {
		r.excluded, r.setID = it.Excluder(), id
		r.full, r.listed = true, false // 当たるようになったものの、残した版と配った印も調べる
		clear(r.trees)
	}
	if it.State == ssdomain.Removed {
		e.leaveFolder(f, r, domain.NoticeSyncEnded)
		return f, r, false
	}
	if it.State == ssdomain.Listed && f.Removed {
		f.Back(e.now())
		e.forgetRun(name, it)
		r = e.runOf(name)
		for _, m := range f.Members {
			m.Meta = nil
		}
	}
	keep := map[string]bool{}
	for _, l := range it.Locations {
		keep[string(l)] = true // 種類の合わない置き場所も、指定が残っている間は、そろった版を捨てない
	}
	for root := range f.Places {
		if !keep[root] {
			e.forgetRoot(f, r, root)
		}
	}
	for _, root := range r.roots {
		f.Place(root)
	}
	if len(it.Locations) == 0 && it.State == ssdomain.Listed {
		r.exclude.sealedAt = nil // 知らせるまでの 1 分は、指定してから数える（REQ-0012-16）
		if f.Members != nil {
			e.forgetRun(name, it) // 指定し直したときに、保管庫のすべてを調べ直す
			r = e.runOf(name)
		}
		f.Lost = nil
		f.Members, f.Choice, f.Left, f.Out = nil, nil, 0, 0 // 最初の分の印は、取り下げてから忘れる（withdrawJob）
	}
	f.Settle(len(r.roots), it.State == ssdomain.Invalid || it.ExcludesUnreadable || len(f.Sealed) > 0)
	return f, r, f.State != domain.Untracked
}

// forgetDamaged は、読めない覚えを捨てて、何も写していない写しにします。
func (e *Engine) forgetDamaged(name domain.ItemName) *domain.FolderReplica {
	f := &domain.FolderReplica{Item: name, State: domain.Untracked}
	e.st.Folders[name] = f
	e.st.touchFolder(name)
	e.runOf(name).exclude = excludeRun{} // 読めない記載の覚えも捨てたので、読み直す
	return f
}

func (e *Engine) entryKeyOf(name domain.ItemName) string {
	if file, ok := e.entryFiles[name]; ok && e.Cipher != nil {
		return e.objectKey(domain.ItemEntry, domain.ItemName(file))
	}
	return ""
}

// forgetRun は、保管庫と手元を初めから見直させます。
func (e *Engine) forgetRun(name domain.ItemName, it domain.SyncItem) {
	delete(e.fruns, name)
	r := e.runOf(name)
	r.item, r.roots, r.entryKey = it, configTarget(it).locs, e.entryKeyOf(name)
	r.excluded, r.setID, r.full = it.Excluder(), it.ExcludesID(), true
}

func (e *Engine) forgetRoot(f *domain.FolderReplica, r *folderRun, root string) {
	delete(f.Places, root)
	for path, m := range f.Members {
		delete(m.Places, root)
		if len(m.Places) == 0 && m.Unsent == nil && m.Meta == nil {
			delete(f.Members, path)
		}
	}
	delete(r.trees, root)
	delete(r.obs, root)
	delete(r.blocked, root)
	delete(e.st.Seen, placeKey(f.Item, root))
	delete(e.seen, placeKey(f.Item, root))
	if f.Batch != nil {
		f.Batch.Places = slices.DeleteFunc(f.Batch.Places, func(s string) bool { return s == root })
	}
}

// leaveFolder は、外した項目・種類が変わった項目の写しをやめます。届いていない変更があれば、同期をやめたことを、理由（why）に合う文で知らせます。
func (e *Engine) leaveFolder(f *domain.FolderReplica, r *folderRun, why domain.OverwriteKind) {
	if f.Removed {
		return
	}
	self, undelivered := e.removedHere(f.Item), false
	for path, m := range f.Members {
		undelivered = undelivered || f.Choice == nil && m.Unsent != nil && !m.Unsent.Resent
		delete(e.st.Queue, replicaKey(domain.FolderMember, domain.MemberName(f.Item, path)))
		if f.Choice == nil && !undelivered {
			for _, ls := range e.localsAt(f, r, path, m, r.active(f)) {
				_, ok := e.pendingChange(f, m, ls)
				undelivered = undelivered || ok || e.classify(m, ls) == changed && !ls.unread() // 更新時刻が古くても、届いていない書き換えは知らせる
			}
		}
	}
	f.Leave(self)
	e.fruns[f.Item] = newFolderRun()
	if undelivered && !self {
		_ = e.save()
		e.events().OverwriteNoticeRequested(domain.OverwriteNoticeRequested{Item: f.Item, Kind: why})
	}
}

// scanFolder は、置き場所のフォルダーをすべて並べます（POL-0150-SKIPPED・POL-0151-DRIVE-LOST）。
func (e *Engine) scanFolder(f *domain.FolderReplica, r *folderRun) {
	stop := time.Now().Add(folderSpan)
	over := map[string]bool{}
	for _, o := range r.item.Overlapping {
		over[string(o.Location)] = true
	}
	for _, root := range r.roots {
		pl := f.Place(root)
		if over[root] {
			pl.Mode = domain.PlaceOverlapped
			delete(r.trees, root)
			continue
		}
		if pl.Mode == domain.PlaceOverlapped {
			pl.Mode = domain.PlaceUsable
		}
		e.scanRoot(f, r, root, pl, stop)
	}
}

// driveOK は、置き場所のドライブが、覚えたものと同じかを確かめ直します。
func (e *Engine) driveOK(f *domain.FolderReplica, r *folderRun, root string) bool {
	pl := f.Place(root)
	if pl.Mode == domain.PlaceOverlapped {
		return false
	}
	pl.CheckDrive(e.folderFS().Drive(root))
	if pl.Mode == domain.PlaceDriveLost {
		delete(r.trees, root)
	}
	return pl.Mode != domain.PlaceDriveLost
}

func (e *Engine) scanRoot(f *domain.FolderReplica, r *folderRun, root string, pl *domain.FolderPlace, stop time.Time) {
	if !e.driveOK(f, r, root) {
		return
	}
	tree, err := e.folderFS().Walk(root, func(p string) bool { return r.excluded(p, true) })
	if !e.driveOK(f, r, root) {
		return
	}
	if err != nil {
		pl.Error = err.Error()
		delete(r.trees, root) // 読めないだけなので、消したとはみなさない
		return
	}
	pl.Error = ""
	key := placeKey(f.Item, root)
	before := e.lastSeen(key)
	old := r.trees[root]
	tv := &treeView{files: map[string]localState{}, exec: map[string]bool{}, unsure: map[string]bool{}, unread: map[string]bool{}, mods: map[string]time.Time{},
		skip: map[string]string{}, fold: tree.CaseFold, bits: tree.ExecBits, looks: 1}
	if old != nil {
		tv.looks = old.looks + 1
	}
	now := e.Clock.Now()
	last := r.obs[root]
	if now.Sub(r.hashed[root]) >= rehashEvery {
		r.hashed[root] = now // これより前に読んだものを、順に読み直す
	}
	if least := time.Now().Add(folderSpan / 4); stop.Before(least) {
		stop = least // 並べるのに時間がかかっても、少しずつ読み進める
	}
	obs := make(map[string]seenFile, len(tree.Entries))
	hidden := false // 除外に当たるものがある
	// まだ読んでいないもの、変わったもの（書き換えの直後で、もう一度確かめるものを含む）、計り直すだけのものの順に、前に読んだのが古いものから読む：
	// 書かれ続ける大きなファイルが、毎回ほかを待たせず、計り直しが、書き換えたファイルを待たせないように。
	rank := func(t domain.TreeEntry) int {
		switch prev, had := last[t.Path]; {
		case !had:
			return 0
		case prev.size != t.Size || !prev.mod.Equal(t.ModTime) || !prev.changed.Equal(t.Changed) || prev.read.Sub(t.ModTime) < rereadMargin:
			return 1
		}
		return 2
	}
	slices.SortFunc(tree.Entries, func(a, b domain.TreeEntry) int {
		return cmp.Or(rank(a)-rank(b), last[a.Path].read.Compare(last[b.Path].read), strings.Compare(a.Path, b.Path))
	})
	for _, t := range tree.Entries {
		if r.excluded(t.Path, t.Type == domain.TreeDir) {
			hidden = true
			continue
		}
		switch t.Type {
		case domain.TreeLink:
			tv.skip[t.Path] = skipLink
		case domain.TreeOther:
			tv.skip[t.Path] = skipOther
		case domain.TreeDenied:
			tv.skip[t.Path] = skipDenied
		case domain.TreeMount:
			tv.skip[t.Path] = skipMount
		case domain.TreeFile:
			e.lookFile(r, root, t, tv, last, obs, stop, now)
		}
	}
	r.obs[root], r.trees[root] = obs, tv
	e.markGone(f, r, root, pl, tv, before, hidden)
	e.sawFile(key)
}

// lookFile は、並べたファイル 1 つの中身の指紋を決めます。前に見たときと同じなら、読み直しません。
func (e *Engine) lookFile(r *folderRun, root string, t domain.TreeEntry, tv *treeView, last, obs map[string]seenFile, stop, now time.Time) {
	prev, had := last[t.Path]
	alike := had && prev.size == t.Size && prev.mod.Equal(t.ModTime) && prev.changed.Equal(t.Changed)
	age := now.Sub(t.ModTime)
	ls := localState{loc: root, path: t.Path, exists: true, size: t.Size, mod: t.ModTime}
	ls.settled = alike && (age >= StableAfter || age < 0) // 更新時刻が未来のファイルは、変わらないことだけを見る
	ls.first = !had
	same := alike && prev.hash != "" && prev.read.Sub(t.ModTime) >= rereadMargin
	switch {
	case same && (!prev.read.Before(r.hashed[root]) || tv.reads > 0 && time.Now().After(stop)): // 計り直しの途中で時間が切れたら、続きは次に見るとき
		ls.hash = prev.hash
		obs[t.Path] = prev
	case tv.reads > 0 && time.Now().After(stop):
		tv.unsure[t.Path], tv.unread[t.Path], tv.mods[t.Path] = true, true, t.ModTime
		if had {
			obs[t.Path] = prev
		}
		return
	default:
		tv.reads++
		b, err := e.folderFS().ReadIn(root, t.Path)
		if errors.Is(err, fs.ErrNotExist) && !e.folderFS().ValidName(t.Path) {
			tv.skip[t.Path] = skipName // この OS では開けない名前：並べると見えるが、読めない
			return
		}
		if errors.Is(err, domain.ErrBusy) || errors.Is(err, fs.ErrNotExist) { // 並べた後に消えた：次に並べたときに決める
			tv.unsure[t.Path] = true
			if errors.Is(err, domain.ErrBusy) {
				tv.mods[t.Path] = t.ModTime
			}
			return
		}
		if err != nil {
			tv.skip[t.Path] = skipDenied
			return
		}
		ls.hash = hashOf(b)
		obs[t.Path] = seenFile{size: t.Size, mod: t.ModTime, changed: t.Changed, hash: ls.hash, read: now}
	}
	tv.files[t.Path], tv.exec[t.Path] = ls, t.Exec
}

// markGone は、無くなったファイルの時刻を固定し（INV-0126）、見分けられない置き場所で、すべて無くなったかを見ます。
func (e *Engine) markGone(f *domain.FolderReplica, r *folderRun, root string, pl *domain.FolderPlace, tv *treeView, before time.Time, hidden bool) {
	missing := 0
	for path, m := range f.Members {
		p := m.Places[root]
		if p == nil {
			continue
		}
		_, there := tv.files[path]
		if there || tv.unsure[path] || r.excluded(path, false) || tv.skipped(path) != "" {
			p.Gone = time.Time{}
			continue
		}
		if p.Base == nil || !p.Base.Exists || p.Stale != nil && !p.Stale.Exists {
			continue
		}
		missing++
		if p.Gone.IsZero() {
			if p.Gone = before; before.IsZero() {
				p.Gone = e.now()
			}
		}
	}
	pl.CheckVanished(len(tv.files)+len(tv.unsure), missing == 0 && (hidden || len(tv.skip) > 0))
	pl.Skipped = r.skips(root, tv)
}

// skipped は、飛ばす理由を返します。途中のフォルダーが飛ばしたものなら、その下も同じです。
func (tv *treeView) skipped(path string) string {
	for i := 0; i < len(path); i++ {
		if path[i] == '/' {
			if why := tv.skip[path[:i]]; why != "" {
				return why
			}
		}
	}
	return tv.skip[path]
}

func (r *folderRun) skips(root string, tv *treeView) []domain.Skip {
	all := maps.Clone(tv.skip)
	maps.Copy(all, r.blocked[root])
	var out []domain.Skip
	for _, p := range slices.Sorted(maps.Keys(all)) {
		out = append(out, domain.Skip{Path: p, Reason: all[p]})
	}
	return out
}

func (r *folderRun) block(root, path, why string) {
	if r.blocked[root] == nil {
		r.blocked[root] = map[string]string{}
	}
	r.blocked[root][path] = why
}

// active は、中のファイルを写す相手になる置き場所です：並べ終えていて、最初の突き合わせが済んだか、最初の分を送っている。
func (r *folderRun) active(f *domain.FolderReplica) []string {
	var out []string
	for _, root := range r.usable(f) {
		if f.Places[root].First || f.Batch != nil && slices.Contains(f.Batch.Places, root) {
			out = append(out, root)
		}
	}
	return out
}

// usable は、写せて、並べ終えている置き場所です。
func (r *folderRun) usable(f *domain.FolderReplica) []string {
	var out []string
	for _, root := range r.roots {
		if p := f.Places[root]; p != nil && p.Mode == domain.PlaceUsable && p.Error == "" && r.trees[root] != nil {
			out = append(out, root)
		}
	}
	return out
}

// localsAt は、中のファイル 1 つの、置き場所ごとの今の様子です。飛ばしたものになった置き場所は、同期していなかったと覚えて除きます。
func (e *Engine) localsAt(f *domain.FolderReplica, r *folderRun, path string, m *domain.ReplicaFile, roots []string) []localState {
	var out []localState
	for _, root := range roots {
		tv, pl, p := r.trees[root], f.Places[root], m.Place(root)
		if tv == nil {
			continue // 並べた後に、ドライブが外れたと分かった
		}
		why := tv.skipped(path)
		if why == "" && !e.folderFS().ValidName(path) {
			why = skipName
			r.block(root, path, why)
		}
		if why == "" && tv.fold && e.twin(f, r, root, path) {
			why = skipCase
			r.block(root, path, why)
		}
		if why != "" {
			p.Paused = true
			continue
		}
		if b := r.blocked[root][path]; b == skipCase || b == skipName {
			delete(r.blocked[root], path)
		}
		ls, there := tv.files[path]
		if !there {
			ls = localState{loc: root, path: path, settled: true}
			if tv.unsure[path] {
				ls.exists, ls.settled, ls.mod = true, false, tv.mods[path]
			} else if pl.Unknown {
				if p.Was != nil {
					p.Base, p.Vault, p.Was = p.Was, copyOf(*p.Was), nil // 加え直した：無くなっていても選ばせず、書き戻さない（POL-0151）
				}
				if p.Base != nil && p.Base.Exists && p.Stale == nil && !p.Paused && p.Absent == nil {
					p.Absent = copyOf(*p.Base)
				}
				if p.Absent != nil {
					ls.exists, ls.hash, ls.ghost = true, p.Absent.Hash, true
				}
			}
		} else {
			p.Absent = nil
		}
		out = append(out, ls)
	}
	return out
}

// twin は、大文字と小文字だけが違う名前のファイルが、この置き場所で先に同期されているかです（POL-0150-SKIPPED）。
func (e *Engine) twin(f *domain.FolderReplica, r *folderRun, root, path string) bool {
	tv := r.trees[root]
	if _, here := tv.files[path]; here {
		return false
	}
	if m := f.Members[path]; m != nil && m.Unsent == nil && m.Meta != nil && m.Meta.Tag != "" && !m.Meta.Now.Exists {
		return false // 共有で消えている：書くものが無い（大文字と小文字だけの名前の変更。POL-0150）
	}
	if r.lower == nil || r.lowerOf != len(f.Members) {
		r.lower, r.lowerOf = map[string][]string{}, len(f.Members)
		for o := range f.Members {
			r.lower[strings.ToLower(o)] = append(r.lower[strings.ToLower(o)], o)
		}
	}
	for _, o := range r.lower[strings.ToLower(path)] {
		if o == path {
			continue
		}
		m := f.Members[o]
		p := m.Places[root]
		if _, here := tv.files[o]; here && p != nil && p.Base != nil && p.Base.Exists {
			return true
		}
		live := m.Meta != nil && m.Meta.Tag != "" && m.Meta.Now.Exists
		if live && o < path && (p == nil || p.Base == nil || p.Base.Exists) {
			return true
		}
	}
	return false
}

// noteFolders は、フォルダーを並べ、届けることになる変更の比べる時刻を、項目の記載に映しておきます（INV-0128・POL-0154）。
// 映すのは、除外を読み終えているときだけです：まだ知らない除外に当たる書き換えで、外した項目を一覧に戻さないため（POL-0101）。
// 読み終えていない間に見つけた変更は、読み終えた見回りで映します（1 分続けて読み終えられないときは waitEntry が映す）。
func (e *Engine) noteFolders() {
	for _, it := range e.folders {
		f, r, ok := e.tendFolder(it)
		if !ok {
			continue
		}
		e.scanFolder(f, r)
		e.st.touchFolder(f.Item)
		if f.State != domain.Syncing {
			continue
		}
		r.meet(f)
		if !e.online || !r.exclude.read {
			continue
		}
		if at := e.newestChange(f, r); !at.IsZero() {
			e.touchEntry(f.Item, at)
		}
	}
}

// meet は、写している置き場所で見つけたファイルを、中のファイルとして覚えます。
func (r *folderRun) meet(f *domain.FolderReplica) {
	for _, root := range r.active(f) {
		for path := range r.trees[root].files {
			f.Member(path)
		}
		for path := range r.trees[root].mods {
			f.Member(path)
		}
	}
}

// newestChange は、届けることになる変更のうち、いちばん新しいものの比べる時刻です。中身をまだ読めないファイル（使用中・
// まだ読んでいない）も、更新時刻だけで数えます（REQ-0011-09）。
func (e *Engine) newestChange(f *domain.FolderReplica, r *folderRun) time.Time {
	var at time.Time
	newer := func(v domain.Version) {
		if !v.Resent && v.At.After(at) {
			at = v.At
		}
	}
	for path, m := range f.Members {
		if r.excluded(path, false) {
			continue
		}
		if m.Unsent != nil {
			newer(*m.Unsent)
		}
		for _, ls := range e.localsAt(f, r, path, m, r.active(f)) {
			if v, ok := e.pendingChange(f, m, ls); ok {
				newer(v)
			}
		}
	}
	return at
}

// pendingChange は、置き場所のファイルが、これから届けることになる変更か（外したことと比べ、外れたら知らせる変更か）と、その版です。
func (e *Engine) pendingChange(f *domain.FolderReplica, m *domain.ReplicaFile, ls localState) (domain.Version, bool) {
	p := m.Place(ls.loc)
	if p.Late || ls.unread() && !e.rewritten(m, ls) {
		return domain.Version{}, false
	}
	c, v := e.classify(m, ls), e.changeOfAny(m, ls)
	if !ls.settled && c == fresh && e.Clock.Now().Sub(ls.mod) < StableAfter {
		return v, false // できたばかりの新しいファイルは、書き終わるまで待つ（すぐ消える一時ファイルを数えない）
	}
	// 書きかけの書き換えも数える：動き出した直後は、どのファイルも落ち着いたか分からない（REQ-0011-08）
	return v, c == changed && !v.At.Before(p.Base.At) || c == fresh && f.Places[ls.loc].First
}

// unread は、あるが、中身がまだ分からないかです（使用中・まだ読んでいない）。
func (ls localState) unread() bool { return ls.exists && ls.hash == "" }

// rewritten は、中身がまだ分からないファイルを、更新時刻だけで、書き換えたとみなすかです（POL-0101）。
// 未来の更新時刻は、いつ書いたか分からないので、中身を読むまで数えません。
func (e *Engine) rewritten(m *domain.ReplicaFile, ls localState) bool {
	if ls.mod.IsZero() || ls.mod.Add(-e.st.Skew).After(e.now()) {
		return false
	}
	base := m.Place(ls.loc).Base
	return base == nil || e.changeOf(m, ls).At.After(base.At)
}

// changeOfAny は changeOf と同じですが、そろった版が無い置き場所にも使えます。
func (e *Engine) changeOfAny(m *domain.ReplicaFile, ls localState) domain.Version {
	if !ls.exists && m.Place(ls.loc).Base == nil {
		return domain.Version{}
	}
	return e.changeOf(m, ls)
}
