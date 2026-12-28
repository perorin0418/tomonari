package infrastructure_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// 置き場所でファイルが無い・同期できないときの受入基準（FEAT-0002 の REQ-0002-09〜11、INV-0148・POL-0145）。

const (
	// S は、フォルダーごと消す場面でも使う置き場所です。
	S = "/home/u/.claude/settings.json"
	// M は、マウント（fuse.mergerfs）の下の置き場所です。
	M         = "/mnt/pool/u/.claude/settings.json"
	pool      = "/mnt/pool"
	poolType  = "fuse.mergerfs"
	first     = "settings-version-1"
	restoreIn = 10 * time.Second
)

// pairAt は、PC A と PC B が項目 a を置き場所 p で同期している試験の場を作ります。prep は、項目を足す前に PC A の場を整えます。
// PC A は、同期できない置き場所があっても見回りを続けます（本物の常駐と同じ）。
func pairAt(t *testing.T, p string, prep func(a *rinfra.Device)) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant, b.Tolerant = true, true
	if prep != nil {
		prep(a)
	}
	a.Write(p, first)
	a.AddItem("a", p)
	w.Settle()
	if err := b.SetLocation("a", p); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(p, first) }); !ok {
		t.Fatal("前提：PC B に a が届きません")
	}
	w.Settle()
	return w, a, b
}

// vaultOf は、保管庫の項目 name の設定ファイルの今の版（あるか・中身）を返します。
func vaultOf(w *rinfra.World, d *rinfra.Device, name string) (found, exists bool, content string) {
	for k, o := range w.Cloud.Objects() {
		if !strings.HasPrefix(k, "f/") {
			continue
		}
		plain, err := d.Engine.Cipher.Open(o.Data)
		if err != nil {
			continue
		}
		var env struct {
			N string `json:"n"`
			E bool   `json:"e"`
			C []byte `json:"c"`
		}
		if json.Unmarshal(plain, &env) == nil && env.N == name {
			return true, env.E, string(env.C)
		}
	}
	return false, false, ""
}

// tombstone は、保管庫の項目 name の今の版が消した印かを返します。
func tombstone(w *rinfra.World, d *rinfra.Device, name string) bool {
	found, exists, _ := vaultOf(w, d, name)
	return found && !exists
}

// rows は、状態に出る同期できない場所の行です。
func rows(d *rinfra.Device) []domain.UncopyablePlace { return d.Engine.Health().UncopyablePlaces }

// rowOf は、置き場所 p の行の理由を返します（無ければ空）。
func rowOf(d *rinfra.Device, p string) string {
	for _, r := range rows(d) {
		if r.Path == p {
			return r.Reason
		}
	}
	return ""
}

// stepWatch は、d だけ進める間、cond が一度でも成り立ったかを返します。
func stepWatch(w *rinfra.World, d time.Duration, cond func() bool) bool {
	seen := false
	for end := w.Elapsed + d; w.Elapsed < end; {
		w.Step(500 * time.Millisecond)
		seen = seen || cond()
	}
	return seen
}

// AC-0002-12-ABSENT-RESTORE
func TestAC_0002_12_AbsentRestore(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	backups := countPrefix(w, "b/")
	a.Remove(S)
	start := w.Elapsed
	var took time.Duration
	for w.Elapsed-start <= restoreIn {
		w.Step(500 * time.Millisecond)
		if a.HasBytes(S, []byte(first)) {
			took = w.Elapsed - start
			break
		}
	}
	t.Logf("実際: 写し直されるまで=%s、PC B の a=%q、消した印=%v、消す前の版=%d→%d 件、通知=%s・形の誤りの通知=%d",
		took, mustRead(b, S), tombstone(w, a, "a"), backups, countPrefix(w, "b/"), notices(a, b), a.BadNotes.Count())
	check(t, took > 2*time.Second && took <= restoreIn, "無くなってから 2 秒より後、10 秒以内に写し直されません")
	check(t, b.Has(S, first) && !tombstone(w, a, "a") && countPrefix(w, "b/") == backups, "PC B か保管庫が変わりました")
	check(t, quiet(a, b) && a.BadNotes.Count() == 0, "通知が頼まれました")
}

// AC-0002-13-RENAME-GAP
func TestAC_0002_13_RenameGap(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	old, _ := a.Read(S)
	a.Remove(S)
	a.Write(S+".bak", old) // ほかのプログラムが名前を付け替えた
	restored := stepWatch(w, time.Second, func() bool { return a.Has(S, first) })
	a.Write(S, "new-by-other")
	took, ok := w.Until(time.Minute, func() bool {
		restored = restored || a.Has(S, first)
		return b.Has(S, "new-by-other")
	})
	t.Logf("実際: 写し直した=%v、PC B に届くまで=%s（%v）、消した印=%v", restored, took, ok, tombstone(w, a, "a"))
	check(t, !restored && ok && !tombstone(w, a, "a"), "名前の付け替えの間に写し直したか、新しい中身が届きません")
}

// AC-0002-14-PLACED-FIRST
func TestAC_0002_14_PlacedFirst(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	placed := false
	a.FS.BeforeLink = func(p string) {
		if p == S && !placed {
			placed = true
			a.Write(S, "placed-by-other") // 名前を付ける直前に、ほかのプログラムが置いた
		}
	}
	a.Remove(S)
	overwritten := stepWatch(w, restoreIn, func() bool { return placed && !a.Has(S, "placed-by-other") })
	took, ok := w.Until(time.Minute, func() bool { return b.Has(S, "placed-by-other") })
	t.Logf("実際: 割り込んだ=%v、上書きされた=%v、PC A の a=%q、PC B に届くまで=%s（%v）", placed, overwritten, mustRead(a, S), took, ok)
	check(t, placed && !overwritten && a.Has(S, "placed-by-other") && ok, "ほかのプログラムが置いた中身が上書きされたか、届きません")
}

// AC-0002-15-FOLDER-GONE
func TestAC_0002_15_FolderGone(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	a.FS.RemoveAll("/home/u/.claude")
	took, ok := w.Until(restoreIn, func() bool { return a.FS.DirExists("/home/u/.claude") && a.HasBytes(S, []byte(first)) })
	t.Logf("実際: フォルダーと a が戻るまで=%s（%v）、PC B の a=%q", took, ok, mustRead(b, S))
	check(t, ok && b.Has(S, first), "フォルダーごと消したときに 10 秒以内に写し直されません")
}

// AC-0002-16-RESTORE-OFFLINE
func TestAC_0002_16_RestoreOffline(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	l2 := "/home/u/work/settings.json"
	a.Write(S, first)
	a.AddItem("a", S, l2)
	w.Settle()
	a.Offline()
	a.Write(l2, "edited-offline")
	if _, ok := w.Until(5*time.Second, func() bool { return a.Has(S, "edited-offline") }); !ok {
		t.Fatal("前提：同じ PC の中で写りません")
	}
	a.Remove(S)
	took, ok := w.Until(restoreIn, func() bool { return a.Has(S, "edited-offline") })
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: L1 の a=%q（%s、%v）、保管庫の古い中身=%q、送り待ち=%d 件", mustRead(a, S), took, ok, shared, a.Engine.QueueLength())
	check(t, ok, "まだ送っていない書き換えた中身で写し直されません")
}

// AC-0002-17-RESTORE-INTERRUPTED
func TestAC_0002_17_RestoreInterrupted(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	a.Stopped = true
	a.Write(S, first[:9]) // 写し直しの途中までの中身
	st, _ := a.Engine.Store.Load()
	st.Restoring = map[string]application.RestoreNote{S: {Hash: hashHex(first), Size: int64(len(first))}}
	_ = a.Engine.Store.Save(st)
	writes, from := w.Cloud.Writes, len(w.Cloud.Ops)
	w.Restart(a)
	a.Stopped = false
	took, ok := w.Until(restoreIn, func() bool { return a.HasBytes(S, []byte(first)) })
	w.Settle()
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: 元の中身に戻るまで=%s（%v）、PC B の a=%q、保管庫の a=%q、保管庫への書き込み=%d→%d（a の版への書き込み=%d）", took, ok, mustRead(b, S), shared, writes, w.Cloud.Writes, putsTo(w, from, "f/"))
	check(t, ok && b.Has(S, first) && shared == first, "途中までの中身が変更とみなされたか、写し直されません")
	check(t, putsTo(w, from, "f/") == 0, "途中までの中身か写し直した中身を、保管庫へ送りました")
}

// AC-0002-31-LEFTOVER-TEMP
func TestAC_0002_31_LeftoverTemp(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	tmp := "/home/u/.claude/~settings.json.tomonari~"
	a.Stopped = true
	a.Remove(S)
	a.Write(tmp, first[:5])
	st, _ := a.Engine.Store.Load()
	st.Restoring = map[string]application.RestoreNote{S: {Hash: hashHex(first), Size: int64(len(first))}}
	_ = a.Engine.Store.Save(st)
	w.Restart(a)
	a.Stopped = false
	took, ok := w.Until(restoreIn, func() bool { return a.Missing(tmp) && a.HasBytes(S, []byte(first)) })
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: 別名のファイルが無くなり a が戻るまで=%s（%v）、PC B の a=%q、保管庫の a=%q", took, ok, mustRead(b, S), shared)
	check(t, ok && b.Has(S, first) && shared == first, "残った別名のファイルが片付かないか、送られました")
}

// AC-0002-22-UNWRITABLE
func TestAC_0002_22_Unwritable(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	a.FS.NoLink = true // 無いときだけ作る形で開いて書く
	a.FS.PartialWrite = map[string]int{S: 4}
	a.Remove(S)
	w.Step(70 * time.Second)
	reason := rowOf(a, S)
	t.Logf("実際: 途中まで書いたファイルが残る=%v、PC B の a=%q、状態の理由=%q", !a.Missing(S), mustRead(b, S), reason)
	check(t, a.Missing(S) && b.Has(S, first) && reason == "書けない", "書きかけが残ったか、書けない置き場所になりません")
	a.FS.PartialWrite = nil
	took, ok := w.Until(restoreIn, func() bool { return a.HasBytes(S, []byte(first)) })
	t.Logf("実際: 書けるようになってから写し直されるまで=%s（%v）", took, ok)
	check(t, ok, "書けるようになってから 10 秒以内に写し直されません")
}

// AC-0002-32-TEMP-REPLACED
func TestAC_0002_32_TempReplaced(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	a.FS.NoLink = true
	a.FS.PartialWrite = map[string]int{S: 4}
	replaced := false
	a.FS.BeforeCleanup = func(p string) {
		if p == S && !replaced {
			replaced = true
			a.FS.PartialWrite = nil
			_ = a.FS.Remove(S)
			a.Write(S, "replaced-by-other") // 片付けの前に、ほかのプログラムが置き換えた
		}
	}
	a.Remove(S)
	w.Step(restoreIn)
	took, ok := w.Until(time.Minute, func() bool { return b.Has(S, "replaced-by-other") })
	t.Logf("実際: 置き換えた=%v、PC A の a=%q、PC B に届くまで=%s（%v）", replaced, mustRead(a, S), took, ok)
	check(t, replaced && a.Has(S, "replaced-by-other") && ok, "置き換えられたファイルを消したか、届きません")
}

// AC-0002-18-UNREADABLE
func TestAC_0002_18_Unreadable(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant, b.Tolerant = true, true
	pa, pb := "/home/u/a.txt", "/home/u/b.txt"
	a.Write(pa, "a1")
	a.Write(pb, "b1")
	a.AddItem("a", pa)
	a.AddItem("b", pb)
	w.Settle()
	_ = b.SetLocation("a", pa)
	_ = b.SetLocation("b", pb)
	w.Until(time.Minute, func() bool { return b.Has(pa, "a1") && b.Has(pb, "b1") })
	a.FS.FailStat = map[string]bool{pa: true} // 権限が無い
	w.Settle()
	b.Write(pa, "a2")
	changed := false
	for i := 0; i < 10; i++ {
		w.Step(time.Minute)
		raw, _ := a.FS.Read(pa)
		changed = changed || string(raw) != "a1"
	}
	a.Write(pb, "b2")
	bOK := false
	if _, ok := w.Until(time.Minute, func() bool { return b.Has(pb, "b2") }); ok {
		b.Write(pb, "b3")
		_, bOK = w.Until(time.Minute, func() bool { return a.Has(pb, "b3") })
	}
	t.Logf("実際: 読めない間に書き換えられた=%v、消した印=%v、b が両方向に同期=%v", changed, tombstone(w, a, "a"), bOK)
	check(t, !changed && !tombstone(w, a, "a") && bOK, "読めない間に書き換えたか、消した印を置いたか、b が止まりました")
	a.FS.FailStat = nil
	took, ok := w.Until(time.Minute, func() bool { return a.Has(pa, "a2") })
	t.Logf("実際: 読めるようになってから PC B の中身になるまで=%s（%v）", took, ok)
	check(t, ok, "読めるようになってから 1 分以内に新しい中身になりません")
}

// mounted は、PC A の置き場所 M をマウントの下に置いた試験の場を作ります。
func mounted(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	return pairAt(t, M, func(a *rinfra.Device) { a.FS.Mount(pool, poolType) })
}

// AC-0002-19-MOUNT-GONE
func TestAC_0002_19_MountGone(t *testing.T) {
	w, a, b := mounted(t)
	a.FS.Unmount(pool)
	b.Write(M, "edited-on-b")
	w.Step(2 * time.Minute)
	_, _, shared := vaultOf(w, a, "a")
	made := a.FS.DirExists("/mnt/pool/u") || !a.Missing(M)
	t.Logf("実際: マウント先の下に作った=%v、消した印=%v、保管庫の a=%q、状態の理由=%q", made, tombstone(w, a, "a"), shared, rowOf(a, M))
	check(t, !made && !tombstone(w, a, "a") && shared == "edited-on-b", "マウントが外れている間にフォルダーかファイルを作ったか、保管庫が変わりません")
	a.FS.Mount(pool, poolType)
	took, ok := w.Until(time.Minute, func() bool { return a.Has(M, "edited-on-b") })
	t.Logf("実際: マウントし直してから PC B の中身になるまで=%s（%v）", took, ok)
	check(t, ok, "マウントし直してから 1 分以内に新しい中身になりません")
}

// AC-0002-20-MOUNT-GONE-FILE
func TestAC_0002_20_MountGoneFile(t *testing.T) {
	w, a, b := mounted(t)
	a.FS.Unmount(pool)
	b.Write(M, "edited-on-b")
	w.Settle()
	a.Write(M, "under-mountpoint") // マウント先の下の、別のファイル
	w.Step(70 * time.Second)
	_, _, shared := vaultOf(w, a, "a")
	t.Logf("実際: PC B の a=%q、保管庫の a=%q、状態の理由=%q", mustRead(b, M), shared, rowOf(a, M))
	check(t, b.Has(M, "edited-on-b") && shared == "edited-on-b" && rowOf(a, M) == "マウントが外れている", "マウント先の下のファイルが配られたか、同期できない場所になりません")
}

// AC-0002-21-MOUNT-MOVED
func TestAC_0002_21_MountMoved(t *testing.T) {
	for _, scene := range []struct {
		name    string
		content string
		pending bool
	}{{"同じ中身", first, false}, {"違う中身", "moved-and-edited", true}} {
		t.Run(scene.name, func(t *testing.T) {
			w, a, b := mounted(t)
			a.FS.Unmount(pool)
			a.FS.Mount("/mnt", "ext4") // 利用者がフォルダーを別のマウントへ移した
			a.Write(M, scene.content)
			w.Step(70 * time.Second)
			before := rowOf(a, M)
			writes := w.Cloud.Writes
			if _, err := a.List.UnsetLocation("a", M); err != nil {
				t.Fatal(err)
			}
			if err := a.SetLocation("a", M); err != nil {
				t.Fatal(err)
			}
			took, cleared := w.Until(5*time.Second, func() bool { return rowOf(a, M) == "" })
			w.Settle()
			pending := a.IsPending("a")
			_, _, shared := vaultOf(w, a, "a")
			t.Logf("実際: 指定し直す前の理由=%q、表示が消えるまで=%s（%v）、選び待ち=%v、PC B の a=%q、保管庫の a=%q", before, took, cleared, pending, mustRead(b, M), shared)
			check(t, before == "マウントが外れている" && cleared && pending == scene.pending, "覚え直さないか、選び待ちの判定が違います")
			check(t, b.Has(M, first) && shared == first, "PC B か保管庫が変わりました")
			if !scene.pending {
				b.Write(M, "after-reset")
				_, ok := w.Until(time.Minute, func() bool { return a.Has(M, "after-reset") })
				t.Logf("実際: 指定し直した後に同期が続く=%v、保管庫への書き込み=%d→%d", ok, writes, w.Cloud.Writes)
				check(t, ok, "指定し直した後に同期が続きません")
			}
		})
	}
}

// AC-0002-26-MOUNT-LEARN-UPGRADE
func TestAC_0002_26_MountLearnUpgrade(t *testing.T) {
	w, a, b := mounted(t)
	a.Stopped = true
	st, _ := a.Engine.Store.Load()
	st.Mounts = nil // 前の tomonari の版（v0.2.0）から入れ替えた直後：マウントの覚えが無い
	_ = a.Engine.Store.Save(st)
	w.Restart(a)
	a.Stopped = false
	w.Step(5 * time.Second) // ファイルがあると見る
	a.FS.Unmount(pool)
	w.Step(70 * time.Second)
	made := a.FS.DirExists("/mnt/pool/u") || !a.Missing(M)
	t.Logf("実際: マウント先の下に作った=%v、状態の理由=%q、消した印=%v、PC B の a=%q", made, rowOf(a, M), tombstone(w, a, "a"), mustRead(b, M))
	check(t, !made && rowOf(a, M) == "マウントが外れている" && !tombstone(w, a, "a") && b.Has(M, first), "覚えの無い置き場所でマウントを覚えていません")
}

// AC-0002-27-MOUNT-KEPT
func TestAC_0002_27_MountKept(t *testing.T) {
	for _, scene := range []struct {
		name string
		do   func(t *testing.T, w *rinfra.World, a, b *rinfra.Device)
	}{
		{"項目を外して足し直す", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) {
			if _, err := a.List.Remove("a"); err != nil {
				t.Fatal(err)
			}
			w.Settle()
			if _, err := a.List.Add("a"); err != nil {
				t.Fatal(err)
			}
		}},
		{"参加をやめて加え直す", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) {
			if err := a.Engine.Leave(false); err != nil {
				t.Fatal(err)
			}
			w.Settle()
			if err := a.Join(); err != nil {
				t.Fatal(err)
			}
		}},
		{"外させて加え直す", func(t *testing.T, w *rinfra.World, a, b *rinfra.Device) {
			if err := b.Engine.RemoveOther("desk"); err != nil {
				t.Fatal(err)
			}
			w.Until(time.Minute, func() bool { return a.Engine.Membership().RemovedBy })
			if err := a.Join(); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(scene.name, func(t *testing.T) {
			w, a, b := mounted(t)
			scene.do(t, w, a, b)
			w.Step(30 * time.Second)
			a.FS.Unmount(pool)
			w.Step(70 * time.Second)
			made := a.FS.DirExists("/mnt/pool/u") || !a.Missing(M)
			t.Logf("実際: マウント先の下に作った=%v、状態の理由=%q、消した印=%v", made, rowOf(a, M), tombstone(w, a, "a"))
			check(t, !made && rowOf(a, M) == "マウントが外れている" && !tombstone(w, a, "a"), "マウントの覚えを忘れました")
		})
	}
}

// AC-0002-28-WINDOWS-FOLDER
func TestAC_0002_28_WindowsFolder(t *testing.T) {
	// Windows の D:\cfg\settings.json を、マウントを見分けない試験のファイルの層の /D/cfg/settings.json で表す。
	p := "/D/cfg/settings.json"
	w, a, b := pairAt(t, p, func(a *rinfra.Device) { a.FS.NoMounts = true })
	a.FS.RemoveAll("/D/cfg")
	took, ok := w.Until(restoreIn, func() bool { return a.FS.DirExists("/D/cfg") && a.HasBytes(p, []byte(first)) })
	t.Logf("実際: 1 回目：フォルダーと a が戻るまで=%s（%v）", took, ok)
	check(t, ok, "フォルダーを作って写し直しません")
	a.FS.RemoveAll("/D") // ドライブを外した
	a.FS.FailMkdir = map[string]bool{"/D": true}
	w.Step(70 * time.Second)
	t.Logf("実際: 2 回目：状態の理由=%q、PC B の a=%q、消した印=%v", rowOf(a, p), mustRead(b, p), tombstone(w, a, "a"))
	check(t, rowOf(a, p) == "書けない" && b.Has(p, first) && !tombstone(w, a, "a"), "フォルダーを作れないときに書けない置き場所になりません")
}

// AC-0002-29-BAD-ENTRY-NO-RESTORE
func TestAC_0002_29_BadEntryNoRestore(t *testing.T) {
	w, a, b := pairAt(t, S, nil)
	a.Write(rinfra.EntryPath("a"), "壊れた記載")
	w.Settle()
	a.Remove(S)
	restored := stepWatch(w, time.Minute, func() bool { return !a.Missing(S) })
	t.Logf("実際: 記載が誤っている間に写し直した=%v、消した印=%v、PC B の a=%q", restored, tombstone(w, a, "a"), mustRead(b, S))
	check(t, !restored && !tombstone(w, a, "a") && b.Has(S, first), "記載が誤っている間に写し直したか、消したことが届きました")
	if _, err := a.List.Add("a"); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(restoreIn, func() bool { return a.HasBytes(S, []byte(first)) })
	t.Logf("実際: 記載を直してから写し直されるまで=%s（%v）", took, ok)
	check(t, ok, "記載を直してから 10 秒以内に写し直されません")
}

// AC-0002-30-STAT-HANG
func TestAC_0002_30_StatHang(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	a.Tolerant, b.Tolerant = true, true
	pa, pb := "/net/share/a.txt", "/home/u/b.txt"
	a.Write(pa, "a1")
	a.Write(pb, "b1")
	a.AddItem("a", pa)
	a.AddItem("b", pb)
	w.Settle()
	_ = b.SetLocation("a", pa)
	_ = b.SetLocation("b", pb)
	w.Until(time.Minute, func() bool { return b.Has(pa, "a1") && b.Has(pb, "b1") })
	release := a.FS.HangStat(pa) // 止まったネットワークのマウント
	defer release()
	began := time.Now()
	w.Step(10 * time.Second)
	waited := time.Since(began)
	a.Write(pb, "b2")
	took, ok := w.Until(time.Minute, func() bool { return b.Has(pb, "b2") })
	w.Step(time.Minute)
	t.Logf("実際: 見え方を待った長さ=%s、b が届くまで=%s（%v）、a の状態の理由=%q、消した印=%v", waited.Round(100*time.Millisecond), took, ok, rowOf(a, pa), tombstone(w, a, "a"))
	check(t, waited >= application.StatLimit && waited < 2*application.StatLimit, "見え方を 5 秒で見切っていません")
	check(t, ok && rowOf(a, pa) == "読めない" && !tombstone(w, a, "a"), "返らない置き場所のせいで止まったか、読めない置き場所になりません")
}

// AC-0002-07-OFFLINE
func TestAC_0002_07_Offline(t *testing.T) {
	w := rinfra.NewWorld()
	a := w.AddDevice("desk", "P1")
	b := w.AddDevice("laptop", "P1")
	pa, pb := "/home/u/a.txt", "/home/u/b.txt"
	a.Write(pa, "a1")
	a.Write(pb, "b1")
	a.AddItem("a", pa)
	a.AddItem("b", pb)
	w.Settle()
	_ = b.SetLocation("a", pa)
	_ = b.SetLocation("b", pb)
	w.Until(time.Minute, func() bool { return b.Has(pa, "a1") && b.Has(pb, "b1") })
	backups := countPrefix(w, "b/")
	a.Offline()
	a.Write(pa, "a2")
	w.Settle()
	a.Remove(pb)
	took, restored := w.Until(restoreIn, func() bool { return a.Has(pb, "b1") })
	w.Settle()
	a.Online()
	took2, ok := w.Until(time.Minute, func() bool { return b.Has(pa, "a2") })
	t.Logf("実際: 切れている間に b が写し直されるまで=%s（%v）、つないでから PC B の a=新しい中身まで=%s（%v）、PC B の b=%q、b の消した印=%v、消す前の版=%d→%d 件",
		took, restored, took2, ok, mustRead(b, pb), tombstone(w, a, "b"), backups, countPrefix(w, "b/"))
	check(t, restored && ok && b.Has(pb, "b1") && !tombstone(w, a, "b") && countPrefix(w, "b/") == backups, "切れている間に消したファイルの扱いが違います")
}
