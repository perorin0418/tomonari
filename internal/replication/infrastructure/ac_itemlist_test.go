package infrastructure_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

func pair() (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	w := rinfra.NewWorld()
	return w, w.AddDevice("desk", "P1"), w.AddDevice("laptop", "P1")
}

// AC-0001-01-ADD
func TestAC_0001_01_ADD(t *testing.T) {
	w, a, b := pair()
	a.AddItem("claude-md")
	took, ok := w.Until(time.Minute, func() bool { return b.ItemState("claude-md") == "listed" })
	t.Logf("実際: PC B の一覧に現れるまで=%s（%v）", took, ok)
	if !ok {
		t.Fatal("1 分以内に現れません")
	}
}

// AC-0001-04-LOCATION
func TestAC_0001_04_Location(t *testing.T) {
	w, a, b := pair()
	a.AddItem("claude-md")
	w.Settle()
	a.Write("/home/u/.claude/CLAUDE.md", "body")
	_ = a.SetLocation("claude-md", "/home/u/.claude/CLAUDE.md")
	w.Settle()
	la, _, _ := a.List.List()
	lb, _, _ := b.List.List()
	inVault := false
	for _, o := range w.Cloud.Objects() {
		if plain, err := a.Engine.Cipher.Open(o.Data); err == nil && strings.Contains(string(plain), "/home/u/.claude/CLAUDE.md") {
			inVault = true
		}
	}
	t.Logf("実際: PC A の置き場所=%v、PC B の置き場所=%v、保管庫を復号してパスが見つかる=%v", la[0].Locations, lb[0].Locations, inVault)
	if len(la[0].Locations) != 1 || len(lb[0].Locations) != 0 || inVault {
		t.Fatal("置き場所が PC の中だけに保たれていません")
	}
}

// AC-0001-05-NO-LOCATION
func TestAC_0001_05_NoLocation(t *testing.T) {
	w, a, b := pair()
	a.Write(L1, "v1")
	a.AddItem("claude-md", L1)
	w.Settle()
	a.Write(L1, "v2")
	w.Settle()
	files, _ := b.FS.List("/home/u/.claude")
	lb, _, _ := b.List.List()
	t.Logf("実際: PC B に作られたファイル=%v、PC B の一覧=%+v", files, lb)
	if len(files) != 0 || len(lb) != 1 || lb[0].Name != "claude-md" || len(lb[0].Locations) != 0 {
		t.Fatal("置き場所の無い PC にファイルが作られました")
	}
}

// AC-0001-07-REMOVE
func TestAC_0001_07_Remove(t *testing.T) {
	w, a, b := twoPCs(t)
	if _, err := a.List.Remove("a"); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(time.Minute, func() bool {
		return b.ItemState("a") == "removed" && countPrefix(w, "f/") == 0 && countPrefix(w, "b/") == 0
	})
	t.Logf("実際: %s（%v）で、A のファイル=%v、B のファイル=%v、保管庫の版と消した印=%d、消す前の版=%d、B の一覧=%s",
		took, ok, a.Has(L1, "v1"), b.Has(L1, "v1"), countPrefix(w, "f/"), countPrefix(w, "b/"), b.ItemState("a"))
	if !ok || !a.Has(L1, "v1") || !b.Has(L1, "v1") {
		t.Fatal("外したときにファイルが残らないか、保管庫から消えません")
	}
}

// AC-0001-08-MERGE
func TestAC_0001_08_Merge(t *testing.T) {
	w, a, b := pair()
	a.Offline()
	b.Offline()
	a.AddItem("a")
	b.AddItem("b")
	w.Settle()
	a.Online()
	b.Online()
	took, ok := w.Until(time.Minute, func() bool {
		return a.ItemState("a") == "listed" && a.ItemState("b") == "listed" && b.ItemState("a") == "listed" && b.ItemState("b") == "listed"
	})
	conflicts := len(a.Engine.Conflicts()) + len(b.Engine.Conflicts())
	t.Logf("実際: 両方の一覧が a と b を持つまで=%s（%v）、ぶつかり=%d", took, ok, conflicts)
	if !ok || conflicts != 0 {
		t.Fatal("両方の変更が合わさりません")
	}
}

// AC-0001-09-ENTRY-CONFLICT
func TestAC_0001_09_EntryConflict(t *testing.T) {
	w, a, b := pair()
	a.AddItem("a")
	w.Settle()
	a.Offline()
	b.Offline()
	_, _ = a.List.Remove("a")
	_, _ = b.List.Remove("a")
	w.Settle()
	_, _ = b.List.Add("a")
	w.Settle()
	a.Online()
	w.Settle()
	b.Online()
	w.Settle()
	_, sa := a.Conflict("a", domain.ItemEntry)
	_, sb := b.Conflict("a", domain.ItemEntry)
	t.Logf("実際: 記載のぶつかり PC A=%v、PC B=%v", sa, sb)
	if !sa && !sb {
		t.Fatal("記載のぶつかりとして止まりません")
	}
}

// AC-0001-26-BOTH-RELIST
func TestAC_0001_26_BothRelist(t *testing.T) {
	w, a, b := pair()
	a.AddItem("a")
	w.Settle()
	_, _ = a.List.Remove("a")
	w.Settle()
	a.Offline()
	b.Offline()
	_, _ = a.List.Add("a")
	_, _ = b.List.Add("a")
	w.Settle()
	a.Online()
	b.Online()
	took, ok := w.Until(time.Minute, func() bool { return a.ItemState("a") == "listed" && b.ItemState("a") == "listed" })
	conflicts := len(a.Engine.Conflicts()) + len(b.Engine.Conflicts())
	t.Logf("実際: ぶつかり=%d、両方で使う状態になるまで=%s（%v）", conflicts, took, ok)
	if conflicts != 0 || !ok {
		t.Fatal("両方で足し直したときにぶつかるか、使う状態になりません")
	}
}

// AC-0001-28-ENTRY-BAD-VS-RELIST
func TestAC_0001_28_EntryBadVsRelist(t *testing.T) {
	w, a, b := pair()
	a.AddItem("a")
	w.Settle()
	_, _ = a.List.Remove("a")
	w.Settle()
	a.Offline()
	b.Offline()
	_, _ = a.List.Add("a")
	b.Write(rinfra.EntryPath("a"), "読めない中身")
	w.Settle()
	a.Online()
	w.Settle()
	b.Online()
	w.Settle()
	_, sa := a.Conflict("a", domain.ItemEntry)
	_, sb := b.Conflict("a", domain.ItemEntry)
	t.Logf("実際: 記載のぶつかり PC A=%v、PC B=%v", sa, sb)
	if !sa && !sb {
		t.Fatal("記載のぶつかりとして止まりません")
	}
}

// entryConflict は、PC A が外した印付き、PC B が形の誤った中身の、a の記載のぶつかりを作ります。
// PC B が先につながって形の誤った版を送り、後からつながった PC A で止まります。
func entryConflict(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device, domain.Conflict) {
	t.Helper()
	w, a, b := twoPCs(t)
	a.Offline()
	b.Offline()
	_, _ = a.List.Remove("a")
	b.Write(rinfra.EntryPath("a"), "tomonari-entry 1\nname zzz\nremoved false\n")
	w.Settle()
	b.Online()
	w.Settle()
	a.Online()
	w.Settle()
	c, ok := a.Conflict("a", domain.ItemEntry)
	if !ok {
		t.Fatalf("前提：記載のぶつかりで止まっていません")
	}
	return w, a, b, c
}

// AC-0001-27-ENTRY-CHOICES-ONLY
func TestAC_0001_27_EntryChoicesOnly(t *testing.T) {
	_, a, _, c := entryConflict(t)
	e1 := a.Engine.Resolve(domain.Resolution{ConflictID: c.ID, Choice: domain.ChooseMerged, Merged: []byte("x"), Seen: rinfra.SeenOf(c)})
	e2 := a.Engine.Resolve(domain.Resolution{ConflictID: c.ID, Choice: domain.ChooseDelete, Seen: rinfra.SeenOf(c)})
	t.Logf("実際: 手で合わせた中身→%v、消す→%v", e1, e2)
	if e1 == nil || e2 == nil || !strings.Contains(e1.Error(), "示した版のどれかだけ") || !strings.Contains(e2.Error(), "示した版のどれかだけ") {
		t.Fatal("受け付けられたか、選べるものが示されません")
	}
}

// AC-0001-25-ENTRY-CHOICES
func TestAC_0001_25_EntryChoices(t *testing.T) {
	w, a, b, c := entryConflict(t)
	bad, _ := rinfra.VersionAt(c, "vault") // PC B が送った版
	err := a.Engine.Resolve(domain.Resolution{ConflictID: c.ID, Choice: domain.ChooseVersion, VersionID: bad.ID, Seen: rinfra.SeenOf(c)})
	w.Settle()
	w.Settle()
	_, pa, _ := a.List.List()
	_, pb, _ := b.List.List()
	t.Logf("実際: 誤り=%v、A の記載が選んだ版=%v、B の記載が選んだ版=%v、A の状態の表示=%v、通知 A=%d・B=%d、保管庫の a の版=%d",
		err, a.Has(rinfra.EntryPath("a"), string(bad.Content)), b.Has(rinfra.EntryPath("a"), string(bad.Content)), pa, a.BadNotes.Count(), b.BadNotes.Count(), countPrefix(w, "f/"))
	if err != nil || !a.Has(rinfra.EntryPath("a"), string(bad.Content)) || !b.Has(rinfra.EntryPath("a"), string(bad.Content)) || len(pa) != 1 || len(pb) != 1 || a.BadNotes.Count() != 1 || b.BadNotes.Count() != 1 || countPrefix(w, "f/") != 1 {
		t.Fatal("選んだ形の誤った版が、形の誤りとして扱われません")
	}
}

// AC-0001-10-REMOVE-WINS
func TestAC_0001_10_RemoveWins(t *testing.T) {
	w, a, b := twoPCs(t)
	b.Offline()
	_, _ = a.List.Remove("a")
	w.Settle()
	b.Write(L1, "edited-on-b")
	w.Settle()
	b.Online()
	w.Settle()
	w.Settle()
	conflicts := len(a.Engine.Conflicts()) + len(b.Engine.Conflicts())
	t.Logf("実際: B の送り待ち=%d、保管庫の a の版=%d、B のファイル=%v、A のファイル=%v、ぶつかり=%d",
		b.Engine.QueueLength(), countPrefix(w, "f/"), b.Has(L1, "edited-on-b"), a.Has(L1, "v1"), conflicts)
	if b.Engine.QueueLength() != 0 || countPrefix(w, "f/") != 0 || !b.Has(L1, "edited-on-b") || !a.Has(L1, "v1") || conflicts != 0 {
		t.Fatal("外す方が優先されません")
	}
}

// AC-0001-11-BAD-ENTRY
func TestAC_0001_11_BadEntry(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(rinfra.EntryPath("a"), "tomonari-entry 1\nname other\nremoved false\n")
	w.Settle()
	w.Settle()
	_, pa, _ := a.List.List()
	_, pb, _ := b.List.List()
	t.Logf("実際: 通知 A=%d・B=%d、A の状態の表示=%+v、B の状態の表示=%+v", a.BadNotes.Count(), b.BadNotes.Count(), pa, pb)
	if a.BadNotes.Count() != 1 || b.BadNotes.Count() != 1 || len(pa) != 1 || pa[0].Item != "a" || !strings.Contains(pa[0].Reason, "記載の中の名前がファイル名と違う") || len(pb) != 1 || pb[0].Item != "a" || !strings.Contains(pb[0].Reason, "記載の中の名前がファイル名と違う") {
		t.Fatal("各 PC で 1 回だけ通知されません")
	}
}

// AC-0001-15-BAD-ENTRY-UNREADABLE
func TestAC_0001_15_BadEntryUnreadableRemote(t *testing.T) {
	w, a, b := twoPCs(t)
	a.WriteBytes(rinfra.EntryPath("a"), []byte{0xff, 0x00, 0x01})
	w.Settle()
	_, pb, _ := b.List.List()
	t.Logf("実際: 通知 B=%d、B の状態の表示=%+v", b.BadNotes.Count(), pb)
	if b.BadNotes.Count() != 1 || len(pb) != 1 || pb[0].Item != "a" || !strings.Contains(pb[0].Reason, "記載が読めない") {
		t.Fatal("記載が読めないことが示されません")
	}
}

// AC-0001-16-BAD-ENTRY-NAME
func TestAC_0001_16_BadEntryNameRemote(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(rinfra.EntryPath("a b"), "tomonari-entry 1\nname a b\nremoved false\n")
	w.Settle()
	_, pb, _ := b.List.List()
	t.Logf("実際: B に届いた=%v、B の一覧の a b=%q、通知 B=%d、B の状態の表示=%+v", !b.Missing(rinfra.EntryPath("a b")), b.ItemState("a b"), b.BadNotes.Count(), pb)
	if b.ItemState("a b") != "" || b.BadNotes.Count() != 1 || len(pb) != 1 || pb[0].FileName != "a b" {
		t.Fatal("名前の決まりに合わないことが示されません")
	}
}

// AC-0001-18-SUSPEND
func TestAC_0001_18_Suspend(t *testing.T) {
	w, a, b := twoPCs(t)
	before := w.Cloud.Objects()
	a.Write(rinfra.EntryPath("a"), "壊れた")
	w.Settle()
	a.Write(L1, "edited-while-invalid")
	w.Settle()
	after := w.Cloud.Objects()
	key := ""
	for k := range before {
		if strings.HasPrefix(k, "f/") {
			key = k
		}
	}
	t.Logf("実際: B のファイル=%q、保管庫の a の版が誤る前のまま=%v", mustRead(b, L1), before[key].Version == after[key].Version)
	if !b.Has(L1, "v1") || before[key].Version != after[key].Version {
		t.Fatal("形の誤った項目の設定ファイルが写されました")
	}
}

func mustRead(d *rinfra.Device, p string) string { s, _ := d.Read(p); return s }

// AC-0001-12-REPAIR
func TestAC_0001_12_Repair(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(rinfra.EntryPath("a"), "壊れた")
	w.Settle()
	if _, err := a.List.Add("a"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	a.Write(L1, "after-repair")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(L1, "after-repair") })
	t.Logf("実際: A の状態=%s、B の状態=%s、同期の再開（B に届くまで）=%s（%v）", a.ItemState("a"), b.ItemState("a"), took, ok)
	if a.ItemState("a") != "listed" || b.ItemState("a") != "listed" || !ok {
		t.Fatal("直しても同期が再開しません")
	}
}

// AC-0001-19-REMOVE-INVALID
func TestAC_0001_19_RemoveInvalidRemote(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Write(rinfra.EntryPath("a"), "壊れた")
	w.Settle()
	_, err := a.List.Remove("a")
	w.Settle()
	t.Logf("実際: 誤り=%v、A の状態=%s、B の状態=%s", err, a.ItemState("a"), b.ItemState("a"))
	if err != nil || a.ItemState("a") != "removed" || b.ItemState("a") != "removed" {
		t.Fatal("両方の PC で外したものとして示されません")
	}
}

// AC-0001-21-UNSET
func TestAC_0001_21_Unset(t *testing.T) {
	w, a, b := twoPCs(t)
	if _, err := a.List.UnsetLocation("a", L1); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Write(L1, "b-new")
	w.Settle()
	vault := vaultContent(w, b, "a")
	t.Logf("実際: A の元のファイル=%q、B=%q、保管庫=%q", mustRead(a, L1), mustRead(b, L1), vault)
	if !a.Has(L1, "v1") || !b.Has(L1, "b-new") || vault != "b-new" {
		t.Fatal("置き場所を外した PC のファイルが変わりました")
	}
}

// AC-0001-23-REMOVE-MARK
func TestAC_0001_23_RemoveMark(t *testing.T) {
	w, a, b := twoPCs(t)
	_, _ = a.List.Remove("a")
	entry, exists := a.Read(rinfra.EntryPath("a"))
	took, ok := w.Until(time.Minute, func() bool { return b.ItemState("a") == "removed" })
	t.Logf("実際: A の記載が残る=%v（%q）、B で外したものとして示されるまで=%s（%v）", exists, entry, took, ok)
	if !exists || !strings.Contains(entry, "removed true") || !ok {
		t.Fatal("外した印が付かないか、届きません")
	}
}

// vaultContent は、保管庫の項目 name の設定ファイルの版を復号した中身を返します。
func vaultContent(w *rinfra.World, d *rinfra.Device, name string) string {
	o, ok := w.Cloud.Objects()["f/"+d.Engine.Cipher.ObjectName("config", name)]
	if !ok {
		return ""
	}
	plain, err := d.Engine.Cipher.Open(o.Data)
	if err != nil {
		return ""
	}
	var env struct {
		C []byte `json:"c"`
	}
	_ = json.Unmarshal(plain, &env)
	return string(env.C)
}

// AC-0001-02-NAME-OK（名前が .tmp や . で終わる項目も、ほかの PC に届く）
func TestAC_0001_02_NameEdgesRemote(t *testing.T) {
	w, a, b := pair()
	names := []string{"foo.tmp", "a.", ".", "..", "_x", "con"}
	for _, n := range names {
		a.AddItem(n)
	}
	w.Settle()
	var got []string
	for _, n := range names {
		got = append(got, n+"="+b.ItemState(n))
	}
	t.Logf("実際: PC B の一覧=%v", got)
	for _, n := range names {
		if b.ItemState(n) != "listed" {
			t.Fatalf("%q が PC B の一覧に現れません", n)
		}
	}
}

// E2E-0012（1 つの記載・1 つの設定ファイルを読めなくても、ほかの項目は写し続ける）
func TestUnreadableKeepsOthers(t *testing.T) {
	for name, unreadable := range map[string]string{"記載": rinfra.EntryPath("a"), "設定ファイル": L1} {
		w, a, b := twoPCs(t)
		a.AddItem("z", "/home/u/z.txt")
		w.Settle()
		if err := b.SetLocation("z", "/home/u/z.txt"); err != nil {
			t.Fatal(err)
		}
		w.Settle()
		a.Write(unreadable, "changed")
		a.FS.FailRead = map[string]bool{unreadable: true}
		a.Write("/home/u/z.txt", "z1")
		var last error
		for i := 0; i < 40; i++ {
			w.Clock.Advance(500 * time.Millisecond)
			last = a.Engine.Tick(true)
			_ = b.Engine.Tick(true)
		}
		t.Logf("実際: PC A の%sを読めない → 見回りの誤り=%v、z が B に届いた=%v", name, last, b.Has("/home/u/z.txt", "z1"))
		if !b.Has("/home/u/z.txt", "z1") {
			t.Fatal("ほかの項目まで止まりました")
		}
	}
}

// INV-0122・AC-0006-17-QUEUE-MISSING（キューの作り直しが途中で切れても、同期は止めず、使わないキューと購読を残さずに、続きから購読する）
func TestRecreateQueueCut(t *testing.T) {
	for name, held := range map[string]bool{"同期中に無くなる": false, "停止中に無くなる": true} {
		w, a, b := twoPCs(t)
		b.Write(L2, "v1")
		if err := b.SetLocation("a", L2); err != nil {
			t.Fatal(err)
		}
		w.Settle()
		queues, subs := len(w.Cloud.QueueNames()), w.Cloud.SubscriptionCount()
		tries, broken := 0, true
		b.Trouble.NoticeErr = func(string) error {
			if tries++; broken {
				return errors.New("AccessDenied")
			}
			return nil
		}
		step := func(d time.Duration) {
			for end := w.Clock.Now().Add(d); w.Clock.Now().Before(end); w.Clock.Advance(500 * time.Millisecond) {
				_ = a.Engine.Tick(true)
				_ = b.Engine.Tick(true)
			}
		}
		if held {
			_ = b.Engine.RequestHold("試験の停止")
		}
		w.Cloud.DeleteQueueOutside(b.Engine.QueueRef())
		step(5 * time.Second)
		if held {
			_ = b.Engine.RequestRelease(b.Engine.Gate().Number)
		}
		b.Write(L1, "from-b")
		step(20 * time.Second)
		local, up := b.Has(L2, "from-b"), a.Has(L1, "from-b")
		a.Write(L1, "from-a")
		step(70 * time.Second)
		down, left, tried := b.Has(L1, "from-a"), len(w.Cloud.QueueNames()), tries
		broken = false
		step(15 * time.Second)
		a.Write(L1, "after")
		step(10 * time.Second)
		after := b.Has(L1, "after")
		t.Logf("実際: %s → 購読できない間：PC の中の写し=%v、送り=%v、1 分ごとの取り込み=%v、試し=%d 回、キュー=%d→%d。戻った後：キュー=%d、購読=%d→%d、知らせで届いた=%v",
			name, local, up, down, tried, queues, left, len(w.Cloud.QueueNames()), subs, w.Cloud.SubscriptionCount(), after)
		if !local || !up || !down || tried > 12 || left != queues || len(w.Cloud.QueueNames()) != queues || w.Cloud.SubscriptionCount() != subs || !after {
			t.Fatal("同期が止まったか、使わないキューか購読が残りました")
		}
	}
}

// E2E-0012（ぶつかりで止めているファイルが、更新時刻を変えずに読めなくなっても、ほかの項目は写し続ける）
func TestUnreadableStoppedKeepsOthers(t *testing.T) {
	w, a, b := twoPCs(t)
	a.AddItem("z", "/home/u/z.txt")
	w.Settle()
	if err := b.SetLocation("z", "/home/u/z.txt"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	b.Offline()
	b.Write(L1, "b2")
	a.Write(L1, "a2")
	w.Settle()
	b.Online()
	w.Settle()
	stopped := len(b.Engine.Conflicts())
	b.FS.FailRead = map[string]bool{L1: true}
	b.Write("/home/u/z.txt", "z1")
	for i := 0; i < 40; i++ {
		w.Clock.Advance(500 * time.Millisecond)
		_ = a.Engine.Tick(true)
		_ = b.Engine.Tick(true)
	}
	t.Logf("実際: ぶつかり=%d 件、z が A に届いた=%v", stopped, a.Has("/home/u/z.txt", "z1"))
	if stopped != 1 || !a.Has("/home/u/z.txt", "z1") {
		t.Fatal("ほかの項目まで止まりました")
	}
}

// E2E-0012・AC-0006-17-QUEUE-MISSING（読めない間に来た知らせを、読めるようになったときに失わない。読めない間も、全体の突き合わせを繰り返さない）
func TestUnreadableNoticeKept(t *testing.T) {
	w, a, b := twoPCs(t)
	b.FS.FailStat = map[string]bool{L1: true}
	_ = b.Engine.FullReconcile()
	a.Write(L1, "while-unreadable")
	step := func(n int) {
		for i := 0; i < n; i++ {
			w.Clock.Advance(500 * time.Millisecond)
			_ = a.Engine.Tick(true)
			_ = b.Engine.Tick(true)
		}
	}
	step(400)
	full := b.Engine.State().LastFull
	step(400)
	again := !b.Engine.State().LastFull.Equal(full)
	b.FS.FailStat = nil
	step(20)
	t.Logf("実際: 読めない間に突き合わせを繰り返した=%v、読めるようになって 10 秒後に届いた=%v", again, b.Has(L1, "while-unreadable"))
	if again || !b.Has(L1, "while-unreadable") {
		t.Fatal("変更が届かないか、突き合わせを繰り返しました")
	}
}
