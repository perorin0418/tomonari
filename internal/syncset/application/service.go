// Package application は、同期の一覧（syncset）のアプリケーション層です。
// 項目を足す・外す・置き場所を決める操作と、写しへ渡す SyncItem の組み立てを受け持ちます。
package application

import (
	"errors"
	"fmt"
	"maps"
	"sort"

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

// ProblemKind は、記載の形の誤りの区分です（通知の覚えは、ファイル名と区分で持つ。INV-0007）。
type ProblemKind = domain.ProblemKind

// 記載の形の誤りの区分。
const (
	BadFileName  = domain.BadFileName
	Unreadable   = domain.Unreadable
	NameMismatch = domain.NameMismatch
	NotRewritten = domain.NotRewritten
)

// Problem は、状態を見るコマンドに示す記載の誤りです。
type Problem struct {
	FileName string
	Item     domain.ItemName // ファイル名から名前に戻せたときだけ
	Kind     ProblemKind
	Reason   string
	Unread   bool // 記載の中身を読めない（権限が無いか、ファイルでない）
}

// Title は、誤りの見出しです。
func (p Problem) Title() string {
	if p.Kind == NotRewritten {
		return "同期の一覧の記載を書き直せません"
	}
	return "同期の一覧の記載に誤りがあります"
}

// ItemView は、一覧の 1 行です。
type ItemView struct {
	Name      domain.ItemName
	State     domain.EntryState
	Locations []domain.Location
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

func (s *Service) read(name domain.ItemName) (domain.EntryRead, string, error) {
	file := domain.EncodeFileName(name)
	files, err := s.Entries.List()
	if err != nil {
		return domain.EntryRead{}, file, err
	}
	data, ok := files[file]
	return domain.ReadEntry(name, data, ok), file, nil
}

// Add は、項目を一覧に足します（REQ-0001-01・REQ-0001-14・REQ-0001-10、INV-0004）。
func (s *Service) Add(rawName string) (domain.SyncItemChanged, error) {
	return s.edit(func() (domain.SyncItemChanged, error) { return s.add(rawName) })
}

func (s *Service) add(rawName string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	cur, file, err := s.read(name)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if next, write := domain.AddEntry(name, cur); write {
		if err := s.Entries.Write(file, next.Encode()); err != nil {
			return domain.SyncItemChanged{}, err
		}
	}
	return s.changed(name, domain.Listed)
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
	next, err := domain.RemoveEntry(name, cur)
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
	locs, err := s.Locations.Load()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	var real func(domain.Location) domain.Location
	if s.RealPath != nil {
		real = func(l domain.Location) domain.Location { return domain.Location(s.RealPath(string(l))) }
	}
	if err := locs.SetLocationOn(name, loc, real, s.platform()); err != nil {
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
	if _, found := locs.UnsetLocationOn(name, domain.Location(rawPath), s.platform()); !found {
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
			return domain.SyncItemChanged{ItemName: name, State: it.State, Locations: it.Locations}, nil
		}
	}
	return domain.SyncItemChanged{ItemName: name, State: state}, nil
}

// Reload は、記載のファイルを読み直し、共有されている項目をすべて SyncItem として返します
// （POL-0001。置き場所が無い項目も含めます）。形の誤った記載は Problem として返し、
// 記載ごとに 1 回だけ通知を頼みます（INV-0003・INV-0007）。決まった書き方でない正しい記載は、
// 決まった書き方に書き直します（INV-0008）。
func (s *Service) Reload() ([]domain.SyncItem, []Problem, error) {
	files, err := s.Entries.List()
	if err != nil {
		return nil, nil, err
	}
	locs, err := s.Locations.Load()
	if err != nil {
		return nil, nil, err
	}
	var items []domain.SyncItem
	var problems []Problem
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
			if !r.Canonical {
				// 決まった書き方でない正しい記載だけを、今の書き方に書き直す（INV-0008）。書けなくても、ほかの項目は続ける。
				if werr := s.Entries.Rewrite(file, r.Entry.Encode()); werr != nil {
					problems = append(problems, Problem{FileName: file, Item: name, Kind: domain.NotRewritten, Reason: "記載を決まった書き方に書き直せない（" + werr.Error() + "）"})
					r = domain.EntryRead{Exists: true, Err: werr}
				}
			}
		}
		items = append(items, domain.SyncItem{Name: name, State: r.State(), Locations: locs.Of(name), EntryFile: file})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	sort.Slice(problems, func(i, j int) bool { return problems[i].FileName < problems[j].FileName })
	if err := s.notifyOnce(problems); err != nil {
		return nil, nil, err
	}
	return items, problems, nil
}

func (s *Service) notifyOnce(problems []Problem) error {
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
	for _, p := range problems {
		now[p.FileName] = p.Kind
		byFile[p.FileName] = p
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
	var out []ItemView
	for _, it := range items {
		out = append(out, ItemView{Name: it.Name, State: it.State, Locations: it.Locations})
	}
	return out, problems, nil
}

// ErrNotListed は、項目が一覧にないことを表します。
var ErrNotListed = domain.ErrNotInList

// Fixable は、足し直せば直る記載の誤りかです。
func (p Problem) Fixable() bool {
	return p.Kind != domain.BadFileName && p.Kind != domain.NotRewritten && !p.Unread && p.Item != ""
}

// Remedy は、記載の誤りの直し方の案内です。
// tray なら、端末のコマンドではなく、画面の言葉で案内します。
func Remedy(p Problem, tray bool) string {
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
	return "tomonari item add " + string(p.Item) + " で正しい記載に直せます（外すなら tomonari item remove " + string(p.Item) + "）"
}

func again(p Problem, tray bool) string {
	if tray {
		return "画面の「項目を足す」で " + string(p.Item) + " を足し直してください"
	}
	return "tomonari item add " + string(p.Item) + " を打ってください"
}

// HasBadEntry は、記載の形の誤り（ファイル名の誤りと、この PC に置き場所の無い項目の誤りを含む）があるかです。
// 写しがロックを取ったまま呼ぶので、ロックを取りません。
func (s *Service) HasBadEntry() bool {
	_, problems, err := s.Reload()
	if err != nil {
		return true // 一覧か置き場所を読めず、どの項目も写せない：動いているとは言わない
	}
	for _, p := range problems {
		if p.Kind != NotRewritten {
			return true
		}
	}
	return false
}
