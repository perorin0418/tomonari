// Package application は、同期の一覧（syncset）のアプリケーション層です。
// 項目を足す・外す・置き場所を決める操作と、写しへ渡す SyncItem の組み立てを受け持ちます。
package application

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// EntryStore は、この PC の中の項目の記載のファイルを読み書きします。
// キーは記載のファイル名（domain.EncodeFileName で置き換えた名前）です。読めなかった記載は、中身を nil にして返します
// （その記載だけを誤りとして扱い、ほかの項目は続けるため）。空のファイルは、nil でない空の中身にします。
type EntryStore interface {
	List() (map[string][]byte, error)
	Write(fileName string, data []byte) error
	// Rewrite は、書き方だけを直します。更新時刻は変えません（比べる時刻は、利用者が変えたときのままにする。E2E-0001）。
	Rewrite(fileName string, data []byte) error
}

// LocationStore は、この PC の置き場所の組を読み書きします（ほかの PC へは写しません）。
type LocationStore interface {
	Load() (*domain.DeviceLocations, error)
	Save(*domain.DeviceLocations) error
}

// Notifier はデスクトップ通知を頼みます。
type Notifier interface {
	Notify(title, body string) error
}

// NotifiedMemory は、記載の形の誤りについて、この PC で通知したかを覚えます（INV-0007）。
type NotifiedMemory interface {
	Notified() (map[string]string, error) // ファイル名 → 通知した誤り
	SetNotified(map[string]string) error
}

// KindMemory は、最後に正しく読めた記載の種類を覚えます（INV-0009）。
type KindMemory interface {
	Kinds() (map[string]string, error) // 記載のファイル名 → 種類
	SetKinds(map[string]string) error
}

// ProblemKind は、記載の形の誤りの区分です（通知の覚えは、ファイル名と区分で持つ。INV-0007）。
type ProblemKind = domain.ProblemKind

// ItemKind は、項目の種類（file・folder）です。
type ItemKind = domain.ItemKind

// 記載の形の誤りの区分。
const (
	BadFileName  = domain.BadFileName
	Unreadable   = domain.Unreadable
	NameMismatch = domain.NameMismatch
	NotRewritten = domain.NotRewritten
)

// Removed は、外した印のある項目の状態です（画面が、外した項目を数えないために使う）。
const Removed = domain.Removed

// Problem は、状態を見るコマンドに示す記載の誤りです。
type Problem struct {
	FileName string
	Item     domain.ItemName // ファイル名から名前に戻せたときだけ
	Kind     ProblemKind
	Reason   string
	Unread   bool            // 記載の中身を読めない（権限が無いか、ファイルでない）
	Exclude  bool            // 除外の記載の誤り（FileName は、除外の記載のファイル名）
	Hint     domain.ItemKind // 項目の種類の手がかり（分からなければ空）
	Quiet    bool            // この PC に写す置き場所が無い項目の、除外の記載の誤り：状態に出すだけで、印にも通知にもしない（POL-0006）
}

// key は、通知の覚えの鍵です。除外の記載は、項目ごとに分けます。
func (p Problem) key() string {
	if p.Exclude {
		return excludeKey(p.Item, p.FileName)
	}
	return p.FileName
}

func excludeKey(item domain.ItemName, file string) string {
	return "excludes/" + domain.EncodeFileName(item) + "/" + file
}

// Title は、誤りの見出しです。
func (p Problem) Title() string {
	if p.Kind == NotRewritten {
		return "同期の一覧の記載を書き直せません"
	}
	if p.Exclude {
		return "除外の記載に誤りがあります"
	}
	return "同期の一覧の記載に誤りがあります"
}

// ItemView は、一覧の 1 行です。
type ItemView struct {
	Name      domain.ItemName
	State     domain.EntryState
	Kind      domain.ItemKind
	Locations []domain.Location
	Again     []domain.ItemKind // 外した項目を、もう一度足せる種類（2 つあれば、利用者が選ぶ）
	domain.ItemMarks
}

// Service は、同期の一覧の操作です。
type Service struct {
	Entries   EntryStore
	Locations LocationStore
	Notifier  Notifier
	Memory    NotifiedMemory
	// RealPath は、置き場所を実体のパス（シンボリックリンクを辿った先）に直します（無ければ書いたまま比べる）。
	RealPath func(string) string
	// Platform は、この PC の OS です（置き場所の絶対パスの形。空なら Linux）。
	Platform domain.Platform
	// Excludes は、項目の記載のファイル名ごとの、除外の記載のフォルダーです（無ければ、除外を使えない）。
	Excludes func(itemFile string) EntryStore
	// Kinds は、最後に正しく読めた記載の種類の覚えです（形の誤った記載を直すときの手がかり。無ければ覚えない）。
	Kinds KindMemory
	// IsFile は、置き場所が、フォルダーでないものとしてもうあるかです（無ければ確かめない）。
	IsFile func(string) bool
	// Own は、tomonari 自身の設定・状態のフォルダーです。フォルダーの置き場所と重ねられません（INV-0010）。
	Own []string
	// Lock は、常駐とコマンドと画面が同時に記載を書き換えないための、PC の中のロックです（無ければ使わない）。
	// Reload は、写しがロックを取ったまま呼ぶので、ロックを取りません。
	Lock func() (unlock func(), err error)
	// Refuse は、いま記載と置き場所を変えてよいかを尋ねます。誤りを返せば、その理由で断り、何も変えません（REQ-0001-18）。
	Refuse func() error
	// OnUnset は、置き場所の指定を外したことを伝えます（入口が写しにつなぐ。無ければ伝えない）。
	// 伝えられなかった分は、次に置き場所を指定する前に伝え直します。
	OnUnset func(domain.SyncItemChanged) error
	// Tray は、知らせの案内を端末のコマンドではなく、タスクトレイの画面の言葉で書くかです（REQ-0010-06）。
	Tray bool

	unsaved map[string]string // 通知の覚えを書けないときの、動いている間だけの覚え

	peekMu    sync.Mutex
	peekItems []domain.SyncItem // Peek が直前に読めた一覧
	peekProbs []Problem
	peekRead  bool
	peekFails int
	badFails  int // PeekHasBadEntry が続けて読めなかった回数
	peekErr   error
}

// lock は、ロックを取ります。
func (s *Service) lock() (func(), error) {
	if s.Lock == nil {
		return func() {}, nil
	}
	return s.Lock()
}

// edit は、記載か置き場所を変える操作を、断る理由が無いことを確かめてから行います。
func (s *Service) edit(op func() (domain.SyncItemChanged, error)) (domain.SyncItemChanged, error) {
	unlock, err := s.lock()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	defer unlock()
	if s.Refuse != nil {
		if err := s.Refuse(); err != nil {
			return domain.SyncItemChanged{}, err
		}
	}
	if _, err := s.Locations.Load(); err != nil {
		return domain.SyncItemChanged{}, err // 置き場所を読めないうちに記載だけを書くと、失敗と見せながら全 PC に届いてしまう
	}
	return op()
}

func (s *Service) platform() domain.Platform {
	if s.Platform == "" {
		return domain.Linux
	}
	return s.Platform
}

// space は、置き場所を比べるときの、この PC の様子です。
func (s *Service) space() domain.Space {
	in := domain.Space{On: s.platform()}
	if s.RealPath != nil {
		in.Real = func(l domain.Location) domain.Location { return domain.Location(s.RealPath(string(l))) }
	}
	for _, o := range s.Own {
		in.Own = append(in.Own, domain.Location(o))
	}
	return in
}

func (s *Service) read(name domain.ItemName) (domain.EntryRead, string, error) {
	file := domain.EncodeFileName(name)
	files, err := s.Entries.List()
	if err != nil {
		return domain.EntryRead{}, file, err
	}
	data, ok := files[file]
	return domain.ReadEntry(name, data, ok), file, nil
}

// Add は、ファイルの項目を一覧に足します（REQ-0001-01・REQ-0001-14・REQ-0001-10、INV-0004）。
func (s *Service) Add(rawName string) (domain.SyncItemChanged, error) {
	added, err := s.AddItem(rawName, domain.FileItem)
	return added.SyncItemChanged, err
}

// Added は、項目を足した結果です。
type Added struct {
	domain.SyncItemChanged
	Inherited []domain.ExcludePattern // 外す前から引き継いだ除外（POL-0004）
}

// AddItem は、種類を明示して項目を一覧に足します（REQ-0011-01・REQ-0011-02・REQ-0011-03）。除外と一緒に足すときは、
// 除外の記載をすべて書き終えてから、項目の記載を書きます（POL-0004-EXCLUDES-BEFORE-ITEM）。
func (s *Service) AddItem(rawName string, kind domain.ItemKind, excludes ...string) (Added, error) {
	var out Added
	ev, err := s.edit(func() (domain.SyncItemChanged, error) {
		name, err := domain.NewItemName(rawName)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		if len(excludes) > 0 && kind != domain.FolderItem {
			return domain.SyncItemChanged{}, ErrExcludeOnFile
		}
		want, err := patterns(excludes)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		cur, file, err := s.read(name)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		hints, err := s.hints(name, file, cur)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		next, write, err := domain.AddEntry(name, kind, cur, hints)
		if err != nil {
			return domain.SyncItemChanged{}, err
		}
		if kind == domain.FolderItem {
			recs, err := s.readExcludes(name, file)
			if err != nil {
				return domain.SyncItemChanged{}, err
			}
			before := listedPatterns(recs)
			more := slices.DeleteFunc(want, func(p domain.ExcludePattern) bool { return slices.Contains(before, p) })
			if st := cur.State(); len(more) > 0 && (st == domain.Listed || st == domain.Invalid) {
				return domain.SyncItemChanged{}, fmt.Errorf("項目 %s はもう一覧にあります。除外を足すには tomonari item exclude %s '%s' を使ってください（同期をやめるファイルと、戻せなくなる版の数を確かめられます）", name, name, more[0])
			}
			if cur.State() != domain.Listed {
				out.Inherited = before
			}
			for _, p := range more {
				if err := s.writeExclude(file, domain.ExcludeEntry{Item: name, Pattern: p}); err != nil {
					return domain.SyncItemChanged{}, fmt.Errorf("除外を書けないので、項目を足していません：%w", err)
				}
			}
		}
		if write {
			if err := s.Entries.Write(file, next.Encode()); err != nil {
				return domain.SyncItemChanged{}, err
			}
		}
		return s.changed(name, domain.Listed)
	})
	out.SyncItemChanged = ev
	return out, err
}

// kindsAgain は、外した項目を、もう一度足せる種類です。手がかりを読めなければ、黙って決めずに、どちらも示します。
func (s *Service) kindsAgain(it domain.SyncItem) []domain.ItemKind {
	if it.State != domain.Removed {
		return nil
	}
	cur, file, err := s.read(it.Name)
	if err == nil {
		var h domain.KindHints
		if h, err = s.hints(it.Name, file, cur); err == nil {
			return domain.KindsAgain(cur, h)
		}
	}
	return []domain.ItemKind{domain.FileItem, domain.FolderItem}
}

// hints は、項目の種類の手がかりを集めます（INV-0009）。除外のフォルダーは、記載だけでは種類が決まらないときだけ読みます
// （開けなくても、正しい記載の項目を外せるように）。
func (s *Service) hints(name domain.ItemName, file string, cur domain.EntryRead) (domain.KindHints, error) {
	locs, err := s.Locations.Load()
	if err != nil {
		return domain.KindHints{}, err
	}
	h := domain.KindHints{Location: locs.KindOf(name)}
	if s.Kinds != nil {
		kinds, err := s.Kinds.Kinds()
		if err != nil {
			return h, err
		}
		h.Last = domain.ItemKind(kinds[file])
	}
	sure := cur.State() == domain.Listed || cur.State() == domain.Removed && cur.Kind() == domain.FolderItem
	if s.Excludes != nil && !sure {
		files, err := s.Excludes(file).List()
		if err != nil {
			return h, err
		}
		h.Excludes = len(files) > 0
	}
	return h, nil
}

// Remove は、項目を一覧から外します。記載のファイルは消さず、外した印を付けます（REQ-0001-13・INV-0004）。
func (s *Service) Remove(rawName string) (domain.SyncItemChanged, error) {
	return s.edit(func() (domain.SyncItemChanged, error) { return s.remove(rawName) })
}

func (s *Service) remove(rawName string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	cur, file, err := s.read(name)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	hints, err := s.hints(name, file, cur)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	next, err := domain.RemoveEntry(name, cur, hints)
	if err != nil {
		return domain.SyncItemChanged{}, fmt.Errorf("%w（%v）", ErrNotListed, err)
	}
	if err := s.Entries.Write(file, next.Encode()); err != nil {
		return domain.SyncItemChanged{}, err
	}
	return s.changed(name, domain.Removed)
}

// SetLocation は、この PC での置き場所を項目に指定します（REQ-0001-03・REQ-0001-04・REQ-0001-11）。
func (s *Service) SetLocation(rawName, rawPath string) (domain.SyncItemChanged, error) {
	// 前に外したことを写しに伝えられていなければ、先に伝える（外してまた指定した置き場所を、続けて写していたものと取り違えないため）。
	if name, err := domain.NewItemName(rawName); err == nil && s.OnUnset != nil {
		if _, err := s.edit(func() (domain.SyncItemChanged, error) { return domain.SyncItemChanged{}, nil }); err != nil {
			return domain.SyncItemChanged{}, err // 断る理由があれば、何も変えない
		}
		if err := s.OnUnset(domain.SyncItemChanged{ItemName: name}); err != nil {
			return domain.SyncItemChanged{}, err
		}
	}
	return s.edit(func() (domain.SyncItemChanged, error) { return s.setLocation(rawName, rawPath) })
}

func (s *Service) setLocation(rawName, rawPath string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	loc, err := domain.NewLocationOn(rawPath, s.platform())
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	cur, _, err := s.read(name)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if !cur.Exists {
		return domain.SyncItemChanged{}, fmt.Errorf("%w：%s。先に tomonari item add %s で足してください", ErrNotListed, name, name)
	}
	if cur.Err != nil {
		return domain.SyncItemChanged{}, fmt.Errorf("項目 %s の記載に誤りがあり、ファイルかフォルダーかが分かりません。先に記載を直してください（tomonari item add %s。フォルダーなら --folder を付ける）", name, name)
	}
	kind := cur.Kind()
	if kind == domain.FolderItem && s.IsFile != nil && s.IsFile(rawPath) {
		return domain.SyncItemChanged{}, fmt.Errorf("%s はフォルダーではありません。項目 %s はフォルダーの項目なので、フォルダーか、まだ無いパスを指定してください", rawPath, name)
	}
	locs, err := s.Locations.Load()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if err := locs.SetLocation(name, loc, kind, s.space()); err != nil {
		return domain.SyncItemChanged{}, err
	}
	if err := s.Locations.Save(locs); err != nil {
		return domain.SyncItemChanged{}, err
	}
	return s.changed(name, "")
}

// TellUnset は、置き場所の指定を外したことを、項目の名前で受け取る先をつなぎます。
func (s *Service) TellUnset(to func(itemName string) error) {
	s.OnUnset = func(ev domain.SyncItemChanged) error { return to(string(ev.ItemName)) }
}

// UnsetLocation は、この PC での置き場所の指定を外します（REQ-0001-12）。
func (s *Service) UnsetLocation(rawName, rawPath string) (domain.SyncItemChanged, error) {
	ev, err := s.edit(func() (domain.SyncItemChanged, error) { return s.unsetLocation(rawName, rawPath) })
	if err == nil && s.OnUnset != nil {
		// ロックを放してから呼ぶ（写しも同じロックを取る）。もう外れているので、伝えられなくても誤りにしない：
		// 常駐の見回りか、次に置き場所を指定する前に、もう一度そろえる。
		_ = s.OnUnset(ev)
	}
	return ev, err
}

func (s *Service) unsetLocation(rawName, rawPath string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	locs, err := s.Locations.Load()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if _, found := locs.UnsetLocation(name, domain.Location(rawPath), s.platform()); !found {
		return domain.SyncItemChanged{}, fmt.Errorf("項目 %s に置き場所 %s は指定されていません", name, rawPath)
	}
	if err := s.Locations.Save(locs); err != nil {
		return domain.SyncItemChanged{}, err
	}
	return s.changed(name, "")
}

func (s *Service) changed(name domain.ItemName, state domain.EntryState) (domain.SyncItemChanged, error) {
	items, _, err := s.Reload()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	for _, it := range items {
		if it.Name == name {
			return domain.SyncItemChanged{ItemName: name, State: it.State, Kind: it.Kind, Locations: it.Locations, ItemMarks: it.ItemMarks}, nil
		}
	}
	return domain.SyncItemChanged{ItemName: name, State: state}, nil
}

// Reload は、記載のファイルを読み直し、共有されている項目をすべて SyncItem として返します
// （POL-0001。置き場所が無い項目も含めます）。形の誤った記載は Problem として返し、
// 記載ごとに 1 回だけ通知を頼みます（INV-0003・INV-0007）。決まった書き方でない正しい記載は、
// 決まった書き方に書き直します（INV-0008）。
func (s *Service) Reload() ([]domain.SyncItem, []Problem, error) { return s.reload(true) }

// reload は Reload の中身です。write が false なら、書き直さず、種類を覚えず、通知しません。
func (s *Service) reload(write bool) ([]domain.SyncItem, []Problem, error) {
	files, err := s.Entries.List()
	if err != nil {
		return nil, nil, err
	}
	locs, err := s.Locations.Load()
	if err != nil {
		return nil, nil, err
	}
	overlaps := locs.Overlaps(s.space())
	var items []domain.SyncItem
	var problems []Problem
	kinds := map[string]string{}
	var failed map[string]bool // 書かずに読むときの、常駐が書き直せなかったと覚えた記載
	if !write {
		failed = s.notRewritten()
	}
	for file, data := range files {
		var readErr error
		if data == nil {
			readErr = errors.New("記載のファイルを読めません（権限か、ファイルでないもの）")
		}
		name, r, kind := domain.Classify(file, data, readErr)
		switch kind {
		case domain.BadFileName:
			problems = append(problems, Problem{FileName: file, Kind: kind, Reason: "ファイル名が名前の決まりに合わない"})
			continue
		case domain.NameMismatch:
			problems = append(problems, Problem{FileName: file, Item: name, Kind: kind, Reason: "記載の中の名前がファイル名と違う"})
		case domain.Unreadable:
			problems = append(problems, Problem{FileName: file, Item: name, Kind: kind, Unread: data == nil, Reason: "記載が読めない（" + r.Err.Error() + "）"})
		default:
			if !r.Canonical && write {
				// 決まった書き方でない正しい記載だけを、今の書き方に書き直す（INV-0008）。書けなくても、ほかの項目は続ける。
				if werr := s.Entries.Rewrite(file, r.Entry.Encode()); werr != nil {
					problems = append(problems, Problem{FileName: file, Item: name, Kind: domain.NotRewritten, Reason: "記載を決まった書き方に書き直せない（" + werr.Error() + "）"})
					r = domain.EntryRead{Exists: true, Err: werr}
				}
			}
			if !r.Canonical && !write && (failed[Problem{FileName: file, Item: name, Kind: domain.NotRewritten}.key()] || !rewritable(s.Entries, file)) {
				problems = append(problems, Problem{FileName: file, Item: name, Kind: domain.NotRewritten, Reason: "記載を決まった書き方に書き直せない"})
				r = domain.EntryRead{Exists: true, Err: errNotRewritten}
			}
		}
		it := domain.SyncItem{Name: name, State: r.State(), Kind: r.Kind(), Locations: locs.Of(name), EntryFile: file}
		it.Overlapping = overlaps[name]
		if r.Err == nil {
			kinds[file] = string(it.Kind)
			it.KindMismatched = locs.OfKind(name, otherKind(it.Kind))
		}
		if it.State == domain.Listed && it.Kind == domain.FolderItem {
			bad, err := s.fillExcludes(&it, write, failed)
			if err != nil {
				return nil, nil, err
			}
			for i := range bad {
				bad[i].Quiet = len(it.Locations) == len(it.KindMismatched)
			}
			problems = append(problems, bad...)
		}
		items = append(items, it)
	}
	if err := s.rememberKinds(files, kinds, problems, write); err != nil {
		return nil, nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	sort.Slice(problems, func(i, j int) bool { return problems[i].key() < problems[j].key() })
	if write {
		if err := s.notifyOnce(items, problems); err != nil {
			return nil, nil, err
		}
	}
	return items, problems, nil
}

func (s *Service) notifyOnce(items []domain.SyncItem, problems []Problem) error {
	if s.Memory == nil {
		return nil
	}
	seen, err := s.Memory.Notified()
	if err != nil {
		return err
	}
	if s.unsaved != nil {
		seen = s.unsaved
	}
	prev := map[string]domain.ProblemKind{}
	for f, k := range seen {
		prev[f] = domain.ProblemKind(k)
	}
	now := map[string]domain.ProblemKind{}
	byFile := map[string]Problem{}
	closed := map[domain.ItemName]bool{} // 除外のフォルダーを開けない項目
	for _, p := range problems {
		if p.Exclude && p.FileName == domain.EncodeFileName(p.Item) {
			closed[p.Item] = true
		}
		if p.Quiet {
			if prev[p.key()] == p.Kind {
				now[p.key()] = p.Kind // 前に知らせた誤りが直っていない：指定し直しても、もう知らせない
			}
			continue // まだ知らせていなければ覚えない：置き場所が指定されたら、そのときに知らせる
		}
		now[p.key()] = p.Kind
		byFile[p.key()] = p
	}
	for _, it := range items { // 今は除外を読んでいない項目（外した・記載が読めない・除外のフォルダーを開けない）：直ったとは確かめていないので、覚えを残す
		if it.State == domain.Listed && !closed[it.Name] {
			continue
		}
		for k, kind := range prev {
			if strings.HasPrefix(k, excludeKey(it.Name, "")) {
				now[k] = kind
			}
		}
	}
	notify, nextKinds := domain.NotifyOnce(prev, now)
	for _, f := range notify {
		p := byFile[f]
		ev := domain.BadEntryNotificationRequested{FileName: p.FileName, Reason: p.Reason}
		if s.Notifier != nil {
			if err := s.Notifier.Notify("tomonari："+p.Title(), fmt.Sprintf("%s：%s。%s", ev.FileName, ev.Reason, Remedy(p, s.Tray))); err != nil {
				return err
			}
		}
	}
	next := map[string]string{}
	for f, k := range nextKinds {
		next[f] = string(k)
	}
	// 直った記載の覚えは消す（また誤ればもう一度知らせる）。
	if s.unsaved == nil && maps.Equal(next, seen) {
		return nil
	}
	s.unsaved = nil
	if err := s.Memory.SetNotified(next); err != nil {
		s.unsaved = next // 空き容量が無いなど：ほかの項目は写し続け、同じ誤りを何度も知らせない（INV-0007）
	}
	return nil
}

// List は、一覧を返します（置き場所の無い項目も含みます）。
func (s *Service) List() ([]ItemView, []Problem, error) {
	unlock, err := s.lock()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	items, problems, err := s.Reload()
	if err != nil {
		return nil, nil, err
	}
	return s.views(items), problems, nil
}

// Peek は、List と同じ一覧を、何も書かず、通知せず、ロックを取らずに返します（常駐でないプロセスが読む口。POL-0XFATGNJ）。
// 読めないときは直前に読めた一覧を返し、続けて読めなければ、理由を PeekTrouble が返します。
func (s *Service) Peek() ([]ItemView, []Problem, error) {
	items, problems, err := s.peek()
	if err != nil {
		return nil, nil, err
	}
	return s.views(items), problems, nil
}

// PeekSync は、Peek と同じ読み方で、SyncItem を返します。
func (s *Service) PeekSync() ([]domain.SyncItem, error) {
	items, _, err := s.peek()
	return items, err
}

// PeekTrouble は、Peek が続けて読めないでいる理由です（無ければ空）。
func (s *Service) PeekTrouble() string {
	s.peekMu.Lock()
	defer s.peekMu.Unlock()
	if s.peekErr == nil || s.peekFails < 2 {
		return ""
	}
	return "同期する項目の一覧を読めません：" + s.peekErr.Error()
}

func (s *Service) peek() ([]domain.SyncItem, []Problem, error) {
	items, problems, err := s.reload(false)
	s.peekMu.Lock()
	defer s.peekMu.Unlock()
	if err != nil {
		s.peekFails, s.peekErr = s.peekFails+1, err
		if !s.peekRead {
			return nil, nil, err
		}
		return slices.Clone(s.peekItems), slices.Clone(s.peekProbs), nil
	}
	s.peekItems, s.peekProbs, s.peekRead, s.peekFails, s.peekErr = items, problems, true, 0, nil
	return slices.Clone(items), slices.Clone(problems), nil
}

var errNotRewritten = errors.New("記載を決まった書き方に書き直せない")

// rewriteProbe は、記載を書き直せるかを、何も書かずに確かめる口です（持たない置き場では、確かめない）。
type rewriteProbe interface{ CanRewrite(fileName string) error }

// rewritable は、書き直せないと分かる記載でないかを返します。空き容量が無いと、常駐は書き直せなかった覚えも
// 残せないことがあるので、覚えだけに頼りません。
func rewritable(store EntryStore, fileName string) bool {
	p, ok := store.(rewriteProbe)
	return !ok || p.CanRewrite(fileName) == nil
}

// notRewritten は、常駐が書き直せなくて知らせを頼んだ記載を、覚えを読むだけで返します。
func (s *Service) notRewritten() map[string]bool {
	out := map[string]bool{}
	if s.Memory == nil {
		return out
	}
	seen, err := s.Memory.Notified()
	if err != nil {
		return out
	}
	for k, kind := range seen {
		if domain.ProblemKind(kind) == domain.NotRewritten {
			out[k] = true
		}
	}
	return out
}

func (s *Service) views(items []domain.SyncItem) []ItemView {
	var out []ItemView
	for _, it := range items {
		out = append(out, ItemView{Name: it.Name, State: it.State, Kind: it.Kind, Locations: it.Locations, ItemMarks: it.ItemMarks, Again: s.kindsAgain(it)})
	}
	return out
}

// ErrNotListed は、項目が一覧にないことを表します。
var ErrNotListed = domain.ErrNotInList

// Fixable は、足し直せば直る記載の誤りかです。
func (p Problem) Fixable() bool {
	return !p.Exclude && p.Kind != domain.BadFileName && p.Kind != domain.NotRewritten && !p.Unread && p.Item != ""
}

// Remedy は、記載の誤りの直し方の案内です。
// tray なら、端末のコマンドではなく、画面の言葉で案内します。
func Remedy(p Problem, tray bool) string {
	if p.Exclude {
		return excludeRemedy(p, tray)
	}
	if p.Kind == domain.BadFileName {
		return "このファイル名は項目の名前に戻せないので、tomonari の記載のフォルダーにある「" + p.FileName + "」を、ほかの PC でも消すか正しい名前に直してください"
	}
	if p.Unread {
		return "tomonari の記載のフォルダーにある「" + p.FileName + "」を読めるようにしてください（ファイルでなければ、別の場所へ移してから、" + again(p, tray) + "）"
	}
	if p.Kind == domain.NotRewritten {
		return "記載の中身は正しいので、tomonari の記載のフォルダーに書き込めるようにしてください（空き容量と権限）。書ければ自分で直ります"
	}
	if tray {
		return "タスクトレイの tomonari の画面の「同期する項目」にある「正しい記載に直す」で直せます（要らなければ、一覧から外せます）"
	}
	if p.Hint == domain.FolderItem {
		return "tomonari item add --folder " + string(p.Item) + " で正しい記載に直せます（外すなら tomonari item remove " + string(p.Item) + "）"
	}
	return "tomonari item add " + string(p.Item) + " で正しい記載に直せます（外すなら tomonari item remove " + string(p.Item) + "）"
}

func again(p Problem, tray bool) string {
	folder, as := "", ""
	if p.Hint == domain.FolderItem {
		folder, as = "--folder ", "フォルダーとして"
	}
	if tray {
		return "画面の「項目を足す」で " + string(p.Item) + " を" + as + "足し直してください"
	}
	return "tomonari item add " + folder + string(p.Item) + " を打ってください"
}

// HasBadEntry は、記載の形の誤り（ファイル名の誤りと、この PC に置き場所の無い項目の記載の誤りを含む）があるかです。
// 置き場所の無い項目の、除外の記載の誤りは数えません（POL-0006）。
// 写しがロックを取ったまま呼ぶので、ロックを取りません。
func (s *Service) HasBadEntry() bool { return s.hasBadEntry(true) }

// PeekHasBadEntry は、HasBadEntry を、何も書かず、通知せずに答えます。
// 読めないときは直前に読めた結果で答え、続けて読めなければ、あるとします（POL-0XFATGNJ）。
func (s *Service) PeekHasBadEntry() bool {
	items, problems, err := s.reload(false)
	s.peekMu.Lock()
	defer s.peekMu.Unlock()
	if err == nil {
		s.peekItems, s.peekProbs, s.peekRead, s.badFails = items, problems, true, 0
		return badEntry(problems)
	}
	// Peek の失敗とは分けて数える（1 回の要求で両方が呼ばれても、続けて読めないとは数えない）。
	s.badFails++
	return !s.peekRead || s.badFails >= 2 || badEntry(s.peekProbs)
}

func (s *Service) hasBadEntry(write bool) bool {
	_, problems, err := s.reload(write)
	if err != nil {
		return true // 一覧か置き場所を読めず、どの項目も写せない：動いているとは言わない
	}
	return badEntry(problems)
}

func badEntry(problems []Problem) bool {
	for _, p := range problems {
		if (p.Exclude || p.Kind != NotRewritten) && !p.Quiet { // 除外を書き直せないときは、フォルダーの同期が止まっている（POL-0006）
			return true
		}
	}
	return false
}
