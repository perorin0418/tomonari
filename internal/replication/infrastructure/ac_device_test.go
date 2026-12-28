package infrastructure_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-05-NOTICE-SETUP
func TestAC_0006_05_NoticeSetup(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.NewDevice("desk")
	err := a.Setup("P1")
	topics1, notes1 := w.Cloud.TopicCount, len(w.Cloud.Notifications)
	err2 := a.Setup("P1") // もう一度試みる
	t.Logf("実際: 誤り=%v/%v、トピック=%d→%d、知らせの設定=%v→%d 件", err, err2, topics1, w.Cloud.TopicCount, w.Cloud.Notifications, len(w.Cloud.Notifications))
	if err != nil || topics1 != 1 || notes1 != 1 || w.Cloud.TopicCount != 1 || len(w.Cloud.Notifications) != 1 {
		t.Fatal("トピックか知らせの設定ができないか、2 つ目ができました")
	}
}

// AC-0006-11-NOTICE-KEEP
func TestAC_0006_11_NoticeKeep(t *testing.T) {
	w := rinfra.NewWorld()
	w.Cloud.Notifications = []string{"other-app"}
	a := w.NewDevice("desk")
	err := a.Setup("P1")
	t.Logf("実際: 誤り=%v、知らせの設定=%v", err, w.Cloud.Notifications)
	if err != nil || len(w.Cloud.Notifications) != 2 || w.Cloud.Notifications[0] != "other-app" {
		t.Fatal("別の用途の知らせの設定が消えたか、tomonari の設定が足されません")
	}
}

// AC-0006-01-JOIN
func TestAC_0006_01_Join(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	a.Write(L1, "x")
	a.AddItem("a", L1)
	w.Settle()
	queues, subs := len(w.Cloud.QueueNames()), w.Cloud.SubscriptionCount()
	b := w.AddDevice("laptop", "P1")
	m := b.Engine.Membership()
	w.Settle()
	if err := b.SetLocation("a", L1); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	a.Write(L1, "y")
	_, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "y") })
	t.Logf("実際: キュー %d→%d、購読 %d→%d、PC B のキュー=%s、A の変更が B に届いた=%v", queues, len(w.Cloud.QueueNames()), subs, w.Cloud.SubscriptionCount(), m.QueueRef, ok)
	if len(w.Cloud.QueueNames()) != queues+1 || w.Cloud.SubscriptionCount() != subs+1 || !strings.Contains(m.QueueRef, m.DeviceID) || !ok {
		t.Fatal("PC B だけのキューと購読ができないか、知らせが届きません")
	}
}

// AC-0006-02-JOIN-UNVERIFIED
func TestAC_0006_02_JoinUnverified(t *testing.T) {
	w := rinfra.NewWorld()
	w.AddDevice("desk", "P1")
	queues, subs := len(w.Cloud.QueueNames()), w.Cloud.SubscriptionCount()
	b := w.NewDevice("laptop")
	err := b.Join()
	t.Logf("実際: 誤り=%v、キュー %d→%d、購読 %d→%d", err, queues, len(w.Cloud.QueueNames()), subs, w.Cloud.SubscriptionCount())
	if !errors.Is(err, domain.ErrNotVerified) || len(w.Cloud.QueueNames()) != queues || w.Cloud.SubscriptionCount() != subs {
		t.Fatal("合言葉を確かめずに加わりました")
	}
}

// AC-0006-06-AUTOSTART
func TestAC_0006_06_Autostart(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.NewDevice("desk")
	_ = a.Setup("P1")
	_ = a.Join()
	afterJoin := a.Autostart.Registered
	_ = a.Engine.Leave(false)
	t.Logf("実際: 加えた後の自動起動の登録=%v、やめた後=%v", afterJoin, a.Autostart.Registered)
	if !afterJoin || a.Autostart.Registered {
		t.Fatal("自動起動の登録が加わる・やめるに合いません")
	}
}

// AC-0006-03-LEAVE
func TestAC_0006_03_Leave(t *testing.T) {
	w, a, b := twoPCs(t)
	m := b.Engine.Membership()
	err := b.Engine.Leave(false)
	a.Write(L1, "after-leave")
	w.Settle()
	queueLeft := false
	for _, q := range w.Cloud.QueueNames() {
		if q == m.QueueRef {
			queueLeft = true
		}
	}
	t.Logf("実際: 誤り=%v、B のキューが残る=%v、購読=%d、B の a=%q", err, queueLeft, w.Cloud.SubscriptionCount(), mustRead(b, L1))
	if err != nil || queueLeft || w.Cloud.SubscriptionCount() != 1 || !b.Has(L1, "v1") {
		t.Fatal("やめた PC のキューか購読が残るか、置き場所のファイルが変わりました")
	}
}

// AC-0006-07-REMOVE-OTHER
func TestAC_0006_07_RemoveOther(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Stopped = true
	m := b.Engine.Membership()
	err := a.Engine.RemoveOther("laptop")
	devs, _ := a.Engine.Devices()
	var names []string
	for _, d := range devs {
		names = append(names, d.Name)
	}
	_ = w
	t.Logf("実際: 誤り=%v、B のキュー=%v、購読=%d、A の参加の一覧=%v", err, contains(w.Cloud.QueueNames(), m.QueueRef), w.Cloud.SubscriptionCount(), names)
	if err != nil || contains(w.Cloud.QueueNames(), m.QueueRef) || w.Cloud.SubscriptionCount() != 1 || len(names) != 1 || names[0] != "desk" {
		t.Fatal("別の PC から外せません")
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// AC-0006-08-REMOVED-RETURNS
func TestAC_0006_08_RemovedReturns(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(L2, "b1")
	a.AddItem("b", L2)
	w.Settle()
	_ = b.SetLocation("b", L2)
	w.Settle()
	b.Stopped = true
	_ = a.Engine.RemoveOther("laptop")
	b.Engine = restart(b)
	b.Stopped = false
	writes := w.Cloud.Writes
	b.Write(L1, "b-edit")
	w.Settle()
	m := b.Engine.Membership()
	noWrite := w.Cloud.Writes == writes
	err := b.Join()
	w.Settle()
	pending := b.IsPending("a") && !b.IsPending("b")
	a.Write(L2, "b-after-rejoin")
	_, ok := w.Until(time.Minute, func() bool { return b.Has(L2, "b-after-rejoin") })
	t.Logf("実際: 保管庫へ書かなかった=%v、状態=%s（外された=%v）、加え直しの誤り=%v、b の同期の再開=%v、a だけが選び待ち=%v", noWrite, m.State, m.RemovedBy, err, ok, pending)
	if !pending || !noWrite || m.State != domain.Left || !m.RemovedBy || err != nil || !ok {
		t.Fatal("外された PC が保管庫へ書いたか、加え直して再開しません")
	}
}

// AC-0006-09-LIST
func TestAC_0006_09_List(t *testing.T) {
	w, a, _ := twoPCs(t)
	_ = a.Engine.FullReconcile()
	devs, err := a.Engine.Devices()
	var rows []string
	for _, d := range devs {
		rows = append(rows, d.Name+"@"+d.LastFull.Format(time.RFC3339))
	}
	plain := w.VaultHasPlain("desk") || w.VaultHasPlain("laptop")
	t.Logf("実際: 誤り=%v、一覧=%v、保管庫に平文の名前=%v", err, rows, plain)
	if err != nil || len(devs) != 2 || devs[0].Name != "desk" || devs[1].Name != "laptop" || devs[0].LastFull.IsZero() || plain {
		t.Fatal("PC の一覧が違うか、名前が平文で見つかります")
	}
}

// AC-0006-10-LEAVE-QUEUE
func TestAC_0006_10_LeaveQueue(t *testing.T) {
	w := rinfra.NewWorld()
	b := w.AddDevice("laptop", "P1")
	b.Write(L1, "1")
	b.Write(L2, "2")
	b.AddItem("a", L1)
	b.AddItem("b2", L2)
	w.Settle()
	b.Offline()
	b.Write(L1, "1x")
	b.Write(L2, "2x")
	w.Settle()
	err := b.Engine.Leave(false)
	var pq application.ErrPendingQueue
	isPending := errors.As(err, &pq)
	t.Logf("実際: 誤り=%v、送り待ち=%d 件、参加の状態=%s", err, pq.Count, b.Engine.Membership().State)
	if !isPending || pq.Count != 2 || b.Engine.Membership().State != domain.Joined {
		t.Fatal("送り待ちが示されないか、参加がやめられました")
	}
}

// AC-0006-12-LEAVE-DISCARD
func TestAC_0006_12_LeaveDiscard(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	b.Write(L1, "1")
	b.Write(L2, "2")
	b.AddItem("a", L1)
	b.AddItem("b2", L2)
	w.Settle()
	m := b.Engine.Membership()
	b.Offline()
	b.Write(L1, "1x")
	b.Write(L2, "2x")
	w.Settle()
	err := b.Engine.Leave(true)
	queueAfterLeave := contains(w.Cloud.QueueNames(), m.QueueRef)
	b.Online()
	w.Settle()
	_ = a.Engine.FullReconcile()
	t.Logf("実際: 誤り=%v、送り待ち=%d、状態=%s、B のファイル=%q/%q、やめた直後のキュー=%v、A の突き合わせ後のキュー=%v",
		err, b.Engine.QueueLength(), b.Engine.Membership().State, mustRead(b, L1), mustRead(b, L2), queueAfterLeave, contains(w.Cloud.QueueNames(), m.QueueRef))
	if err != nil || b.Engine.QueueLength() != 0 || b.Engine.Membership().State != domain.Left || !b.Has(L1, "1x") || contains(w.Cloud.QueueNames(), m.QueueRef) {
		t.Fatal("送り待ちを捨ててやめられないか、キューが片付きません")
	}
}

// AC-0006-13-LEAVE-FLUSH
func TestAC_0006_13_LeaveFlush(t *testing.T) {
	w, a, b := twoPCs(t)
	m := b.Engine.Membership()
	b.Offline()
	b.Write(L1, "pending")
	w.Settle()
	b.Online()
	err := b.Engine.Leave(false)
	w.Settle()
	t.Logf("実際: 誤り=%v、送り待ちが保管庫に届いた（A が受け取った）=%v、B のキュー=%v", err, a.Has(L1, "pending"), contains(w.Cloud.QueueNames(), m.QueueRef))
	if err != nil || !a.Has(L1, "pending") || contains(w.Cloud.QueueNames(), m.QueueRef) {
		t.Fatal("送り待ちを送ってからやめません")
	}
}

// AC-0006-14-REMOVED-RUNNING
func TestAC_0006_14_RemovedRunning(t *testing.T) {
	w, a, b := twoPCs(t)
	_ = a.Engine.RemoveOther("laptop")
	writes := w.Cloud.Writes
	b.Write(L1, "b-edit")
	w.Settle()
	m := b.Engine.Membership()
	t.Logf("実際: 保管庫への書き込み %d→%d、状態=%s（外された=%v）", writes, w.Cloud.Writes, m.State, m.RemovedBy)
	if w.Cloud.Writes != writes || m.State != domain.Left || !m.RemovedBy {
		t.Fatal("外された PC が保管庫へ書きました")
	}
}

// AC-0006-15-NAME-DUP
func TestAC_0006_15_NameDup(t *testing.T) {
	w := rinfra.NewWorld()
	w.AddDevice("desk", "P1")
	b := w.NewDevice("desk")
	_ = b.Setup("P1")
	err := b.Join()
	t.Logf("実際: 誤り=%v", err)
	if !errors.Is(err, application.ErrNameTaken) {
		t.Fatal("同じ名前で加われました")
	}
}

// AC-0006-17-QUEUE-MISSING
func TestAC_0006_17_QueueMissing(t *testing.T) {
	w, a, b := twoPCs(t)
	m := b.Engine.Membership()
	w.Cloud.DeleteQueueOutside(m.QueueRef)
	a.Write(L1, "after-missing")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "after-missing") })
	m2 := b.Engine.Membership()
	t.Logf("実際: 外された扱い=%v、キューを作り直した=%v（%s）、新しい中身になるまで=%s（%v）", m2.RemovedBy, m2.QueueRef != m.QueueRef && contains(w.Cloud.QueueNames(), m2.QueueRef), m2.QueueRef, took, ok)
	if m2.RemovedBy || m2.QueueRef == m.QueueRef || !ok {
		t.Fatal("キューを作り直して取り込みません")
	}
}

// AC-0006-18-LEAVE-OFFLINE-REGISTRATION
func TestAC_0006_18_LeaveOfflineRegistration(t *testing.T) {
	w, _, b := twoPCs(t)
	b.Offline()
	_ = b.Engine.Leave(true)
	w.Settle()
	whileOffline := b.Autostart.Registered
	b.Online()
	w.Settle()
	t.Logf("実際: つながるまでの自動起動の登録=%v、つながった後=%v、やめた記録が書かれた=%v", whileOffline, b.Autostart.Registered, countPrefix(w, "l/") > 0)
	if !whileOffline || b.Autostart.Registered || countPrefix(w, "l/") == 0 {
		t.Fatal("自動起動の登録の消し方が違います")
	}
}

// AC-0006-19-REJOIN
func TestAC_0006_19_Rejoin(t *testing.T) {
	w, a, b := twoPCs(t)
	old := b.Engine.Membership()
	b.Offline()
	_ = b.Engine.Leave(true)
	b.Online()
	b.Stopped = true // やめたことの書き込みは、まだ PC の中に残っている
	err := b.Join()
	b.Stopped = false
	_ = a.Engine.FullReconcile()
	w.Settle()
	devs, _ := a.Engine.Devices()
	n := b.Engine.Membership()
	count := 0
	for _, d := range devs {
		if d.Name == "laptop" {
			count++
		}
	}
	t.Logf("実際: 誤り=%v、やめた記録=%d、古いキュー=%v、名前=%s、一覧の laptop=%d、新しいキューが残る=%v", err, countPrefix(w, "l/"), contains(w.Cloud.QueueNames(), old.QueueRef), n.Name, count, contains(w.Cloud.QueueNames(), n.QueueRef))
	if err != nil || countPrefix(w, "l/") != 0 || contains(w.Cloud.QueueNames(), old.QueueRef) || n.Name != "laptop" || count != 1 || !contains(w.Cloud.QueueNames(), n.QueueRef) {
		t.Fatal("加え直しの片付けが違います")
	}
}

// AC-0006-20-REJOIN-REMOVED
func TestAC_0006_20_RejoinRemoved(t *testing.T) {
	w, a, b := twoPCs(t)
	old := b.Engine.Membership()
	_ = a.Engine.RemoveOther("laptop")
	w.Settle()
	err := b.Join()
	_ = a.Engine.FullReconcile()
	w.Settle()
	n := b.Engine.Membership()
	t.Logf("実際: 誤り=%v、外された記録=%d、名前=%s、古いキュー=%v、新しいキューが残る=%v", err, countPrefix(w, "r/"), n.Name, contains(w.Cloud.QueueNames(), old.QueueRef), contains(w.Cloud.QueueNames(), n.QueueRef))
	if err != nil || countPrefix(w, "r/") != 0 || n.Name != "laptop" || contains(w.Cloud.QueueNames(), old.QueueRef) || !contains(w.Cloud.QueueNames(), n.QueueRef) {
		t.Fatal("外された PC の加え直しが違います")
	}
}

// AC-0006-21-REMOVE-ORDER
func TestAC_0006_21_RemoveOrder(t *testing.T) {
	w, a, b := twoPCs(t)
	m := b.Engine.Membership()
	start := len(w.Cloud.Ops)
	_ = a.Engine.RemoveOther("laptop")
	putAt, delAt := -1, -1
	for i, op := range w.Cloud.Ops[start:] {
		if strings.HasPrefix(op, "put:r/") && putAt < 0 {
			putAt = i
		}
		if op == "delete-queue:"+m.QueueRef && delAt < 0 {
			delAt = i
		}
	}
	w.Settle()
	m2 := b.Engine.Membership()
	t.Logf("実際: 外された記録を書いた順=%d、キューを消した順=%d、B の状態=%s、キューを作り直した=%v", putAt, delAt, m2.State, m2.QueueRef != m.QueueRef || contains(w.Cloud.QueueNames(), m.QueueRef))
	if putAt < 0 || delAt < 0 || putAt > delAt || m2.State != domain.Left || m2.QueueRef != m.QueueRef || contains(w.Cloud.QueueNames(), m.QueueRef) {
		t.Fatal("外された PC がキューを作り直しました")
	}
}

// AC-0006-22-LEFT-IDLE
func TestAC_0006_22_LeftIdle(t *testing.T) {
	w := rinfra.NewWorld()
	b := w.AddDevice("laptop", "P1")
	b.Write(L1, "1")
	b.AddItem("a", L1, L2)
	w.Settle()
	b.Offline()
	_ = b.Engine.Leave(true)
	b.Write(L1, "after-leave")
	w.Settle()
	t.Logf("実際: L2=%q、送り待ち=%d", mustRead(b, L2), b.Engine.QueueLength())
	if !b.Has(L2, "1") || b.Engine.QueueLength() != 0 {
		t.Fatal("やめた PC が写しました")
	}
}

// AC-0006-45-REJOIN-ABSENT
func TestAC_0006_45_RejoinAbsent(t *testing.T) {
	w, a, b := twoPCs(t)
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Remove(L1)
	w.Settle()
	if err := b.Join(); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: PC B の a=%q、保管庫の a=%q、選び待ち=%v、PC A の a=%q、消した印=%v", mustRead(b, L1), shared, b.IsPending("a"), mustRead(a, L1), tombstone(w, a, "a"))
	check(t, b.HasBytes(L1, []byte(shared)) && shared == "v1", "保管庫の今の版が置かれません")
	check(t, !b.IsPending("a") && a.Has(L1, "v1") && !tombstone(w, a, "a"), "選び待ちになったか、PC A か保管庫が変わりました")
}

// AC-0006-46-LEFT-NO-RESTORE
func TestAC_0006_46_LeftNoRestore(t *testing.T) {
	w, a, b := twoPCs(t)
	if err := b.Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	writes := w.Cloud.Writes
	b.Remove(L1)
	restored := false
	for i := 0; i < 120; i++ {
		w.Step(500 * time.Millisecond)
		restored = restored || !b.Missing(L1)
	}
	t.Logf("実際: 写し直した=%v、保管庫への書き込み=%d→%d、PC A の a=%q", restored, writes, w.Cloud.Writes, mustRead(a, L1))
	check(t, !restored && w.Cloud.Writes == writes && a.Has(L1, "v1"), "参加をやめた PC で写し直したか、保管庫に書きました")
}

// AC-0006-47-REMOVED-NO-RESTORE
func TestAC_0006_47_RemovedNoRestore(t *testing.T) {
	w, a, b := twoPCs(t)
	if err := a.Engine.RemoveOther("laptop"); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(time.Minute, func() bool { return b.Engine.Membership().RemovedBy }); !ok {
		t.Fatal("前提：PC B が外されたことを知りません")
	}
	w.Settle()
	writes := w.Cloud.Writes
	b.Remove(L1)
	restored := false
	for i := 0; i < 120; i++ {
		w.Step(500 * time.Millisecond)
		restored = restored || !b.Missing(L1)
	}
	h := b.Engine.Health()
	t.Logf("実際: 写し直した=%v、保管庫への書き込み=%d→%d、PC A の a=%q、状態の外された=%v", restored, writes, w.Cloud.Writes, mustRead(a, L1), h.Removed)
	check(t, !restored && w.Cloud.Writes == writes && a.Has(L1, "v1") && h.Removed, "外された PC で写し直したか、保管庫に書いたか、外されたと出ません")
}
