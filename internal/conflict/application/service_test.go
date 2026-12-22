package application_test

import (
	"errors"
	"testing"

	"github.com/perorin0418/tomonari/internal/conflict/application"
	"github.com/perorin0418/tomonari/internal/conflict/domain"
)

type host struct{}

func (host) Conflicts() ([]domain.Conflict, error) { return nil, nil }
func (host) Resolve(domain.Resolution) error       { return nil }

type notes struct{ n int }

func (n *notes) Notify(string, string) error { n.n++; return nil }

// AC-0003-05-NOTIFY（取り下げたら覚えを消し、また止まったらもう一度知らせる。解けた後に見つけ直しても知らせない）
func TestAC_0003_05_NotifyAfterWithdraw(t *testing.T) {
	n := &notes{}
	s := &application.Service{Host: host{}, Notifier: n, Store: &application.MemoryReviews{}}
	c := domain.Conflict{ID: "a|config-file|x", Item: "a"}
	s.ConflictDetected(c)
	s.ConflictDetected(c) // 見せ直し
	afterTwo := n.n
	s.ConflictWithdrawn(c.ID)
	s.ConflictDetected(c) // 取り下げの後にまた止まった
	afterWithdraw := n.n
	s.ConflictResolved(c.ID)
	s.ConflictDetected(c) // 解けた後に、同じ識別を見つけ直した
	t.Logf("実際: 見せ直しまでの通知=%d、取り下げの後にまた止まったときの通知=%d、解けた後に見つけ直したときの通知=%d", afterTwo, afterWithdraw, n.n)
	if afterTwo != 1 || afterWithdraw != 2 || n.n != 2 {
		t.Fatal("通知の回数が違います")
	}
}

type countingHost struct{ calls int }

func (h *countingHost) Conflicts() ([]domain.Conflict, error) { return nil, nil }
func (h *countingHost) Resolve(domain.Resolution) error       { h.calls++; return nil }

// AC-0003-07-CHOOSE（前に選んだ処理が途中で終わり、submitted のまま残っていても選び直せる）
func TestAC_0003_07_ChooseAfterInterrupted(t *testing.T) {
	h := &countingHost{}
	store := &application.MemoryReviews{}
	c := domain.Conflict{ID: "a|config-file|x", Item: "a", Versions: []domain.FileVersion{{ID: "h:1", Exists: true}}}
	_ = store.Save(map[domain.ConflictId]*domain.ConflictReview{c.ID: {ID: c.ID, Item: "a", State: domain.Submitted, Notified: true}})
	s := &application.Service{Host: h, Store: store}
	err := s.Choose(c, application.Choice{Kind: domain.ChooseVersion, VersionID: "h:1", Seen: []string{"h:1"}})
	t.Logf("実際: 誤り=%v、写しへ渡した回数=%d", err, h.calls)
	if err != nil || h.calls != 1 {
		t.Fatal("submitted のまま残ったぶつかりを選び直せません")
	}
}

type failingHost struct {
	conflicts []domain.Conflict
	listErr   error
	err       error
}

func (h *failingHost) Conflicts() ([]domain.Conflict, error) { return h.conflicts, h.listErr }
func (h *failingHost) Resolve(domain.Resolution) error       { return h.err }

// AC-0007-14-HOLD-REFUSE（ぶつかりの選んだ結果。断られても、覚えは待っている状態のまま、停止が解けたら選び直せる）
func TestAC_0007_14_ChooseWhileHeld(t *testing.T) {
	c := domain.Conflict{ID: "a|config-file|x", Item: "a", Versions: []domain.FileVersion{{ID: "h:1", Exists: true}}}
	h := &failingHost{conflicts: []domain.Conflict{c}, err: errors.New("新しい版への入れ替えを待っている")}
	n := &notes{}
	store := &application.MemoryReviews{}
	s := &application.Service{Host: h, Notifier: n, Store: store}
	s.ConflictDetected(c)
	ch := application.Choice{Kind: domain.ChooseVersion, VersionID: "h:1", Seen: []string{"h:1"}}
	err := s.Choose(c, ch)
	rs, _ := store.Load()
	state := rs[c.ID].State
	h.err = nil
	again := s.Choose(c, ch)
	t.Logf("実際: 断られた理由=%v、覚えの状態=%s、通知=%d、停止が解けた後=%v", err, state, n.n, again)
	if err == nil || state != domain.Awaiting || n.n != 1 || again != nil {
		t.Fatal("断られた後に選び直せません")
	}
}

// AC-0003-06-SHOW（写しの状態を読めないときに「無い」と取り違えず、覚えも片付けない）
func TestAC_0003_06_ListUnreadable(t *testing.T) {
	c := domain.Conflict{ID: "a|config-file|x", Item: "a"}
	h := &failingHost{listErr: errors.New("状態のファイルが壊れています")}
	store := &application.MemoryReviews{}
	s := &application.Service{Host: h, Notifier: &notes{}, Store: store}
	s.ConflictDetected(c)
	_, err := s.List()
	rs, _ := store.Load()
	t.Logf("実際: 誤り=%v、覚えの状態=%s", err, rs[c.ID].State)
	if err == nil || rs[c.ID].State != domain.Awaiting {
		t.Fatal("読めない誤りを示さないか、覚えを片付けました")
	}
}
