// Package application は、同期の一覧（syncset）のアプリケーション層です。
// 項目を足す・外す・置き場所を決める操作と、写しへ渡す SyncItem の組み立てを受け持ちます。
package application

import (
	"errors"
	"fmt"
	"sort"

	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// EntryStore は、この PC の中の項目の記載のファイルを読み書きします。
// キーは記載のファイル名（domain.EncodeFileName で置き換えた名前）です。
type EntryStore interface {
	List() (map[string][]byte, error)
	Write(fileName string, data []byte) error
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

// Problem は、状態を見るコマンドに示す記載の誤りです。
type Problem struct {
	FileName string
	Item     domain.ItemName // ファイル名から名前に戻せたときだけ
	Reason   string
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
}

// Add は、項目を一覧に足します（REQ-0001-01・REQ-0001-14・REQ-0001-10、INV-0004）。
func (s *Service) Add(rawName string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	file := domain.EncodeFileName(name)
	files, err := s.Entries.List()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	want := domain.ItemEntry{Name: name}.Encode()
	if cur, ok := files[file]; ok {
		if entry, canonical, derr := domain.DecodeEntry(cur); derr == nil && canonical && entry.Name == name && !bool(entry.Removed) {
			return s.changed(name, domain.Listed) // すでに listed なら何も変えない
		}
	}
	if err := s.Entries.Write(file, want); err != nil {
		return domain.SyncItemChanged{}, err
	}
	return s.changed(name, domain.Listed)
}

// Remove は、項目を一覧から外します。記載のファイルは消さず、外した印を付けます（REQ-0001-13・INV-0004）。
func (s *Service) Remove(rawName string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	file := domain.EncodeFileName(name)
	files, err := s.Entries.List()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if _, ok := files[file]; !ok {
		return domain.SyncItemChanged{}, fmt.Errorf("項目 %s は一覧にありません", name)
	}
	if err := s.Entries.Write(file, domain.ItemEntry{Name: name, Removed: true}.Encode()); err != nil {
		return domain.SyncItemChanged{}, err
	}
	return s.changed(name, domain.Removed)
}

// SetLocation は、この PC での置き場所を項目に指定します（REQ-0001-03・REQ-0001-04・REQ-0001-11）。
func (s *Service) SetLocation(rawName, rawPath string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	loc, err := domain.NewLocation(rawPath)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	files, err := s.Entries.List()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if _, ok := files[domain.EncodeFileName(name)]; !ok {
		return domain.SyncItemChanged{}, fmt.Errorf("項目 %s は一覧にありません。先に足してください", name)
	}
	locs, err := s.Locations.Load()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if err := locs.SetLocation(name, loc); err != nil {
		return domain.SyncItemChanged{}, err
	}
	if err := s.Locations.Save(locs); err != nil {
		return domain.SyncItemChanged{}, err
	}
	return s.changed(name, "")
}

// UnsetLocation は、この PC での置き場所の指定を外します（REQ-0001-12）。
func (s *Service) UnsetLocation(rawName, rawPath string) (domain.SyncItemChanged, error) {
	name, err := domain.NewItemName(rawName)
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	locs, err := s.Locations.Load()
	if err != nil {
		return domain.SyncItemChanged{}, err
	}
	if _, found := locs.UnsetLocation(name, domain.Location(rawPath)); !found {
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
		name, nerr := domain.DecodeFileName(file)
		if nerr != nil {
			problems = append(problems, Problem{FileName: file, Reason: "ファイル名が名前の決まりに合わない"})
			continue
		}
		entry, canonical, derr := domain.DecodeEntry(data)
		switch {
		case derr != nil:
			problems = append(problems, Problem{FileName: file, Item: name, Reason: "記載が読めない（" + derr.Error() + "）"})
			items = append(items, domain.SyncItem{Name: name, State: domain.Invalid, Locations: locs.Of(name)})
			continue
		case entry.Name != name:
			problems = append(problems, Problem{FileName: file, Item: name, Reason: "記載の中の名前がファイル名と違う"})
			items = append(items, domain.SyncItem{Name: name, State: domain.Invalid, Locations: locs.Of(name)})
			continue
		}
		if !canonical {
			if werr := s.Entries.Write(file, entry.Encode()); werr != nil {
				return nil, nil, werr
			}
		}
		items = append(items, domain.SyncItem{Name: name, State: entry.State(), Locations: locs.Of(name)})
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
	next := map[string]string{}
	for _, p := range problems {
		if seen[p.FileName] == p.Reason {
			next[p.FileName] = p.Reason
			continue
		}
		if s.Notifier != nil {
			if err := s.Notifier.Notify("tomonari：同期の一覧の記載に誤りがあります",
				fmt.Sprintf("%s：%s。tomonari status で確かめ、tomonari item add で直せます", p.FileName, p.Reason)); err != nil {
				return err
			}
		}
		next[p.FileName] = p.Reason
	}
	// 直った記載の覚えは消す（また誤ればもう一度知らせる）。
	return s.Memory.SetNotified(next)
}

// List は、一覧を返します（置き場所の無い項目も含みます）。
func (s *Service) List() ([]ItemView, []Problem, error) {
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
var ErrNotListed = errors.New("項目は一覧にありません")
