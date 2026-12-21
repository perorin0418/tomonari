package application_test

import (
	"testing"

	"github.com/perorin0418/tomonari/internal/conflict/application"
	"github.com/perorin0418/tomonari/internal/conflict/domain"
)

type host struct{}

func (host) Conflicts() []domain.Conflict    { return nil }
func (host) Resolve(domain.Resolution) error { return nil }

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
