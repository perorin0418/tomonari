package infrastructure_test

import (
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/update/domain"
)

// syncedBeforeMark は、印が v になる前に、L1 の中身が L2 か保管庫へ届いたかを見ます。
func (p *pc) syncedBeforeMark(v string) bool {
	early := false
	before := p.w.configWrites()
	p.w.until(10*time.Second, func() bool {
		if p.w.mark() != v && (p.Has(L2, "first") || p.w.configWrites() > before) {
			early = true
		}
		return p.Has(L2, "first") && p.w.configWrites() > before
	})
	return early
}

// AC-0007-09-RAISE-AFTER-AUTO
func TestAC_0007_09_RaiseAfterAuto(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	// 入れ替えた直後に GitHub につながらなくなる。
	for a.inst.Restarts == 0 {
		w.w.Clock.Advance(10 * time.Second)
		if err := a.Engine.Tick(true); err != nil {
			t.Fatal(err)
		}
		a.u.Step()
	}
	a.gh.Offline = true
	a.Write(L1, "first")
	w.w.Clock.Advance(5 * time.Second)
	w.want(w.mark() == "v1.0.0", "準備：起動し直す前に印が上がりました")
	a.boot()
	early := a.syncedBeforeMark("v1.1.0")
	t.Logf("実際: 版=%s、印=%s、状態=%s、印を上げる前に同期した=%v", a.version(), w.mark(), a.u.State(), early)
	w.want(a.version() == "v1.1.0" && w.mark() == "v1.1.0" && !early && a.syncs(), "確かめた結果を引き継いで、印を上げてから同期を始めていません")
}

// AC-0007-10-RAISE-MANUAL
func TestAC_0007_10_RaiseManual(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	a := w.joined("A", "v1.1.0")
	a.Write(L1, "first")
	w.w.Clock.Advance(5 * time.Second)
	w.want(w.mark() == "無し", "準備：印があります")
	a.boot()
	early := a.syncedBeforeMark("v1.1.0")
	t.Logf("実際: 印=%s、印を上げる前に同期した=%v、資格=%s", w.mark(), early, a.mem.m.Qualified.Result)
	w.want(w.mark() == "v1.1.0" && !early && a.Has(L2, "first") && a.syncs(), "印を上げてから同期を始めていません")
}

// AC-0007-11-RAISE-RACE
func TestAC_0007_11_RaiseRace(t *testing.T) {
	for _, order := range [][]string{{"v1.1.0", "v1.2.0"}, {"v1.2.0", "v1.1.0"}} {
		w := newWorld(t)
		w.publish("v1.0.0", "v1.1.0", "v1.2.0")
		w.setMark("v1.0.0")
		x, y := w.joined("X", order[0]), w.joined("Y", order[1])
		x.boot()
		y.boot()
		// 両方が v1.0.0 を読んでから、資格を確かめて書く。先に確かめ終えたほうの前に、もう片方も印を読んでいるようにする。
		for _, p := range w.pcs {
			if err := p.Engine.Tick(true); err != nil {
				t.Fatal(err)
			}
		}
		x.u.Step()
		y.u.Step()
		first := w.mark()
		w.run(time.Minute)
		t.Logf("実際: 書く順=%v、書いた直後の印=%s、1 分後の印=%s、書こうとした回数=%d・%d", order, first, w.mark(), x.marks, y.marks)
		w.want(first == "v1.2.0" && w.mark() == "v1.2.0", "印が v1.2.0 になっていません")
	}
}

// AC-0007-12-SAME-AS-MARK
func TestAC_0007_12_SameAsMark(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.1.0").boot()
	w.run(5 * time.Second)
	t.Logf("実際: 状態=%s、印を書こうとした回数=%d", a.u.State(), a.marks)
	w.want(a.marks == 0 && a.syncs(), "印を書いたか、同期を始めていません")
}

// AC-0007-48-TWO-PC-ROLLOUT
func TestAC_0007_48_TwoPCRollout(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0")
	w.setMark("v1.0.0")
	a := w.joined("A", "v1.0.0").boot()
	w.run(25 * time.Minute)
	b := w.joined("B", "v1.0.0").boot()
	w.run(time.Minute)
	w.publish("v1.1.0")
	start := w.w.Elapsed
	_, _ = w.until(31*time.Minute, func() bool { return w.mark() == "v1.1.0" })
	raised := w.w.Elapsed - start
	took, held := w.until(time.Minute, func() bool { return b.u.State() == domain.Held || b.version() == "v1.1.0" })
	_, done := w.until(time.Minute, func() bool { return b.version() == "v1.1.0" && b.u.State() == domain.Running })
	total := w.w.Elapsed - start
	t.Logf("実際: 公開から印が上がるまで=%s、印から PC B が止まるまで=%s、両方がそろうまで=%s、版=%s・%s", raised, took, total, a.version(), b.version())
	w.want(held && done && total <= time.Hour, "1 時間以内に両方がそろっていません")
	w.want(a.version() == "v1.1.0" && a.syncs() && b.syncs(), "両方が v1.1.0 で同期していません")
}

// AC-0007-16-NEWER-THAN-MARK-CHANGED
func TestAC_0007_16_NewerThanMarkChanged(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0", "v1.2.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.2.0")
	a.inst.exe = append(bin("v1.2.0"), " (手元)"...)
	a.bootAs("v1.2.0")
	w.run(5 * time.Second)
	w.want(a.u.State() == domain.Running && w.mark() == "v1.1.0", "準備：同期していないか、印を上げました")
	w.setMark("v1.2.0")
	stayed := w.staysRunning(a, time.Minute)
	t.Logf("実際: 1 分のあいだ同期を続けた=%v、資格=%s", stayed, a.mem.m.Qualified.Result)
	w.want(stayed && a.syncs(), "同期を止めました")
}

func (w *world) staysRunning(p *pc, d time.Duration) bool {
	ok := true
	w.until(d, func() bool {
		if p.u.State() != domain.Running || p.Engine.Gate().Held {
			ok = false
		}
		return false
	})
	return ok
}

// AC-0007-17-NO-MARK
func TestAC_0007_17_NoMark(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0")
	a := w.joined("A", "v9.0.0").boot()
	w.run(5 * time.Second)
	t.Logf("実際: 印=%s、状態の注意=%q", w.mark(), a.status().Note)
	w.want(w.mark() == "無し" && strings.Contains(a.status().Note, "リリースに無い版で動いている") && a.syncs(), "印を上げたか、同期していません")
}

// AC-0007-30-DEV-REPLACED
func TestAC_0007_30_DevReplaced(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0")
	a := w.joined("A", "dev").boot()
	raisedByDev := false
	ranAsDev := false
	a.gh.OnList = func() { // 入れ替える前（一覧を見に行くとき）の様子
		ranAsDev = ranAsDev || a.version() == "dev" && a.u.State() == domain.Running
		raisedByDev = raisedByDev || a.version() == "dev" && w.mark() != "無し"
	}
	w.run(10 * time.Second)
	t.Logf("実際: 開発用の版で同期を始めた=%v、開発用の版で印を上げた=%v、版=%s", ranAsDev, raisedByDev, a.version())
	w.want(ranAsDev && !raisedByDev && a.version() == "v1.0.0", "開発用の版の振る舞いが違います")
}

// AC-0007-60-DEV-WITH-MARK
func TestAC_0007_60_DevWithMark(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0")
	w.setMark("v1.0.0")
	a := w.joined("A", "dev").boot()
	a.gh.Offline = true
	w.want(a.stopped() && a.status().Reason != "", "印より古いのに止まっていません")
	a.gh.Offline = false
	w.run(10 * time.Minute)
	t.Logf("実際: 版=%s、状態=%s", a.version(), a.u.State())
	w.want(a.version() == "v1.0.0" && a.syncs(), "v1.0.0 に入れ替わっていません")
}

// AC-0007-31-NOT-IN-RELEASE
func TestAC_0007_31_NotInRelease(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v9.0.0").boot()
	w.run(5 * time.Second)
	t.Logf("実際: 印=%s、注意=%q", w.mark(), a.status().Note)
	w.want(w.mark() == "v1.1.0" && a.status().Note == "リリースに無い版で動いている（ほかの PC と版が混ざりうる）" && a.syncs(), "印か状態が違います")
}

// AC-0007-32-QUALIFY-CACHED
func TestAC_0007_32_QualifyCached(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v9.0.0").boot()
	w.run(5 * time.Second)
	a.gh.Offline = true
	lists := a.gh.Lists
	w.setMark("v1.2.0")
	stayed := w.staysRunning(a, time.Minute)
	t.Logf("実際: 同期を続けた=%v、GitHub への問い合わせ=%d 回、印=%s", stayed, a.gh.Lists-lists, w.mark())
	w.want(stayed && a.gh.Lists == lists && w.mark() == "v1.2.0" && a.syncs(), "同期を止めました")
}

// AC-0007-53-PRERELEASE
func TestAC_0007_53_Prerelease(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.2.0-rc.1").boot()
	asked := false
	a.gh.OnList = func() { asked = asked || a.u.State() == domain.Confirming }
	w.run(5 * time.Second)
	t.Logf("実際: 資格を問い合わせた=%v、印=%s、注意=%q", asked, w.mark(), a.status().Note)
	w.want(!asked && w.mark() == "v1.1.0" && strings.HasPrefix(a.status().Note, "プレリリースの版で動いている") && a.syncs(), "問い合わせたか、印か状態が違います")
}

// AC-0007-54-DIGEST-UNMATCHED-VERSION
func TestAC_0007_54_DigestUnmatchedVersion(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0", "v1.2.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.2.0")
	a.inst.exe[0] ^= 1
	a.bootAs("v1.2.0")
	w.run(5 * time.Second)
	t.Logf("実際: 印=%s、注意=%q", w.mark(), a.status().Note)
	w.want(w.mark() == "v1.1.0" && strings.HasPrefix(a.status().Note, "GitHub の値と合わない版で動いている") && a.syncs(), "印か状態が違います")
}

// AC-0007-33-DISABLED
func TestAC_0007_33_Disabled(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0", "v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.0.0")
	a.disabled = true
	a.boot()
	w.run(61 * time.Minute)
	t.Logf("実際: 見に行った回数=%d、版=%s、印=%s、注意=%q", a.gh.Lists, a.version(), w.mark(), a.status().Note)
	w.want(a.gh.Lists == 0 && a.version() == "v1.0.0" && w.mark() == "v1.1.0" && a.marks == 0, "自動アップデートが動きました")
	w.want(a.status().Note == "自動アップデートを止めて動いている（ほかの PC と版が混ざりうる）" && a.syncs(), "同期していないか、状態が違います")
}

// AC-0007-45-DISABLED-RECONNECT
func TestAC_0007_45_DisabledReconnect(t *testing.T) {
	w := newWorld(t)
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.0.0")
	a.disabled = true
	a.boot()
	w.run(5 * time.Second)
	a.Offline()
	w.run(time.Minute)
	a.Online()
	w.run(5 * time.Second)
	w.want(a.syncs(), "つながり直した後に同期していません")
}

// AC-0007-46-DISABLED-NO-RAISE
func TestAC_0007_46_DisabledNoRaise(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0", "v1.2.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.2.0")
	a.disabled = true
	a.boot()
	w.run(time.Minute)
	t.Logf("実際: 印=%s、印を書こうとした回数=%d", w.mark(), a.marks)
	w.want(w.mark() == "v1.1.0" && a.marks == 0 && a.syncs(), "印を上げたか、同期していません")
}

// AC-0007-34-DISABLED-FAIL-MEMORY
func TestAC_0007_34_DisabledFailMemory(t *testing.T) {
	w, a := withdrawn(t)
	w.want(a.mem.m.Failed != nil, "準備：失敗の記録がありません")
	a.disabled = true
	a.boot()
	w.run(5 * time.Second)
	t.Logf("実際: 失敗の記録=%+v、状態=%s", *a.mem.m.Failed, a.u.State())
	w.want(a.syncs(), "失敗の記録で止まりました")
}

const unknownMark = `{"format":2,"required":{"min":"v3"}}`

// AC-0007-35-UNKNOWN-FORMAT
func TestAC_0007_35_UnknownFormat(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	w.publish("v1.2.0")
	w.putMark(unknownMark)
	writes := w.markWrites()
	sawHeld := false
	a.gh.OnList = func() { sawHeld = sawHeld || a.version() == "v1.1.0" && a.Engine.Gate().Held }
	w.run(time.Minute)
	t.Logf("実際: 入れ替える前に止めた=%v、版=%s、印=%s、通知=%d", sawHeld, a.version(), w.mark(), a.notes.Count())
	w.want(sawHeld && a.version() == "v1.2.0" && w.markWrites() == writes && a.notes.Count() == 0, "止めていないか、印を上書きしたか、通知しました")
}

// AC-0007-36-UNKNOWN-FORMAT-NO-RELEASE
func TestAC_0007_36_UnknownFormatNoRelease(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	w.putMark(unknownMark)
	w.run(31 * time.Minute)
	t.Logf("実際: 理由=%q、通知=%d、印=%s", a.status().Reason, a.notes.Count(), w.mark())
	refuse := errString(rapp.RefuseIfHeld(a.Engine.Store))
	t.Logf("実際: 断る理由=%q", refuse)
	w.want(strings.HasPrefix(refuse, "求める版の印が読めない\n"), "断る理由が違います")
	w.want(a.status().Reason == "求める版の印が読めない" && a.notes.Count() == 0 && w.mark() == unknownMark && a.stopped(), "状態か通知が違います")
}

// AC-0007-37-CORRUPT
func TestAC_0007_37_Corrupt(t *testing.T) {
	for _, broken := range []string{`{"format":1,"version":"???"}`, `not json`, ``} {
		w, a := synced(t, "v1.1.0")
		b := w.joined("B", "v1.0.0")
		b.gh.Offline = true
		b.boot()
		w.run(5 * time.Second)
		w.want(b.u.State() == domain.Held, "準備：PC B が止まっていません")
		w.putMark(broken)
		w.run(time.Minute)
		t.Logf("実際: 壊れた中身=%q → 印=%s、印を書こうとした回数 A=%d・B=%d、PC B=%s", broken, w.mark(), a.marks, b.marks, b.u.State())
		w.want(w.mark() == "v1.1.0" && a.marks == 1 && b.marks == 0 && b.u.State() == domain.Held && a.syncs(), "置き直し方が違います")
		b.gh.Offline = false
		w.run(30 * time.Minute)
		t.Logf("実際: GitHub につながった後の PC B の版=%s", b.version())
		w.want(b.version() == "v1.1.0" && b.syncs(), "PC B が入れ替わっていません")
	}
}

// AC-0007-61-REWRITTEN-LOWER
func TestAC_0007_61_RewrittenLower(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0", "v1.2.0")
	w.setMark("v1.1.0")
	c := w.joined("C", "v1.2.0").boot()
	w.run(5 * time.Second)
	w.want(w.mark() == "v1.2.0", "準備：印を上げていません")
	w.setMark("v1.1.0") // 壊れた印を、ほかの PC が v1.1.0 に置き直した
	took := time.Duration(0)
	raised, stayed := false, true
	w.until(time.Minute, func() bool {
		stayed = stayed && c.u.State() == domain.Running && !c.Engine.Gate().Held
		if !raised {
			raised = w.mark() == "v1.2.0"
			took += 500 * time.Millisecond
		}
		return false
	})
	t.Logf("実際: 上げ直すまで=%s（%v）、同期を続けた=%v", took, raised, stayed)
	w.want(raised && stayed && c.syncs(), "上げ直していないか、止まりました")
}

// AC-0007-38-CORRUPT-NO-ONE
func TestAC_0007_38_CorruptNoOne(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a, b := w.joined("A", "v9.0.0").boot(), w.joined("B", "v9.0.0").boot()
	w.run(5 * time.Second)
	w.want(a.u.State() == domain.Running && b.u.State() == domain.Running, "準備：同期していません")
	w.putMark("broken")
	w.run(21 * time.Minute)
	for _, p := range w.pcs {
		t.Logf("実際: %s 印を書こうとした回数=%d、理由=%q", p.Name, p.marks, p.status().Reason)
		w.want(p.marks == 0 && p.status().Reason == "求める版の印が壊れている" && p.stopped(), "印を書いたか、止まっていません")
	}
}

// AC-0007-39-RECHECK
func TestAC_0007_39_Recheck(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.gh.Offline = true
	w.w.Cloud.Muted = map[string]bool{a.Engine.Membership().QueueRef: true}
	w.setMark("v1.1.0")
	took, ok := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	t.Logf("実際: 知らせが届かないまま止まるまで=%s（%v）", took, ok)
	w.want(ok && a.stopped(), "1 分以内に止まっていません")
}

// AC-0007-40-MARK-PLACE
func TestAC_0007_40_MarkPlace(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	a := w.joined("A", "v1.1.0").boot()
	a.Write(L1, "hello")
	w.run(10 * time.Second)
	w.want(w.mark() == "v1.1.0", "準備：印がありません")
	outside := true
	// 自動アップデートを持たない版（コミット 1e0c895 の internal/replication/application/engine.go）が保管庫を見る絞り方。
	// 一覧：List("e/")・List("f/")・List("b/")・List("d/")・List("l/")・List("r/")。知らせ：f/ と e/ だけ。
	oldPrefixes := []string{"e/", "f/", "b/", "d/", "l/", "r/"}
	for key := range w.w.Cloud.Objects() {
		if key != w.markKey() {
			continue
		}
		for _, p := range oldPrefixes {
			if strings.HasPrefix(key, p) {
				outside = false
			}
		}
	}
	plain := w.w.VaultHasPlain("v1.1.0")
	// 前の版の常駐（停止の口を持たない）を加えて、保管庫の全体と突き合わせる。
	old := w.w.AddDevice("old", pass)
	old.AddItem("a", L1)
	before := w.markWrites()
	w.w.Devices = w.w.Devices[len(w.w.Devices)-1:]
	w.w.Step(time.Minute)
	entries, _ := old.FS.List("/tomonari/entries")
	t.Logf("実際: 印の場所=%s…、平文が見つかった=%v、前の版の記載のファイル=%v、前の版の L1 が届いた=%v", w.markKey()[:6], plain, entries, old.Has(L1, "hello"))
	w.want(outside && !plain, "印の場所か暗号化が違います")
	w.want(len(entries) == 1 && old.Has(L1, "hello") && w.markWrites() == before && w.mark() == "v1.1.0", "前の版が印を写すファイルとして扱いました")
}

// AC-0007-41-MARK-CONDITIONAL
func TestAC_0007_41_MarkConditional(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0", "v1.1.0", "v1.2.0")
	w.setMark("v1.0.0")
	a := w.joined("A", "v1.1.0").boot()
	// PC A が印を読んで、資格を確かめている間に、PC B が印を v1.2.0 にする。
	a.gh.OnList = func() {
		w.setMark("v1.2.0")
		a.gh.OnList = func() { a.gh.Offline = true } // 比べ直した後の様子を見るため、入れ替えには進ませない
	}
	a.tick()
	t.Logf("実際: 印=%s、印を書こうとした回数=%d、PC A=%s（%q）", w.mark(), a.marks, a.u.State(), a.status().Reason)
	w.want(a.marks == 1 && w.mark() == "v1.2.0", "古い版で上書きしました")
	w.want(a.u.State() == domain.Held && a.status().Mark == "v1.2.0", "読み直した印と比べていません")
}

// AC-0007-55-MARK-NOT-SYNCED
func TestAC_0007_55_MarkNotSynced(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	b := w.joined("B", "v1.1.0").boot()
	a.Write(L1, "same")
	w.run(time.Minute)
	writes := w.markWrites()
	a.Offline()
	b.Write(L1, "from-b")
	a.Write(L1, "from-a")
	w.run(10 * time.Second)
	a.Online()
	w.run(30 * time.Second)
	conflicts := a.Engine.Conflicts()
	w.run(25 * time.Hour)
	files := map[string]bool{}
	for _, d := range []string{"/home/u/.claude", "/mnt/c/Users/u/.claude", "/tomonari/entries"} {
		fs, _ := a.FS.List(d)
		for _, f := range fs {
			files[f] = true
		}
	}
	replicas := len(a.Engine.State().Replicas)
	t.Logf("実際: ぶつかり=%d 件（%s）、24 時間の突き合わせの後の印=%s、PC A のファイル=%v、写すファイル=%d", len(conflicts), conflicts[0].Item, w.mark(), files, replicas)
	w.want(len(conflicts) == 1 && conflicts[0].Item == "a", "ぶつかりが a の 1 件ではありません")
	w.want(w.mark() == "v1.1.0" && w.markWrites() == writes && len(files) == 2 && replicas == 2, "印を写すファイルとして扱いました")
}

// AC-0007-56-MARK-UNVERIFIED
func TestAC_0007_56_MarkUnverified(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.2.0")
	a := w.newPC("A", "v1.2.0")
	serr := a.Setup("wrong passphrase")
	jerr := a.Join()
	a.AddItem("a", L1, L2)
	a.boot()
	a.Write(L1, "x")
	w.run(time.Minute)
	_, _, werr := a.Engine.WriteMark([]byte("x"), a.Engine.Mark())
	t.Logf("実際: 合言葉=%v、参加=%v、印=%s、直接書こうとしたとき=%v、L2 に届いた=%v", serr, jerr, w.mark(), werr, a.Has(L2, "x"))
	w.want(serr != nil && jerr != nil && werr != nil && w.mark() == "無し" && !a.Has(L2, "x"), "印を書いたか、同期しました")
}

// AC-0007-54-DIGEST-UNMATCHED-VERSION（印と同じ版の番号でも、値が合わなければ状態に示す。REQ-0007-08）
func TestAC_0007_54_SameNumberUnmatched(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.1.0")
	a.inst.exe[0] ^= 1
	a.bootAs("v1.1.0")
	w.run(5 * time.Second)
	t.Logf("実際: 注意=%q、印を書こうとした回数=%d", a.status().Note, a.marks)
	w.want(strings.HasPrefix(a.status().Note, "GitHub の値と合わない版で動いている") && a.marks == 0 && a.syncs(), "状態に示していないか、同期していません")
}
