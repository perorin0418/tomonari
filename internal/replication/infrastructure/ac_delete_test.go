package infrastructure_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// 消す操作（FEAT-0017・INV-0151）の受入基準のうち、写しの口で確かめるもの。端末の受入基準は cmd/tomonari、画面の受入基準は
// internal/desktop で確かめます。

// noAnswer は、保管庫の返事が無いことを表す誤りです（本物の部品が、待つ長さを超えたときに返すもの）。
var noAnswer = fmt.Errorf("%w（%w）", domain.ErrOffline, domain.ErrNoAnswer)

// putsTo は、ops の from 番目から後の、接頭辞 prefix への書き込みの数です。
func putsTo(w *rinfra.World, from int, prefix string) int {
	n := 0
	for _, op := range w.Cloud.Ops[from:] {
		if strings.HasPrefix(op, "put:"+prefix) {
			n++
		}
	}
	return n
}

// keptContents は、戻せる版の中身を「種類=中身」の形で並べます。
func keptContents(t *testing.T, w *rinfra.World, d *rinfra.Device) string {
	t.Helper()
	var out []string
	for _, v := range versions(t, d, "a") {
		old, _, err := d.Engine.CompareVersion("a", v.ID)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(v.Kind)+"="+string(old.Content))
	}
	return strings.Join(out, ",")
}

// AC-0017-05-CONFIRM-TEXT（写しの口が作る文。端末と画面で同じになることは、それぞれの試験で確かめる）
func TestAC_0017_05_ConfirmText(t *testing.T) {
	_, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	t.Logf("実際: 答えの種類=%s、確かめの文=%q", p.Kind, p.Text)
	for _, want := range []string{"a の設定ファイル", "全 PC から消します", "30 日のあいだ戻せます", "項目は一覧に残り", "ファイルを作り直せばまた同期します"} {
		check(t, strings.Contains(p.Text, want), "確かめの文に「"+want+"」がありません")
	}
	check(t, p.Kind == application.DeleteAll && p.Token != "" && !strings.Contains(p.Text, "写す") && !strings.Contains(p.Text, "写し"), "答えの種類か版の識別が違うか、「写す」があります")
	check(t, a.Has(L1, "v1"), "確かめの口が置き場所を変えました")
}

// AC-0017-06-REFUSE-OFFLINE
func TestAC_0017_06_RefuseOffline(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Offline()
	writes := w.Cloud.Writes
	ans := a.Delete("a")
	t.Logf("実際: 答え=%s %q、保管庫へ書いた回数=%d、A の a=%q、B の a=%q", ans.Kind, ans.Text, w.Cloud.Writes-writes, mustRead(a, L1), mustRead(b, L1))
	check(t, ans.Kind == application.DeleteRefused && ans.Refused && strings.Contains(ans.Text, "ネットにつながっていないので消せません"), "ネットが切れているという理由で断っていません")
	check(t, w.Cloud.Writes == writes && a.Has(L1, "v1") && b.Has(L1, "v1"), "何かを変えました")
}

// AC-0017-07-REFUSE-STATES
func TestAC_0017_07_RefuseStates(t *testing.T) {
	cases := []struct {
		name, item, want string
		prep             func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device
	}{
		{"加わっていない", "a", "同期に加わっていません", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			c := w.NewDevice("third")
			if err := c.Setup("P1"); err != nil {
				t.Fatal(err)
			}
			return c
		}},
		{"ほかの PC から外された", "a", "ほかの PC から外されました", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			if err := b.Engine.RemoveOther("desk"); err != nil {
				t.Fatal(err)
			}
			w.Settle()
			return a
		}},
		{"鍵が確かめられていない", "a", "合言葉が確かめられていません", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			a.Engine.Cipher = nil
			return a
		}},
		{"入れ替え待ちの停止", "a", "新しい版に入れ替えています", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			if err := a.Engine.RequestHold("新しい版に入れ替えています"); err != nil {
				t.Fatal(err)
			}
			return a
		}},
		{"記載の形が誤っている", "a", "記載の形が誤っている", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			a.Write(rinfra.EntryPath("a"), "壊れた記載")
			w.Settle()
			return a
		}},
		{"保管庫の読み取りが応答しない", "a", "保管庫に届かない", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			a.Trouble.GetErr = func(key string) error {
				if strings.HasPrefix(key, "f/") {
					w.Clock.Advance(30 * time.Second)
					return noAnswer
				}
				return nil
			}
			return a
		}},
		{"一覧に無い名前", "z", "z は一覧にありません", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device { return a }},
		{"外した項目", "r", "r は一覧から外されています", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) *rinfra.Device {
			a.Write(L2, "r1")
			a.AddItem("r", L2)
			w.Settle()
			if _, err := a.List.Remove("r"); err != nil {
				t.Fatal(err)
			}
			w.Settle()
			return a
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, a, b := twoPCs(t)
			a.Tolerant = true
			d := c.prep(t, w, a, b)
			writes, before := w.Cloud.Writes, mustRead(d, L1)
			ans := d.Delete(c.item)
			t.Logf("実際: 答え=%s %q、保管庫へ書いた回数=%d、L1=%q→%q", ans.Kind, ans.Text, w.Cloud.Writes-writes, before, mustRead(d, L1))
			check(t, ans.Kind == application.DeleteRefused && ans.Refused && strings.Contains(ans.Text, c.want), "場面の理由で断っていません")
			check(t, w.Cloud.Writes == writes && mustRead(d, L1) == before, "何かを変えました")
		})
	}
}

// AC-0017-08-NOTHING
func TestAC_0017_08_Nothing(t *testing.T) {
	w, a, b := twoPCs(t)
	if ans := b.Delete("a"); ans.Kind != application.DeleteAll {
		t.Fatalf("前提：PC B で消せません：%s", ans.Text)
	}
	within(t, w, "PC A にも届く", func() bool { return a.Missing(L1) })
	w.Settle()
	from, backups := len(w.Cloud.Ops), countPrefix(w, "b/")
	ans := a.Delete("a")
	t.Logf("実際: 答え=%s %q、消した印の書き込み=%d、消す前の版 %d→%d", ans.Kind, ans.Text, putsTo(w, from, "f/"), backups, countPrefix(w, "b/"))
	check(t, ans.Kind == application.DeleteNothing && strings.Contains(ans.Text, "すでに消えているか"), "「消すファイルが無い」と答えません")
	check(t, putsTo(w, from, "f/") == 0 && countPrefix(w, "b/") == backups, "消した印か消す前の版が増えました")
}

// AC-0017-09-PENDING-ALL
func TestAC_0017_09_PendingAll(t *testing.T) {
	w, a, b := addDifferentLocation(t)
	if !a.IsPending("a") {
		t.Fatal("前提：選び待ちになっていません")
	}
	ans := a.Delete("a")
	within(t, w, "全 PC から消える", func() bool { return a.Missing(L1) && a.Missing(L2) && b.Missing(L1) })
	kept := keptContents(t, w, a)
	t.Logf("実際: 答え=%s %q、選び待ち=%v、戻せる版=%s", ans.Kind, ans.Text, a.IsPending("a"), kept)
	check(t, ans.Kind == application.DeleteAll && strings.Contains(ans.Text, "消しました"), "答えが「消した」ではありません")
	check(t, !a.IsPending("a") && strings.Contains(kept, "deleted=different") && strings.Contains(kept, "deleted=v1"), "選び待ちが終わらないか、両方の中身が消す前の版として戻せません")
}

// AC-0017-10-PENDING-THIS-PC
func TestAC_0017_10_PendingThisPC(t *testing.T) {
	w, a, b := twoPCs(t)
	if ans := b.Delete("a"); ans.Kind != application.DeleteAll {
		t.Fatalf("前提：PC B で消せません：%s", ans.Text)
	}
	within(t, w, "PC A にも届く", func() bool { return a.Missing(L1) })
	a.Write(L2, "x-content")
	_ = a.SetLocation("a", L2)
	w.Settle()
	if !a.IsPending("a") {
		t.Fatal("前提：選び待ちになっていません")
	}
	from, at := len(w.Cloud.Ops), w.Clock.Now()
	ans := a.Delete("a")
	vs := versions(t, a, "a")
	var x *application.BackupView
	for i := range vs {
		if old, _, _ := a.Engine.CompareVersion("a", vs[i].ID); string(old.Content) == "x-content" {
			x = &vs[i]
		}
	}
	t.Logf("実際: 答え=%s %q、選び待ち=%v、L2 に無い=%v、消した印の書き込み=%d、X の版=%+v", ans.Kind, ans.Text, a.IsPending("a"), a.Missing(L2), putsTo(w, from, "f/"), x)
	check(t, ans.Kind == application.DeleteThisPC && strings.Contains(ans.Text, "この PC から消しました（ほかの PC ではすでに消えています）"), "答えが「この PC だけ消した」ではありません")
	check(t, !a.IsPending("a") && a.Missing(L2) && putsTo(w, from, "f/") == 0, "選び待ちが終わらないか、L2 が残るか、消した印を置きました")
	check(t, x != nil && x.Kind == domain.BeforeDelete && !x.Expires.Before(at.Add(domain.Retention)), "X が、置いた時刻から 30 日戻せる消す前の版になっていません")
}

// AC-0017-11-LOCAL-NEWER
func TestAC_0017_11_LocalNewer(t *testing.T) {
	w, a, b := twoPCs(t)
	p := a.PreviewDelete("a")
	done := false
	a.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "f/") && !done {
			done = true
			w.Clock.Advance(2 * time.Second) // 保管庫の読み取りを 2 秒遅らせる
			a.Write(L1, "newer")             // その間に、ほかのプログラムが書き換える
		}
		return nil
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.GetErr = nil
	placedNow := tombstone(w, a, "a")
	within(t, w, "書き換えた中身が PC B に届く", func() bool { return b.Has(L1, "newer") })
	w.Settle()
	kept := keptContents(t, w, a)
	t.Logf("実際: 答え=%s %q、A の a=%q、消した印=%v、戻せる版=%s、通知 %s", ans.Kind, ans.Text, mustRead(a, L1), placedNow || tombstone(w, a, "a"), kept, notices(a, b))
	check(t, ans.Kind == application.DeleteLocalNewer && strings.Contains(ans.Text, "消さずに、書き換えた中身を全 PC に届けました"), "答えが「手元の書き換えの方が新しいので消さなかった」ではありません")
	check(t, a.Has(L1, "newer") && !placedNow && !tombstone(w, a, "a"), "消えたか、消した印が置かれました")
	check(t, strings.Contains(kept, "overwritten=v1"), "元の中身が上書きされた版として戻せません")
	check(t, a.Overwritten("a", domain.NoticeDeletionReverted) == 1 && a.OverwriteNotices() == 1, "PC A に「消したことが戻った」が 1 回頼まれていません")
}

// AC-0017-12-LOCAL-OLDER
func TestAC_0017_12_LocalOlder(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true
	a.Write(L1, "edited-while-stopped")
	w.Step(10 * time.Second)
	ans := a.Delete("a")
	within(t, w, "全 PC から消える", gone(a, b))
	kept := keptContents(t, w, a)
	t.Logf("実際: 答え=%s %q、戻せる版=%s", ans.Kind, ans.Text, kept)
	check(t, ans.Kind == application.DeleteAll, "消しません")
	check(t, strings.Contains(kept, "deleted=edited-while-stopped") && strings.Contains(kept, "deleted=v1"), "書き換えた中身と保管庫の中身が、どちらも消す前の版として戻せません")
}

// AC-0017-13-CHANGED-AFTER-CONFIRM
func TestAC_0017_13_ChangedAfterConfirm(t *testing.T) {
	w, a, b := twoPCs(t)
	p := b.PreviewDelete("a")
	w.Step(2 * time.Second)
	a.Write(L1, "a-edit")
	if _, ok := w.Until(time.Minute, func() bool { _, _, c := vaultOf(w, a, "a"); return c == "a-edit" }); !ok {
		t.Fatal("前提：PC A の書き換えが保管庫に届きません")
	}
	ans := b.DeleteFile("a", p.Token)
	within(t, w, "全 PC から消える", gone(a, b))
	w.Settle()
	kept := keptContents(t, w, b)
	t.Logf("実際: 答え=%s %q、戻せる版=%s、通知 %s", ans.Kind, ans.Text, kept, notices(a, b))
	check(t, ans.Kind == application.DeleteAll, "消しません")
	check(t, strings.Contains(kept, "overwritten=a-edit"), "PC A の書き換えた中身が上書きされた版として戻せません")
	check(t, a.OverwriteNotices() == 1 && b.OverwriteNotices() == 0, "PC A に通知が 1 回頼まれていません")
}

// AC-0017-14-UNCOPYABLE-KEPT
func TestAC_0017_14_UncopyableKept(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant = true
	a.Write(L1, "v1")
	a.AddItem("a", L1, L2)
	w.Settle()
	_ = b.SetLocation("a", L1)
	within(t, w, "前提：そろう", func() bool { return b.Has(L1, "v1") && a.Has(L2, "v1") })
	a.FS.FailStat = map[string]bool{L2: true}
	w.Settle()
	ans := a.Delete("a")
	from := len(w.Cloud.Ops)
	l1Gone := a.Missing(L1)
	w.Settle()
	delete(a.FS.FailStat, L2)
	keptWhileBlocked := a.Has(L2, "v1")
	took, ok := w.Until(restoreIn, func() bool { return a.Missing(L2) })
	t.Logf("実際: 答え=%s %q、答えた時点で L1 に無い=%v、読めない間 L2 が残った=%v、読めるようになってから消えるまで=%s（%v）、その後の保管庫への送り=%d", ans.Kind, ans.Text, l1Gone, keptWhileBlocked, took, ok, putsTo(w, from, "f/"))
	check(t, ans.Kind == application.DeleteAll && strings.Contains(ans.Text, "同期できない場所（"+L2+"）のファイルは、同期できるようになったときに消えます"), "答えに同期できない場所のことがありません")
	check(t, l1Gone && keptWhileBlocked && ok && putsTo(w, from, "f/") == 0, "L1 が消えないか、L2 が読めない間に変わったか、読めるようになって 10 秒以内に消えないか、保管庫に版を送りました")
}

// twoPlaces は、PC A が a を L1・L2 で、PC B が L1 で同期している試験の場です。
func twoPlaces(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant = true
	a.Write(L1, "v1")
	a.AddItem("a", L1, L2)
	w.Settle()
	_ = b.SetLocation("a", L1)
	within(t, w, "前提：そろう", func() bool { return b.Has(L1, "v1") && a.Has(L2, "v1") })
	return w, a, b
}

// AC-0017-14-UNCOPYABLE-KEPT（補助：消した印を置いた後、置き場所を消す直前に読めなくなった置き場所も、変えずに残す）
func TestAC_0017_14_BlockedJustBefore(t *testing.T) {
	w, a, _ := twoPlaces(t)
	p := a.PreviewDelete("a")
	a.Trouble.AfterPut = func(key string) {
		if strings.HasPrefix(key, "f/") {
			a.FS.FailStat = map[string]bool{L2: true} // 消す直前に読めなくなる
		}
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.AfterPut = nil
	delete(a.FS.FailStat, L2)
	kept := a.Has(L2, "v1")
	took, ok := w.Until(restoreIn, func() bool { return a.Missing(L2) })
	t.Logf("実際: 答え=%s %q、L1 に無い=%v、読めない間 L2 が残った=%v、読めるようになってから消えるまで=%s（%v）", ans.Kind, ans.Text, a.Missing(L1), kept, took, ok)
	check(t, ans.Kind == application.DeleteAll && strings.Contains(ans.Text, "同期できない場所（"+L2+"）"), "答えに同期できない場所のことがありません")
	check(t, kept && ok, "消す直前に読めなくなった L2 を消したか、読めるようになって 10 秒以内に消えません")
}

// AC-0017-14-UNCOPYABLE-KEPT（補助：書けない置き場所も、写せない置き場所として変えずに残し、書けるようになったら消す）
func TestAC_0017_14_UnwritableKept(t *testing.T) {
	w, a, b := twoPlaces(t)
	a.FS.FailWrite = map[string]bool{L2: true}
	b.Write(L1, "v2") // L2 には書けない
	within(t, w, "前提：L1 は書き換わる", func() bool { return a.Has(L1, "v2") && a.Has(L2, "v1") })
	ans := a.Delete("a")
	keptWhileBlocked := a.Has(L2, "v1")
	delete(a.FS.FailWrite, L2)
	took, ok := w.Until(restoreIn, func() bool { return a.Missing(L2) })
	t.Logf("実際: 答え=%s %q、書けない間 L2 が残った=%v、書けるようになってから消えるまで=%s（%v）", ans.Kind, ans.Text, keptWhileBlocked, took, ok)
	check(t, ans.Kind == application.DeleteAll && strings.Contains(ans.Text, "同期できない場所（"+L2+"）"), "答えに同期できない場所のことがありません")
	check(t, keptWhileBlocked && ok, "書けない L2 を変えたか、書けるようになって 10 秒以内に消えません")
}

// AC-0017-15-UNPLACED（補助：置き場所を指定したばかりで、まだ保管庫と比べていない（untracked の）項目を消すと、syncing になる）
func TestAC_0017_15_UntrackedBecomesSyncing(t *testing.T) {
	w, a, b := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	c.Stopped = true // 常駐が止まっていて、指定した置き場所をまだ比べていない
	_ = c.SetLocation("a", L1)
	before := c.Engine.State().Replicas["config-file|a"]
	ans := c.Delete("a")
	after := c.Engine.State().Replicas["config-file|a"]
	within(t, w, "PC A・PC B から消える", gone(a, b))
	t.Logf("実際: 答え=%s、状態=%v→%s", ans.Kind, before != nil && before.State == domain.Untracked, after.State)
	check(t, ans.Kind == application.DeleteAll && after.State == domain.Syncing, "消した後に syncing になっていません")
}

// AC-0017-15-UNPLACED
func TestAC_0017_15_Unplaced(t *testing.T) {
	w, a, b := twoPCs(t)
	c := w.AddDevice("third", "P1")
	w.Settle()
	ans := c.Delete("a")
	within(t, w, "PC A・PC B から消える", gone(a, b))
	kept := keptContents(t, w, a)
	t.Logf("実際: 答え=%s %q、戻せる版=%s", ans.Kind, ans.Text, kept)
	check(t, ans.Kind == application.DeleteAll && kept == "deleted=v1", "消さないか、消す前の版が残りません")
}

// AC-0017-16-RECREATE
func TestAC_0017_16_Recreate(t *testing.T) {
	w, a, b := twoPCs(t)
	if ans := a.Delete("a"); ans.Kind != application.DeleteAll {
		t.Fatalf("前提：消せません：%s", ans.Text)
	}
	if _, ok := a.Engine.Vault.(rinfra.MemoryVault); !ok {
		t.Fatalf("消す操作の後に、保管庫の部品が元に戻っていません（%T）", a.Engine.Vault)
	}
	within(t, w, "前提：全 PC から消える", gone(a, b))
	w.Step(time.Minute)
	listed := a.ItemState("a") == "listed" && b.ItemState("a") == "listed"
	a.Write(L1, "recreated")
	within(t, w, "PC B にも同じ中身ができる", func() bool { return b.Has(L1, "recreated") })
	t.Logf("実際: 消した後も一覧に残っている=%v", listed)
	check(t, listed, "項目が一覧に残っていません")
}

// AC-0017-17-VAULT-FAIL
func TestAC_0017_17_VaultFail(t *testing.T) {
	w, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	conflicts := 0
	a.Trouble.PutErr = func(key string) error {
		if strings.HasPrefix(key, "f/") {
			conflicts++
			return domain.ErrPrecondition // ほかの PC の書き込みとぶつかる
		}
		return nil
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.PutErr = nil
	t.Logf("実際: 答え=%s %q、ぶつかった回数=%d、A の a=%q、消す前の版=%d", ans.Kind, ans.Text, conflicts, mustRead(a, L1), countPrefix(w, "b/"))
	check(t, ans.Kind == application.DeleteRefused && conflicts == 4, "4 回ぶつかったときに断っていません")
	check(t, a.Has(L1, "v1") && countPrefix(w, "b/") == 0 && !tombstone(w, a, "a"), "置き場所が変わったか、先に置いた消す前の版が残りました")
}

// AC-0017-18-TIMEOUT
func TestAC_0017_18_Timeout(t *testing.T) {
	w, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	start := w.Clock.Now()
	a.Trouble.Hang = func(key string) bool { return strings.HasPrefix(key, "f/") } // a の版の返事が返らない（1 回の待ちは、付けた期限まで）
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.Hang = nil
	took := w.Clock.Now().Sub(start)
	t.Logf("実際: 答え=%s %q、かかった時間=%s、A の a=%q、消した印=%v、消す前の版=%d", ans.Kind, ans.Text, took, mustRead(a, L1), tombstone(w, a, "a"), countPrefix(w, "b/"))
	check(t, ans.Kind == application.DeleteRefused && strings.Contains(ans.Text, "保管庫に届かない"), "「保管庫に届かない」という理由で断っていません")
	check(t, took >= 59*time.Second && took <= 61*time.Second, "60 秒を少し超えたくらいで断っていません（1 回の待ちが、残りの時間より長い）")
	check(t, a.Has(L1, "v1") && !tombstone(w, a, "a") && countPrefix(w, "b/") == 0, "置き場所か保管庫が変わりました")
}

// AC-0017-19-WAITING（補助：消す口が保管庫の返事を待つ間は、状態のロックを持たない。常駐の見回りは止まらない）
func TestAC_0017_19_UnlockedWhileWaiting(t *testing.T) {
	_, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	free := map[string]bool{}
	a.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "f/") {
			free["読む間"] = lockFree(a)
		}
		return nil
	}
	a.Trouble.PutErr = func(key string) error {
		if strings.HasPrefix(key, "b/") || strings.HasPrefix(key, "f/") {
			free["置く間 "+key[:2]] = lockFree(a)
		}
		return nil
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.GetErr, a.Trouble.PutErr = nil, nil
	t.Logf("実際: 答え=%s、ロックを取れたか=%v", ans.Kind, free)
	check(t, ans.Kind == application.DeleteAll && len(free) == 3, "消せないか、読む・置くの場面を通りませんでした")
	for k, ok := range free {
		check(t, ok, k+"に、状態のロックを持ったままでした")
	}
}

// lockFree は、別の流れから状態のロックを 1 秒以内に取れるかを返します（取れなければ、待ちを放して false）。
func lockFree(d *rinfra.Device) bool {
	got := make(chan struct{})
	go func() { _ = d.Engine.QueueLength(); close(got) }()
	select {
	case <-got:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// AC-0017-23-PENDING-UNSHARED
func TestAC_0017_23_PendingUnshared(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	c := w.AddDevice("third", "P1")
	a.AddItem("a")
	w.Settle()
	if _, err := c.List.Remove("a"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	c.Write(L1, "x-content")
	_ = c.SetLocation("a", L1)
	if _, err := c.List.Add("a"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	found, _, _ := vaultOf(w, c, "a")
	if !c.IsPending("a") || found {
		t.Fatalf("前提：選び待ち=%v、保管庫の版=%v", c.IsPending("a"), found)
	}
	at := w.Clock.Now()
	ans := c.Delete("a")
	found, _, _ = vaultOf(w, c, "a")
	vs := versions(t, c, "a")
	t.Logf("実際: 答え=%s %q、選び待ち=%v、C の a に無い=%v、保管庫の版=%v、戻せる版=%s", ans.Kind, ans.Text, c.IsPending("a"), c.Missing(L1), found, keptContents(t, w, c))
	check(t, ans.Kind == application.DeleteThisPC && strings.Contains(ans.Text, "まだ共有されていないので、この PC からだけ消しました"), "答えが違います")
	check(t, !c.IsPending("a") && c.Missing(L1) && !found, "選び待ちが終わらないか、C の a が残るか、保管庫に消した印を置きました")
	check(t, len(vs) == 1 && keptContents(t, w, c) == "deleted=x-content" && !vs[0].Expires.Before(at.Add(domain.Retention)), "X が、置いた時刻から 30 日戻せません")
}

// AC-0017-25-SAME-SECOND
func TestAC_0017_25_SameSecond(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true // まだ送っていない書き換え
	if ns := w.Clock.Now().Nanosecond(); ns != 0 {
		w.Clock.Advance(time.Second - time.Duration(ns))
	}
	w.Clock.Advance(100 * time.Millisecond)
	a.Write(L1, "same-second")
	w.Clock.Advance(300 * time.Millisecond) // 同じ秒のうちに、消す口が呼ばれる
	ans := a.Delete("a")
	a.Stopped = false
	within(t, w, "全 PC から消える", gone(a, b))
	kept := keptContents(t, w, a)
	t.Logf("実際: 答え=%s %q、戻せる版=%s、通知 %s", ans.Kind, ans.Text, kept, notices(a, b))
	check(t, ans.Kind == application.DeleteAll && strings.Contains(kept, "deleted=same-second"), "消さないか、書き換えた中身が消す前の版として戻せません")
	check(t, a.Overwritten("a", domain.NoticeDeletionReverted) == 0, "「消したことが戻った」が頼まれました")
}

// AC-0017-26-OVER-LIMIT
func TestAC_0017_26_OverLimit(t *testing.T) {
	w, a, b := twoPCs(t)
	p := a.PreviewDelete("a")
	placed := false
	start := w.Clock.Now()
	a.Trouble.PutErr = func(key string) error {
		switch {
		case placed:
			w.Clock.Advance(10 * time.Second)
		case strings.HasPrefix(key, "b/"):
			w.Clock.Advance(27 * time.Second)
		case strings.HasPrefix(key, "f/"):
			w.Clock.Advance(28 * time.Second)
		}
		return nil
	}
	a.Trouble.AfterPut = func(key string) { placed = placed || strings.HasPrefix(key, "f/") }
	a.Trouble.GetErr = func(string) error {
		if placed {
			w.Clock.Advance(10 * time.Second)
		}
		return nil
	}
	ans := a.DeleteFile("a", p.Token)
	took := w.Clock.Now().Sub(start)
	a.Trouble.PutErr, a.Trouble.AfterPut, a.Trouble.GetErr = nil, nil, nil
	t.Logf("実際: 答え=%s %q、かかった時間=%s、A に無い=%v", ans.Kind, ans.Text, took, a.Missing(L1))
	check(t, ans.Kind == application.DeleteAll && took > time.Minute && a.Missing(L1), "60 秒を超えたときに断ったか、A の a が残りました")
	within(t, w, "PC B からも無くなる", func() bool { return b.Missing(L1) })
}

// AC-0017-27-WRITTEN-DURING
func TestAC_0017_27_WrittenDuring(t *testing.T) {
	w, a, b := twoPCs(t)
	p := a.PreviewDelete("a")
	done := false
	a.Trouble.AfterPut = func(key string) {
		if strings.HasPrefix(key, "f/") && !done {
			done = true
			w.Clock.Advance(2 * time.Second)
			a.Write(L1, "written-during")
		}
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.AfterPut = nil
	kept := a.Has(L1, "written-during")
	within(t, w, "新しい中身が PC B に届く", func() bool { return b.Has(L1, "written-during") })
	w.Settle()
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: 答え=%s %q、L1 が残った=%v、保管庫の a=%q、通知 %s", ans.Kind, ans.Text, kept, shared, notices(a, b))
	check(t, ans.Kind == application.DeleteAll && strings.Contains(ans.Text, L1+" は消す間に書き換えられたので残し、その中身を全 PC に届けます"), "答えの文が違います")
	check(t, kept && shared == "written-during", "L1 が消されたか、保管庫がその中身になりません")
	check(t, a.Overwritten("a", domain.NoticeDeletionReverted) == 1 && a.OverwriteNotices() == 1, "PC A に「消したことが戻った」が 1 回頼まれていません")
}

// AC-0017-28-MOUNT-GONE
func TestAC_0017_28_MountGone(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant = true
	a.FS.Mount(pool, poolType)
	a.Write(M, first)
	a.AddItem("a", M, L2)
	w.Settle()
	_ = b.SetLocation("a", M)
	within(t, w, "前提：そろう", func() bool { return b.Has(M, first) && a.Has(L2, first) })
	a.FS.Unmount(pool)
	a.Write(M, "other-program") // マウント先の下の、別の a
	w.Settle()
	ans := a.Delete("a")
	from := len(w.Cloud.Ops)
	l2Gone, under := a.Missing(L2), mustRead(a, M)
	w.Settle()
	a.FS.Mount(pool, poolType)
	took, ok := w.Until(restoreIn, func() bool { return a.Missing(M) })
	a.FS.Unmount(pool)
	underAfter := mustRead(a, M)
	t.Logf("実際: 答え=%s %q、答えた時点で L2 に無い=%v、マウント先の下の a=%q→%q、マウントし直してから消えるまで=%s（%v）、その後の保管庫への送り=%d", ans.Kind, ans.Text, l2Gone, under, underAfter, took, ok, putsTo(w, from, "f/"))
	check(t, ans.Kind == application.DeleteAll && l2Gone && under == "other-program" && underAfter == "other-program", "L2 が消えないか、マウント先の下の a を消しました")
	check(t, ok && putsTo(w, from, "f/") == 0, "マウントし直して 10 秒以内に消えないか、保管庫に版を送りました")
}

// mustDelete は、d で項目 a を消す操作をし、「消した」と答えることを確かめます（ほかの受入基準のはじめの状態を作る）。
func mustDelete(t *testing.T, d *rinfra.Device) {
	t.Helper()
	if ans := d.Delete("a"); ans.Kind != application.DeleteAll {
		t.Fatalf("前提：%s で a を消せません：%s %s", d.Name, ans.Kind, ans.Text)
	}
}

// AC-0017-07-REFUSE-STATES（補助：消す口が保管庫を読む間に、入れ替え待ちの停止に入ったら、何も置かずに断る）
func TestAC_0017_07_HeldWhileReading(t *testing.T) {
	w, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	from := len(w.Cloud.Ops)
	a.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "f/") && a.Engine.Gate().Held == false {
			_ = a.Engine.RequestHold("新しい版に入れ替えています") // (2) と (5) の間に停止に入る
		}
		return nil
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.GetErr = nil
	t.Logf("実際: 答え=%s %q、消す前の版の書き込み=%d、消した印の書き込み=%d、A=%q", ans.Kind, ans.Text, putsTo(w, from, "b/"), putsTo(w, from, "f/"), mustRead(a, L1))
	check(t, ans.Kind == application.DeleteRefused && ans.Refused && strings.Contains(ans.Text, "新しい版に入れ替えています"), "停止の理由で断っていません")
	check(t, putsTo(w, from, "b/") == 0 && putsTo(w, from, "f/") == 0 && a.Has(L1, "v1"), "停止したのに何かを置いたか、置き場所が変わりました")
}

// AC-0017-07-REFUSE-STATES（補助：消す前の版を置いた後、消した印を置く前に停止に入ったら、置いた版を片付けて断る）
func TestAC_0017_07_HeldBeforeTombstone(t *testing.T) {
	w, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	a.Trouble.AfterPut = func(key string) {
		if strings.HasPrefix(key, "b/") && !a.Engine.Gate().Held {
			_ = a.Engine.RequestHold("新しい版に入れ替えています")
		}
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.AfterPut = nil
	t.Logf("実際: 答え=%s %q、消す前の版=%d、消した印=%v、A=%q", ans.Kind, ans.Text, countPrefix(w, "b/"), tombstone(w, a, "a"), mustRead(a, L1))
	check(t, ans.Kind == application.DeleteRefused && strings.Contains(ans.Text, "新しい版に入れ替えています"), "停止の理由で断っていません")
	check(t, countPrefix(w, "b/") == 0 && !tombstone(w, a, "a") && a.Has(L1, "v1"), "置いた消す前の版が残ったか、消した印を置いたか、置き場所が変わりました")
}

// AC-0017-17-VAULT-FAIL（補助：消した印の返事が切れ、読み直しもできないときは、置けたか分からないので片付けずに断る。
// 読み直して置けていなかったと分かったときだけ片付ける）
func TestAC_0017_17_TombstoneUnsure(t *testing.T) {
	for _, reread := range []bool{false, true} {
		t.Run(fmt.Sprintf("読み直せる=%v", reread), func(t *testing.T) {
			w, a, _ := twoPCs(t)
			p := a.PreviewDelete("a")
			cut := false
			a.Trouble.PutErr = func(key string) error {
				if strings.HasPrefix(key, "f/") {
					cut = true
					return noAnswer // 消した印は置けていない
				}
				return nil
			}
			a.Trouble.GetErr = func(key string) error {
				if cut && !reread && strings.HasPrefix(key, "f/") {
					return noAnswer
				}
				return nil
			}
			ans := a.DeleteFile("a", p.Token)
			a.Trouble.PutErr, a.Trouble.GetErr = nil, nil
			t.Logf("実際: 答え=%s %q、消す前の版=%d、A=%q", ans.Kind, ans.Text, countPrefix(w, "b/"), mustRead(a, L1))
			check(t, ans.Kind == application.DeleteRefused && a.Has(L1, "v1") && !tombstone(w, a, "a"), "断らないか、置き場所が変わりました")
			if reread {
				check(t, countPrefix(w, "b/") == 0, "置けていなかったと分かったのに、消す前の版を片付けていません")
			} else {
				check(t, countPrefix(w, "b/") == 1 && strings.Contains(ans.Text, "消せたか確かめられませんでした。全 PC から消えている場合があります（消す前の中身は 30 日戻せます）") && strings.Contains(ans.Text, "tomonari status か項目の一覧で確かめてください"), "置けたか分からないのに片付けたか、答えの文が違います")
				check(t, len(a.Engine.State().Deleting) == 1, "置けたか分からないのに、消す操作の途中の覚えを捨てました")
				w.Step(2 * time.Minute) // 消す操作がもう置けない長さがたつ
				check(t, len(a.Engine.State().Deleting) == 0 && !tombstone(w, a, "a") && a.Has(L1, "v1"), "置けていなかったと常駐が分かった後も、覚えが残ったか、置き場所が変わりました")
			}
		})
	}
}

// AC-0017-10-PENDING-THIS-PC（補助：この PC だけ消すとき、消す前の版を置く間にそろった版が変わったら、片付けて判定し直す）
func TestAC_0017_10_ThisPCChangedWhilePlacing(t *testing.T) {
	w, a, b := twoPCs(t)
	mustDelete(t, b)
	within(t, w, "PC A にも届く", func() bool { return a.Missing(L1) })
	a.Write(L2, "x-content")
	_ = a.SetLocation("a", L2)
	w.Settle()
	if !a.IsPending("a") {
		t.Fatal("前提：選び待ちになっていません")
	}
	const l3 = "/home/u/other/CLAUDE.md"
	puts := 0
	a.Trouble.PutErr = func(key string) error {
		if strings.HasPrefix(key, "b/") {
			if puts++; puts == 1 {
				_ = a.SetLocation("a", l3) // 置く間に、置き場所の指定が変わる
			}
		}
		return nil
	}
	ans := a.DeleteFile("a", "")
	a.Trouble.PutErr = nil
	t.Logf("実際: 答え=%s %q、消す前の版を置いた回数=%d、保管庫の消す前の版=%d", ans.Kind, ans.Text, puts, countPrefix(w, "b/")-1)
	check(t, ans.Kind == application.DeleteThisPC && puts == 2 && a.Missing(L2), "判定し直して消していません")
	check(t, strings.Count(keptContents(t, w, a), "x-content") == 1 && countPrefix(w, "b/") == 2, "同じ中身の消す前の版が重なって残りました")
}

// AC-0017-27-WRITTEN-DURING（補助：判定した後に指定した置き場所は、消す操作で消さない）
func TestAC_0017_27_PlaceAddedDuring(t *testing.T) {
	w, a, _ := twoPCs(t)
	p := a.PreviewDelete("a")
	a.Trouble.AfterPut = func(key string) {
		if strings.HasPrefix(key, "f/") {
			a.Write(L2, "v1") // 判定した後に、同じ中身のファイルのある置き場所を指定する
			_ = a.SetLocation("a", L2)
		}
	}
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.AfterPut = nil
	t.Logf("実際: 答え=%s、L1 に無い=%v、L2=%q", ans.Kind, a.Missing(L1), mustRead(a, L2))
	check(t, ans.Kind == application.DeleteAll && a.Missing(L1) && a.Has(L2, "v1"), "判定した後に指定した置き場所を消したか、L1 が残りました")
	_ = w
}

// AC-0017-26-OVER-LIMIT（補助：消した印を置けた後に状態のロックを取れなくても、「消した」と答え、置き場所は常駐が消す）
func TestAC_0017_26_LockLostAfterTombstone(t *testing.T) {
	w, a, b := twoPCs(t)
	p := a.PreviewDelete("a")
	locked := false
	a.Engine.Lock = func() (func(), error) {
		if locked {
			return nil, fmt.Errorf("状態のロックを取れません")
		}
		return func() {}, nil
	}
	a.Trouble.AfterPut = func(key string) { locked = locked || strings.HasPrefix(key, "f/") }
	ans := a.DeleteFile("a", p.Token)
	a.Trouble.AfterPut, locked = nil, false
	within(t, w, "常駐が両方から消す", gone(a, b))
	t.Logf("実際: 答え=%s %q", ans.Kind, ans.Text)
	check(t, ans.Kind == application.DeleteAll && strings.Contains(ans.Text, "この PC の置き場所は、常駐が消します"), "「消した」と答えていません")
}

// AC-0017-12-LOCAL-OLDER（補助：消した印を置いてから (6) までの間に常駐がその印を当てはめても、消す前の版は重ならず、
// 上書きの通知も出ない）
func TestAC_0017_12_DaemonAppliesFirst(t *testing.T) {
	w, a, b := twoPCs(t)
	a.Stopped = true
	a.Write(L1, "edited-while-stopped")
	w.Step(10 * time.Second)
	p := a.PreviewDelete("a")
	a.Stopped = false
	a.Trouble.AfterPut = func(key string) {
		if strings.HasPrefix(key, "f/") {
			a.Trouble.AfterPut = nil
			if err := a.Engine.Tick(true); err != nil { // 常駐が先に、届いた消した印を当てはめる
				t.Log("常駐の見回り：", err)
			}
		}
	}
	ans := a.DeleteFile("a", p.Token)
	within(t, w, "全 PC から消える", gone(a, b))
	w.Settle()
	t.Logf("実際: 答え=%s、消す前の版=%d、戻せる版=%s、通知 %s、途中の覚え=%v", ans.Kind, countPrefix(w, "b/"), keptContents(t, w, a), notices(a, b), a.Engine.State().Deleting)
	check(t, ans.Kind == application.DeleteAll && countPrefix(w, "b/") == 2, "消せないか、消す前の版が重なりました")
	check(t, quiet(a, b) && len(a.Engine.State().Deleting) == 0, "通知が出たか、途中の覚えが残りました")
}

// AC-0017-12-LOCAL-OLDER（補助：判定の後に書かれた、消す操作より古い中身は、常駐が先に消した印を当てはめても、消す前の版として
// 残る（消す口が残す中身だけを二重に残さない）。通知は出ない）
func TestAC_0017_12_DaemonKeepsLaterWrite(t *testing.T) {
	w, a, b := twoPCs(t)
	p := a.PreviewDelete("a")
	a.Trouble.AfterPut = func(key string) {
		switch {
		case strings.HasPrefix(key, "b/"):
			a.WriteAt(L1, "written-after-check", w.Clock.Now().Add(-5*time.Second)) // 判定の後に、古い時刻で書かれる
		case strings.HasPrefix(key, "f/"):
			a.Trouble.AfterPut = nil
			for i := 0; i < 2; i++ { // 常駐が先に、届いた消した印を当てはめる（1 回目は書きかけを見るだけ）
				if err := a.Engine.Tick(true); err != nil {
					t.Log("常駐の見回り：", err)
				}
			}
		}
	}
	ans := a.DeleteFile("a", p.Token)
	within(t, w, "全 PC から消える", gone(a, b))
	w.Settle()
	kept := keptContents(t, w, a)
	t.Logf("実際: 答え=%s、戻せる版=%s、通知 %s、途中の覚え=%v", ans.Kind, kept, notices(a, b), a.Engine.State().Deleting)
	check(t, ans.Kind == application.DeleteAll && strings.Contains(kept, "deleted=written-after-check") && strings.Count(kept, "deleted=v1") == 1, "判定の後に書かれた中身が残らないか、消す前の版が重なりました")
	check(t, quiet(a, b) && len(a.Engine.State().Deleting) == 0, "通知が出たか、途中の覚えが残りました")
}

// AC-0017-10-PENDING-THIS-PC（補助：この PC だけ消すとき、消す前の版を置いた後に停止に入ったら、置いた版を片付けて断る）
func TestAC_0017_10_ThisPCHeldBeforeRemove(t *testing.T) {
	w, a, b := twoPCs(t)
	mustDelete(t, b)
	within(t, w, "PC A にも届く", func() bool { return a.Missing(L1) })
	a.Write(L2, "x-content")
	_ = a.SetLocation("a", L2)
	w.Settle()
	if !a.IsPending("a") {
		t.Fatal("前提：選び待ちになっていません")
	}
	backups := countPrefix(w, "b/")
	a.Trouble.AfterPut = func(key string) {
		if strings.HasPrefix(key, "b/") && !a.Engine.Gate().Held {
			_ = a.Engine.RequestHold("新しい版に入れ替えています")
		}
	}
	ans := a.DeleteFile("a", "")
	a.Trouble.AfterPut = nil
	t.Logf("実際: 答え=%s %q、消す前の版 %d→%d、L2=%q、選び待ち=%v", ans.Kind, ans.Text, backups, countPrefix(w, "b/"), mustRead(a, L2), a.IsPending("a"))
	check(t, ans.Refused && strings.Contains(ans.Text, "新しい版に入れ替えています"), "停止の理由で断っていません")
	check(t, countPrefix(w, "b/") == backups && a.Has(L2, "x-content") && a.IsPending("a"), "置いた版が残ったか、置き場所か選び待ちが変わりました")
}

// AC-0017-12-LOCAL-OLDER（補助：消す操作の途中の覚えは、保管庫の版がほかの版に替わったら捨てる）
func TestAC_0017_12_StaleDeletingNoteDropped(t *testing.T) {
	w, a, b := twoPCs(t)
	st, _ := a.Engine.Store.Load()
	st.Deleting = map[string]application.DeletingNote{"a": {ID: "never-placed", Base: "old-tag"}} // 置かずに落ちた消す操作の覚え
	_ = a.Engine.Store.Save(st)
	a.Engine = w.Restart(a).Engine
	b.Write(L1, "v2")
	within(t, w, "PC A に届く", func() bool { return a.Has(L1, "v2") })
	w.Settle()
	t.Logf("実際: 途中の覚え=%v", a.Engine.State().Deleting)
	check(t, len(a.Engine.State().Deleting) == 0, "保管庫の版が替わっても、消す操作の途中の覚えが残りました")
}
