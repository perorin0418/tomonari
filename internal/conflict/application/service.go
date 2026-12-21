// Package application は、ぶつかりの解決（conflict）のアプリケーション層です。
// 写しの公開の口（REL-0002）を照会し、選んだ結果を渡します。置き場所や保管庫には直接書きません（INV-0203）。
package application

import (
	"fmt"
	"strings"
	"sync"

	"github.com/perorin0418/tomonari/internal/conflict/domain"
)

// Host は、写しの公開の口です。
type Host interface {
	Conflicts() []domain.Conflict
	Resolve(domain.Resolution) error
}

// Notifier はデスクトップ通知を頼みます。
type Notifier interface {
	Notify(title, body string) error
}

// ReviewStore は、この PC の ConflictReview を覚えます（通知したかを含む）。
type ReviewStore interface {
	Load() (map[domain.ConflictId]*domain.ConflictReview, error)
	Save(map[domain.ConflictId]*domain.ConflictReview) error
}

// Service は、ぶつかりの解決です。写しの公開のイベントを受けます。
type Service struct {
	Host     Host
	Notifier Notifier
	Store    ReviewStore
	mu       sync.Mutex
}

func (s *Service) withReviews(f func(map[domain.ConflictId]*domain.ConflictReview) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.Store.Load()
	if err != nil {
		return err
	}
	if rs == nil {
		rs = map[domain.ConflictId]*domain.ConflictReview{}
	}
	if err := f(rs); err != nil {
		return err
	}
	return s.Store.Save(rs)
}

// ConflictDetected は、写しがぶつかりを見つけた（見せ直した）ときに呼ばれます。
func (s *Service) ConflictDetected(c domain.Conflict) {
	_ = s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		r := rs[c.ID]
		if r == nil || r.State == domain.Closed || r.State == domain.Withdrawn {
			notified := r != nil && r.State == domain.Closed && r.Notified
			r = &domain.ConflictReview{Notified: notified}
			rs[c.ID] = r
		}
		if ev, ok := r.Open(c); ok && s.Notifier != nil {
			kind := "設定ファイル"
			if domain.IsEntry(c) {
				kind = "項目の記載"
			}
			return s.Notifier.Notify("tomonari：ぶつかりで止めました",
				fmt.Sprintf("%s（%s）を、2 か所で別々に変えたので止めました。tomonari conflicts で差分を見て選んでください", ev.Item, kind))
		}
		return nil
	})
}

// ConflictResolved は、ぶつかりが解けたときに呼ばれます。
func (s *Service) ConflictResolved(id domain.ConflictId) {
	_ = s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		if r := rs[id]; r != nil {
			r.Accepted()
		}
		return nil
	})
}

// ConflictWithdrawn は、ぶつかりが取り下げられたときに呼ばれます。
func (s *Service) ConflictWithdrawn(id domain.ConflictId) {
	_ = s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		if r := rs[id]; r != nil {
			r.Withdraw()
		}
		return nil
	})
}

// ResolutionRejected は、選んだ結果が拒まれたときに呼ばれます。
func (s *Service) ResolutionRejected(c domain.Conflict) {
	_ = s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		if r := rs[c.ID]; r != nil {
			r.Rejected()
		}
		return nil
	})
}

// List は、止めているぶつかりの一覧を返します（写しを照会する。INV-0203）。
func (s *Service) List() []domain.Conflict { return s.Host.Conflicts() }

// Find は、項目の名前か識別でぶつかりを探します。
func (s *Service) Find(key string) (domain.Conflict, error) {
	var found []domain.Conflict
	for _, c := range s.Host.Conflicts() {
		if string(c.ID) == key || string(c.Item) == key {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 0:
		return domain.Conflict{}, fmt.Errorf("%s のぶつかりはありません（tomonari conflicts で一覧を見られます）", key)
	case 1:
		return found[0], nil
	}
	return domain.Conflict{}, fmt.Errorf("%s のぶつかりが複数あります。ぶつかりの識別で指定してください", key)
}

// SeenToken は、利用者が見た版の組を表す短い文字列です（選ぶときに添え、見ている間の変わりを見つける）。
func SeenToken(c domain.Conflict) string {
	var ids []string
	for _, v := range c.Versions {
		ids = append(ids, v.ID)
	}
	return strings.Join(ids, ",")
}

// Choice は、利用者の選んだものです。
type Choice struct {
	Kind      domain.ChoiceKind
	VersionID string
	Merged    []byte
	Seen      []string // 利用者が見ていた版の識別
}

// Choose は、選んだ結果を写しへ渡します（INV-0201・INV-0203）。拒まれたら、新しい版を見せ直せるよう誤りを返します。
func (s *Service) Choose(c domain.Conflict, ch Choice) error {
	if err := domain.CheckChoice(c, ch.Kind, ch.VersionID); err != nil {
		return err
	}
	err := s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		r := rs[c.ID]
		if r == nil {
			r = &domain.ConflictReview{ID: c.ID, Item: c.Item, State: domain.Awaiting, Notified: true}
			rs[c.ID] = r
		}
		if r.State != domain.Awaiting {
			r.State = domain.Awaiting
		}
		return r.Choose()
	})
	if err != nil {
		return err
	}
	return s.Host.Resolve(domain.ToResolution(c.ID, ch.Kind, ch.VersionID, ch.Merged, ch.Seen))
}

// MemoryReviews は、試験のための ReviewStore です。
type MemoryReviews struct{ m map[domain.ConflictId]*domain.ConflictReview }

// Load は覚えを返します。
func (m *MemoryReviews) Load() (map[domain.ConflictId]*domain.ConflictReview, error) {
	out := map[domain.ConflictId]*domain.ConflictReview{}
	for k, v := range m.m {
		c := *v
		out[k] = &c
	}
	return out, nil
}

// Save は覚えを書きます。
func (m *MemoryReviews) Save(rs map[domain.ConflictId]*domain.ConflictReview) error {
	m.m = rs
	return nil
}
