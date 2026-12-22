// Package application は、ぶつかりの解決（conflict）のアプリケーション層です。
// 写しの公開の口（REL-0002）を照会し、選んだ結果を渡します。置き場所や保管庫には直接書きません（INV-0203）。
package application

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/perorin0418/tomonari/internal/conflict/domain"
)

// Host は、写しの公開の口です。
type Host interface {
	Conflicts() ([]domain.Conflict, error)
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
	// OnError は、イベントの受け口で起きた誤り（覚えの読み書き・通知）を知らせます（ログに書く）。
	OnError func(error)
	mu      sync.Mutex
}

func (s *Service) report(err error) {
	if err != nil && s.OnError != nil {
		s.OnError(err)
	}
}

// Locker は、プロセスをまたいで覚えの読み書きをまとめられる ReviewStore です。
type Locker interface{ WithLock(func() error) error }

func (s *Service) withReviews(f func(map[domain.ConflictId]*domain.ConflictReview) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.Store.(Locker); ok {
		return l.WithLock(func() error { return s.withReviewsLocked(f) })
	}
	return s.withReviewsLocked(f)
}

func (s *Service) withReviewsLocked(f func(map[domain.ConflictId]*domain.ConflictReview) error) error {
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
	for id, r := range rs {
		if r.State == domain.Withdrawn {
			delete(rs, id) // 取り下げた覚えは通知の印も消えているので、残す意味が無い
		}
	}
	return s.Store.Save(rs)
}

// ConflictDetected は、写しがぶつかりを見つけた（見せ直した）ときに呼ばれます。
func (s *Service) ConflictDetected(c domain.Conflict) {
	s.report(s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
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
				fmt.Sprintf("%s（%s）は、置き場所と保管庫で中身が食い違うので、上書きせずに止めました。tomonari conflicts で差分を見て選んでください", ev.Item, kind))
		}
		return nil
	}))
}

// ConflictResolved は、ぶつかりが解けたときに呼ばれます。
func (s *Service) ConflictResolved(id domain.ConflictId) {
	s.report(s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		if r := rs[id]; r != nil {
			r.Accepted()
		}
		return nil
	}))
}

// ConflictWithdrawn は、ぶつかりが取り下げられたときに呼ばれます。
func (s *Service) ConflictWithdrawn(id domain.ConflictId) {
	s.report(s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		if r := rs[id]; r != nil {
			r.Withdraw()
		}
		return nil
	}))
}

// ResolutionRejected は、選んだ結果が拒まれたときに呼ばれます。
func (s *Service) ResolutionRejected(c domain.Conflict) {
	s.report(s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		if r := rs[c.ID]; r != nil {
			r.Rejected()
		}
		return nil
	}))
}

// List は、止めているぶつかりの一覧を返します（写しを照会する。INV-0203）。
// 写しの一覧に無いのに、選ぶのを待つ覚えが残っていれば片付けます（コマンドの側だけで行う）。
func (s *Service) List() ([]domain.Conflict, error) {
	list, err := s.Host.Conflicts()
	if err != nil {
		return nil, err // 読めないだけなので、覚えは片付けない
	}
	live := map[domain.ConflictId]bool{}
	for _, c := range list {
		live[c.ID] = true
	}
	s.report(s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		for id, r := range rs {
			if !live[id] && (r.State == domain.Awaiting || r.State == domain.Submitted) {
				r.Accepted()
			}
		}
		return nil
	}))
	return list, nil
}

// Find は、項目の名前か識別でぶつかりを探します。
func (s *Service) Find(key string) (domain.Conflict, error) {
	list, err := s.Host.Conflicts()
	if err != nil {
		return domain.Conflict{}, err
	}
	var found []domain.Conflict
	for _, c := range list {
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
		if ch.Kind == domain.ChooseVersion && !c.Contains(ch.VersionID) && slices.Contains(ch.Seen, ch.VersionID) {
			// 見たときにはあった版が、もう無い：新しい版を見せ直せるよう、拒んだことにする（REQ-0003-07）。
			return fmt.Errorf("%w：選んでいる間に版が変わりました", domain.ErrResolutionRejected)
		}
		return err
	}
	err := s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
		r := rs[c.ID]
		if r == nil || r.State == domain.Closed || r.State == domain.Withdrawn {
			// 見せている覚えが無い（取り下げ・解けた後にまた止まった、覚えを失った）：新しく見せ始める。通知は写しのイベントで頼む。
			r = &domain.ConflictReview{ID: c.ID, Item: c.Item, State: domain.Awaiting, Notified: r != nil && r.Notified}
			rs[c.ID] = r
		}
		if r.State == domain.Submitted {
			// 前に選んだ処理が途中で終わり、submitted のまま残っていた：選び直せるよう戻す。
			// 写しは見た版を今の版と比べ直して受け付けるので、選び直しても二重に届かない。
			r.Rejected()
		}
		return r.Choose()
	})
	if err != nil {
		return err
	}
	rerr := s.Host.Resolve(domain.ToResolution(c.ID, ch.Kind, ch.VersionID, ch.Merged, ch.Seen))
	if rerr != nil && !errors.Is(rerr, domain.ErrResolvedLocalWrite) {
		// 写しが受け付けなかった（拒んだ・保管庫につながらない）：もう一度選べるよう awaiting に戻す。
		s.report(s.withReviews(func(rs map[domain.ConflictId]*domain.ConflictReview) error {
			if r := rs[c.ID]; r != nil {
				r.Rejected()
			}
			return nil
		}))
	}
	return rerr
}

// MemoryReviews は、試験のための ReviewStore です。
type MemoryReviews struct {
	m map[domain.ConflictId]*domain.ConflictReview
}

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
