package infrastructure_test

import (
	"errors"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// AC-0009-06-OFFLINE-DEFAULT・INV-0127（選び待ちの間に手で消した中身は、ほかの PC に配らない）
func TestPendingFilesRemovedByHand(t *testing.T) {
	w, a, _ := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	c.Offline()
	w.Settle()
	c.Write(L1, "default")
	c.AddItem("a", L1, L2)
	w.Settle()
	c.Write(L1, "default-edited")
	w.Settle()
	c.Online()
	w.Settle()
	waiting := c.IsPending("a")
	c.Remove(L1)
	c.Remove(L2)
	w.Step(time.Minute)
	t.Logf("実際: 選び待ちだった=%v、消した後 C は %s、L1=%q、L2=%q、A=%q", waiting, pendingOf(t, c), mustRead(c, L1), mustRead(c, L2), mustRead(a, L1))
	check(t, waiting && a.Has(L1, "v1") && c.Has(L1, "v1") && c.Has(L2, "v1") && !c.IsPending("a"), "手で消した中身が配られたか、共有の中身になりません")
}

// INV-0105・POL-0102（届いていない変更があるときに、共有の中身と同じファイルを置き場所に足しても、変更は失われない）
func TestUnsentSurvivesAddedPlace(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	w.Settle()
	a.Write(L1, "edited")
	w.Settle()
	w.Step(time.Minute)
	a.Write(L2, "v1")
	_ = a.SetLocation("a", L2)
	w.Settle()
	a.Online()
	w.Step(time.Minute)
	t.Logf("実際: A の L1=%q・L2=%q、B=%q、%s", mustRead(a, L1), mustRead(a, L2), mustRead(b, L1), pendingOf(t, a))
	check(t, a.Has(L1, "edited") && a.Has(L2, "edited") && b.Has(L1, "edited"), "届いていない変更が失われました")
}

// AC-0008-17-KEEP-LOSER・AC-0008-20-NOTIFY-OTHER（届いた中身をまだ書けていない置き場所を書き換えた変更は、届いた中身を見ていない）
func TestChangeBeforeArrivedContentIsWritten(t *testing.T) {
	for _, offline := range []bool{false, true} {
		w, a, b := twoPCs(t)
		a.Engine.OnWarn = func(error) {}
		a.FS.FailWrite = map[string]bool{L1: true}
		b.Write(L1, "from-b")
		w.Settle()
		if offline {
			a.Offline()
			w.Settle()
		}
		a.FS.FailWrite = nil
		a.Write(L1, "from-a")
		w.Settle()
		if offline {
			a.Write(L1, "from-a2") // 送る前にもう一度書き換えても、見ていないことは変わらない
			w.Settle()
			a.Online()
		}
		w.Step(time.Minute)
		want := "from-a"
		if offline {
			want = "from-a2"
		}
		vs := versions(t, a, "a")
		t.Logf("実際: つながっていない間に変えた=%v、A=%q、B=%q、戻せる版=%+v、通知 %s", offline, mustRead(a, L1), mustRead(b, L1), vs, notices(a, b))
		check(t, both(a, b, want)(), "新しい方の中身になりません")
		check(t, len(vs) == 1 && vs[0].Kind == domain.Overwritten && vs[0].Maker == "laptop" && b.Overwritten("a", domain.NoticeOverwritten) == 1, "PC B の中身が残らないか、PC B に知らせません")
	}
}

// AC-0008-01-NEWEST（ほかの PC が元の中身に戻した変更も、中身が同じでも、新しい変更として比べる）
func TestNewerRevertWins(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	goTo(w, 10, 0)
	a.Write(L1, "from-a")
	goTo(w, 10, 5)
	b.Write(L1, "v2")
	goTo(w, 10, 10)
	b.Write(L1, "v1")
	w.Settle()
	b.Stopped = true // PC B に、置き換えられた中身を送り直させない
	a.Online()
	w.Settle()
	shared := vaultContent(w, a, "a")
	b.Stopped = false
	w.Step(time.Minute)
	t.Logf("実際: PC B が動いていない間の共有の中身=%q、A=%q、B=%q、通知 %s、戻せる版=%+v", shared, mustRead(a, L1), mustRead(b, L1), notices(a, b), versions(t, a, "a"))
	check(t, shared == "v1" && both(a, b, "v1")() && a.Overwritten("a", domain.NoticeOverwritten) == 1, "古い変更が、新しい戻しを置き換えました")
}

// stuckNotices は、キューを消せない AWS です。
type stuckNotices struct{ domain.Notices }

func (stuckNotices) DeleteQueue(string) error { return errors.New("AccessDenied") }

// AC-0006-13（キューを消せなくても、外された PC は、停止している間も 1 分以内に気づく）・INV-0121
func TestRemovedNoticedWithoutQueueDeletion(t *testing.T) {
	for _, held := range []bool{false, true} {
		w, a, b := twoPCs(t)
		if held {
			_ = b.Engine.RequestHold("新しい版 v9 に入れ替えている")
			w.Settle()
		}
		a.Engine.Notices = stuckNotices{a.Engine.Notices}
		err := a.Engine.RemoveOther("laptop")
		_, ok := w.Until(time.Minute, func() bool { return b.Engine.Membership().State == domain.Left })
		t.Logf("実際: 停止の間=%v、外した誤り=%v、1 分以内に気づいた=%v", held, err, ok)
		check(t, err == nil && ok, "外されたことに気づきません")
	}
}

// AC-0009-23-STALE（トークンを添えない選び方でも、見せた後に変わっていれば、見せ直させる）
func TestChooseComparesWithShown(t *testing.T) {
	w, a, c := joinWithDiff(t)
	c.Offline()
	w.Settle()
	hidden, _ := c.Pending("a")
	_ = c.Engine.MarkPendingShown(hidden.Seen())
	c.Online()
	w.Settle()
	unseen := c.ChooseLocal("a", L1) // 共有の中身を見せていない
	seen, _ := c.Pending("a")
	_ = c.Engine.MarkPendingShown(seen.Seen())
	a.Write(L1, "a-newer")
	w.Settle()
	changed := c.ChooseLocal("a", L1) // 見せた後に、共有の中身が変わった
	kept := a.Has(L1, "a-newer") && c.Has(L1, "local-of-c")
	seen, _ = c.Pending("a")
	_ = c.Engine.MarkPendingShown(seen.Seen())
	err := c.ChooseLocal("a", L1)
	t.Logf("実際: 共有の中身を見せていない=%v、見せた後に変わった=%v、見せ直した後=%v", unseen, changed, err)
	check(t, !hidden.SharedOK && errors.Is(unseen, application.ErrPendingStale) && errors.Is(changed, application.ErrPendingStale) && kept && err == nil, "見ていない中身を置き換えました")
}

// AC-0009-38-RESET-LOCATION（常駐が動いていない間に外して、また指定した置き場所も、選ばせる）
func TestResetLocationWhileStopped(t *testing.T) {
	w, a, c := twoPCs(t)
	c.Stopped = true
	_, err := c.List.UnsetLocation("a", L1)
	c.Write(L1, "edited")
	_ = c.SetLocation("a", L1)
	c.Stopped = false
	w.Step(time.Minute)
	t.Logf("実際: 誤り=%v、%s、C=%q、A=%q", err, pendingOf(t, c), mustRead(c, L1), mustRead(a, L1))
	check(t, err == nil && c.IsPending("a") && c.Has(L1, "edited") && a.Has(L1, "v1"), "選び待ちにならないか、変わりました")
}

// INV-0105（残すと決めた負けた中身は、送る前に置き場所を外しても失われない）
func TestLoserSentAfterLocationsRemoved(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	w.Settle()
	_ = b.SetLocation("a", L2)
	w.Settle()
	b.Stopped = true
	b.Write(L1, "older")
	w.Step(5 * time.Second)
	b.Write(L2, "newer")
	b.Stopped = false
	w.Settle()
	waiting := b.Engine.QueueLength()
	_, _ = b.List.UnsetLocation("a", L1)
	_, _ = b.List.UnsetLocation("a", L2)
	w.Settle()
	left := b.Engine.QueueLength()
	b.Online()
	w.Step(time.Minute)
	vs := versions(t, a, "a")
	t.Logf("実際: 送り待ち=%d、置き場所を外した後の送り待ち=%d、戻せる版=%+v、つないだ後の送り待ち=%d", waiting, left, vs, b.Engine.QueueLength())
	check(t, left == 1 && len(vs) == 1 && vs[0].Kind == domain.Overwritten && b.Engine.QueueLength() == 0, "残すと決めた中身が送られません")
}

// brokenUnsubscribe は、購読を消せない AWS です。
type brokenUnsubscribe struct {
	domain.Notices
	broken *bool
}

func (n brokenUnsubscribe) Unsubscribe(s string) error {
	if *n.broken {
		return errors.New("AccessDenied")
	}
	return n.Notices.Unsubscribe(s)
}

// INV-0122（片付けられなかったキューと購読の記録は、片付けられるまで残す）
func TestLeftRecordKeptUntilCleaned(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	w.Settle()
	b.Write(L1, "unsent")
	w.Settle()
	lerr := b.Engine.Leave(true)
	b.Online()
	broken := true
	a.Engine.Notices = brokenUnsubscribe{a.Engine.Notices, &broken}
	w.Settle()
	_ = a.Engine.FullReconcile()
	kept := countPrefix(w, "l/")
	broken = false
	_ = a.Engine.FullReconcile()
	after := countPrefix(w, "l/")
	t.Logf("実際: 参加をやめた誤り=%v、消せない間の記録=%d、消せた後の記録=%d", lerr, kept, after)
	check(t, lerr == nil && kept == 1 && after == 0, "片付ける前に記録を消したか、片付けた後に残りました")
}

// INV-0121（外された PC は、まだ気づいていなくても、ほかの PC を外したり、参加をやめたりしない）
func TestRemovedPCCannotRemoveOthers(t *testing.T) {
	w, a, b := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	b.Stopped = true
	_ = a.Engine.RemoveOther("laptop")
	err := b.Engine.RemoveOther("third")
	w.Step(time.Minute)
	t.Logf("実際: 外された PC からの操作=%v、third の状態=%s", err, c.Engine.Membership().State)
	check(t, errors.Is(err, domain.ErrRemoved) && c.Engine.Membership().State == domain.Joined, "外された PC が、ほかの PC を外しました")
}
