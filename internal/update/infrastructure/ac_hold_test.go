package infrastructure_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/update/domain"
	upres "github.com/perorin0418/tomonari/internal/update/presentation"
)

// AC-0007-57-NO-RELEASE-AT-MARK・AC-0007-58-NO-RELEASE-MARK-UP
func TestAC_0007_57_58_NoReleaseAtMark(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	w.setMark("v1.2.0")
	w.run(31 * time.Minute)
	s := a.status()
	t.Logf("実際: 版=%s、理由=%q、通知=%v、失敗の記録=%v", a.version(), s.Reason, a.notes.Bodies, a.mem.m.Failed)
	w.want(s.Reason == "印の版以上のリリースが無い" && a.notes.Count() == 1 && a.mem.m.Failed == nil && a.version() == "v1.0.0", "状態か通知が違います")
	a.boot()
	w.run(31 * time.Minute)
	t.Logf("実際: 起動し直した後の理由=%q、通知=%d", a.status().Reason, a.notes.Count())
	w.want(a.notes.Count() == 1 && a.stopped(), "2 回目の通知を出したか、同期しました")
	w.setMark("v1.3.0")
	w.run(31 * time.Minute)
	t.Logf("実際: 印が v1.3.0 に上がった後の通知=%v", a.notes.Bodies)
	w.want(a.notes.Count() == 2 && strings.Contains(a.notes.Bodies[1], "v1.3.0"), "v1.3.0 について 1 回通知していません")
}

// AC-0007-13-HOLD-OLDER
func TestAC_0007_13_HoldOlder(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	a.gh.Cut, a.gh.Offline = false, true // 入れ替わる前の様子を見るため、GitHub につながらなくしておく
	w.setMark("v1.1.0")
	took, ok := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	t.Logf("実際: 印が上がってから止まるまで=%s（%v）、通知=%d", took, ok, a.notes.Count())
	w.want(ok && a.stopped() && a.notes.Count() == 0, "止まっていないか、通知しました")
	a.gh.Offline = false
	w.run(11 * time.Minute)
	t.Logf("実際: 版=%s、通知=%d", a.version(), a.notes.Count())
	w.want(a.version() == "v1.1.0" && a.notes.Count() == 0 && a.syncs(), "v1.1.0 への入れ替えに進んでいません")
}

// heldOlder は、印 v1.1.0 より古い v1.0.0 で止めていて、GitHub につながらない PC A を作ります。
func heldOlder(t *testing.T) (*world, *pc) {
	t.Helper()
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	a.gh.Offline = true
	w.setMark("v1.1.0")
	w.run(35 * time.Second)
	w.want(a.u.State() == domain.Held, "準備：止まっていません")
	return w, a
}

// AC-0007-14-HOLD-REFUSE
func TestAC_0007_14_HoldRefuse(t *testing.T) {
	w, a := heldOlder(t)
	refused := map[string]error{
		"項目を足す（item add）":     rapp.RefuseIfHeld(a.Engine.Store),
		"戻す（restore）":         a.Engine.Restore("a"),
		"別の PC を外す":           a.Engine.RemoveOther("B"),
		"参加をやめる（leave）":       a.Engine.Leave(true),
		"ぶつかりの選んだ結果（resolve）": a.ResolveEmpty(),
	}
	for name, err := range refused {
		t.Logf("実際: %s → %q", name, err)
		lines := strings.Split(errString(err), "\n")
		w.want(len(lines) == 2 && lines[0] == "新しい版への入れ替えを待っている" && strings.Contains(lines[1], "tomonari status"), "%s を、理由を示して断っていません", name)
	}
	out := show(t, a)
	w.want(strings.Contains(out, "入れ替え待ちで止めている"), "状態を見られません")
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// show は、状態を見るコマンドの「自動アップデート」の欄です。
func show(t *testing.T, p *pc) string {
	t.Helper()
	var b bytes.Buffer
	c := upres.CLI{Store: p.mem, Alive: func() bool { return !p.off }, Version: p.version(), Out: &b}
	if err := c.Status(); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 状態の表示=\n%s", b.String())
	return b.String()
}

// AC-0007-15-HOLD-LOCAL
func TestAC_0007_15_HoldLocal(t *testing.T) {
	w, a := heldOlder(t)
	before := w.configWrites()
	a.Write(L1, "while-held")
	w.run(time.Minute)
	w.want(!a.Has(L2, "while-held"), "止めている間に写りました")
	a.gh.Offline = false
	w.until(11*time.Minute, func() bool { return a.boots == 2 })
	local, ok1 := w.until(5*time.Second, func() bool { return a.Has(L2, "while-held") })
	vault, ok2 := w.until(time.Minute, func() bool { return w.configWrites() > before })
	t.Logf("実際: 起動し直してから L2 に届くまで=%s（%v）、保管庫に届くまで=%s（%v）、版=%s", local, ok1, local+vault, ok2, a.version())
	w.want(ok1 && ok2 && a.version() == "v1.1.0", "起動し直した後に届いていません")
}

// AC-0007-49-HOLD-JOIN-ALLOWED
func TestAC_0007_49_HoldJoinAllowed(t *testing.T) {
	w, a := heldOlder(t)
	leave := a.Engine.Leave(false)
	setup := a.Setup(pass)
	join := a.Join()
	t.Logf("実際: やめる=%q、合言葉=%v、加える=%q、参加=%s", leave, setup, join, a.Engine.Membership().State)
	w.want(errors.Is(leave, errHeld(a)) && strings.HasPrefix(leave.Error(), "新しい版への入れ替えを待っている"), "やめるコマンドを断っていません")
	w.want(setup == nil && join != nil && strings.Contains(join.Error(), "もう加わっています") && !strings.Contains(join.Error(), "待っている"), "加えるコマンドを断りました")
	w.want(string(a.Engine.Membership().State) == "joined", "参加の状態が変わりました")
}

func errHeld(p *pc) error { return errors.Unwrap(rapp.RefuseIfHeld(p.Engine.Store)) }

// manual は、リリースの v1.1.0 を手で入れ、印が v1.0.0 の PC A を作ります（まだ動かしていない）。
func manual(t *testing.T) (*world, *pc) {
	w := newWorld(t)
	w.publish("v1.0.0", "v1.1.0")
	w.setMark("v1.0.0")
	return w, w.joined("A", "v1.1.0")
}

// AC-0007-18-CONFIRM-OFFLINE-GITHUB
func TestAC_0007_18_ConfirmOfflineGitHub(t *testing.T) {
	w, a := manual(t)
	a.gh.Offline = true
	a.boot()
	w.want(a.stopped(), "確かめる前に同期しました")
	w.want(a.status().Reason == "求める版の印を確かめている（GitHub につながらない）", "理由が違います：%q", a.status().Reason)
	w.run(20 * time.Minute)
	lists := a.gh.Lists
	a.gh.Offline = false
	w.run(10 * time.Minute)
	t.Logf("実際: 20 分間に見に行った回数=%d、つながった後の印=%s、状態=%s", lists, w.mark(), a.u.State())
	w.want(lists == 3 && w.mark() == "v1.1.0" && a.syncs(), "10 分ごとにやり直していないか、同期を始めていません")
}

// AC-0007-59-RATE-LIMIT-CONFIRMING
func TestAC_0007_59_RateLimitConfirming(t *testing.T) {
	w, a := manual(t)
	a.gh.Limited = true
	a.boot()
	w.want(a.stopped(), "確かめる前に同期しました")
	w.want(a.status().Reason == "求める版の印を確かめている（GitHub が問い合わせを断っている）", "理由が違います：%q", a.status().Reason)
	a.gh.Limited = false
	w.run(9 * time.Minute)
	before := a.gh.Lists
	w.run(time.Minute)
	t.Logf("実際: 10 分たつ前に見に行った回数=%d、10 分後の状態=%s、印=%s、通知=%d", before, a.u.State(), w.mark(), a.notes.Count())
	w.want(before == 1 && w.mark() == "v1.1.0" && a.notes.Count() == 0 && a.syncs(), "10 分後にやり直していません")
}

// AC-0007-19-CONFIRM-OFFLINE-VAULT
func TestAC_0007_19_ConfirmOfflineVault(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	a.gh.OnList = func() { a.gh.OnList = nil }
	for a.inst.Restarts == 0 { // 入れ替えて起動し直すところで、保管庫につながらなくなる
		w.w.Clock.Advance(10 * time.Second)
		if err := a.Engine.Tick(true); err != nil {
			t.Fatal(err)
		}
		a.u.Step()
	}
	a.Offline()
	a.boot()
	w.want(a.stopped(), "印を置く前に写しました")
	w.want(a.status().Reason == "求める版の印を確かめている（保管庫につながらない）", "理由が違います：%q", a.status().Reason)
	first := a.marks
	w.run(20 * time.Minute)
	retried := a.marks - first
	a.Write(L1, "while-offline")
	w.run(5 * time.Second)
	a.Online()
	_, raised := w.until(time.Minute, func() bool { return w.mark() == "v1.1.0" })
	took, ok := w.until(5*time.Second, func() bool { return a.Has(L2, "while-offline") })
	t.Logf("実際: 初めに書こうとした回数=%d、20 分間にやり直した回数=%d、印を上げた=%v、L2 に届くまで=%s（%v）", first, retried, raised, took, ok)
	w.want(first == 1 && retried == 2 && raised && ok, "やり直していないか、再開していません")
}

// AC-0007-20-CONFIRM-RECONNECT
func TestAC_0007_20_ConfirmReconnect(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	a.Offline()
	a.Write(L1, "queued")
	w.run(10 * time.Second)
	w.want(a.Engine.QueueLength() == 1, "準備：送り待ちがありません")
	a.Online()
	gate := a.Engine.Gate().Number
	before := w.configWrites()
	onMark, sentAtMark := a.Engine.OnMark, -1
	a.Engine.OnMark = func(ev rapp.RequiredVersionChanged) {
		if sentAtMark < 0 {
			sentAtMark = w.configWrites() - before
		}
		onMark(ev)
	}
	w.run(500 * time.Millisecond)
	reread := a.Engine.Gate().Number > gate
	w.want(sentAtMark == 0, "印を確かめる前に、送り待ちを送りました")
	_, ok := w.until(time.Minute, func() bool { return w.configWrites() > before })
	t.Logf("実際: つながり直して停止に入り印を読み直した=%v、送り待ちが届いた=%v、状態=%s", reread, ok, a.u.State())
	w.want(reread && ok && a.u.State() == domain.Running && a.syncs(), "同期を続けていません")
}

// AC-0007-51-RECONNECT-OLDER
func TestAC_0007_51_ReconnectOlder(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	a.Offline()
	a.Write(L1, "queued")
	w.run(10 * time.Second)
	w.setMark("v1.1.0")
	a.gh.Cut = false
	sent := w.configWrites()
	sentByOld := false
	a.gh.OnList = func() { sentByOld = sentByOld || a.version() == "v1.0.0" && w.configWrites() > sent }
	a.Online()
	w.run(30 * time.Second)
	t.Logf("実際: 古い版が送り待ちを送った=%v、版=%s、送った回数=%d", sentByOld, a.version(), w.configWrites()-sent)
	w.want(!sentByOld && a.version() == "v1.1.0", "止めずに送ったか、入れ替わっていません")
}

// AC-0007-21-CONFIRM-JOIN
func TestAC_0007_21_ConfirmJoin(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0", "v1.1.0")
	w.setMark("v1.1.0")
	a := w.newPC("A", "v1.0.0")
	a.gh.Offline = true
	if err := errors.Join(a.Setup(pass), a.Join()); err != nil {
		t.Fatal(err)
	}
	a.AddItem("a", L1, L2)
	held := a.Engine.Gate()
	a.boot()
	w.want(held.Held && a.stopped(), "加わった直後に同期を始めました")
	a.gh.Offline = false
	w.run(10 * time.Minute)
	t.Logf("実際: 加わった直後の停止=%+v、版=%s", held, a.version())
	w.want(a.version() == "v1.1.0", "v1.1.0 への入れ替えに進んでいません")
}

// AC-0007-50-START-OLDER
func TestAC_0007_50_StartOlder(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0", "v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.0.0")
	a.Write(L1, "before-start")
	w.run(2 * time.Second)
	wroteAsOld := false
	a.gh.OnList = func() {
		wroteAsOld = wroteAsOld || a.version() == "v1.0.0" && (a.Has(L2, "before-start") || w.configWrites() > 0)
	}
	a.boot()
	w.run(10 * time.Second)
	t.Logf("実際: 古い版が写した=%v、版=%s", wroteAsOld, a.version())
	w.want(!wroteAsOld && a.version() == "v1.1.0", "同期を始めたか、入れ替わっていません")
}

// AC-0007-52-START-OFFLINE-LAST-MARK
func TestAC_0007_52_StartOfflineLastMark(t *testing.T) {
	w, a := heldOlder(t)
	a.Offline()
	a.boot()
	w.want(a.stopped() && a.u.State() == domain.Held && a.status().Mark == "v1.1.0", "最後に読んだ印と比べて止めていません")
}

// AC-0007-22-STALE-RELEASE-REQUEST
func TestAC_0007_22_StaleReleaseRequest(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	stale := a.Engine.Gate().Number // 停止を解く頼みを出した直後（まだ届いていない）
	a.gh.Offline = true
	a.Offline()
	a.Write(L1, "queued")
	w.run(10 * time.Second)
	w.setMark("v1.1.0")
	sent := w.configWrites()
	a.Online()
	// 印を読み直して比べ終えるまでの間に、前の頼みが遅れて届く。
	onMark := a.Engine.OnMark
	var afterStale bool
	a.Engine.OnMark = func(ev rapp.RequiredVersionChanged) {
		if err := a.Engine.RequestRelease(stale); err != nil {
			t.Fatal(err)
		}
		afterStale = a.Engine.Gate().Held
		onMark(ev)
	}
	w.run(10 * time.Second)
	t.Logf("実際: 古い頼みの後も停止=%v、送った回数=%d、状態=%s", afterStale, w.configWrites()-sent, a.u.State())
	w.want(afterStale && w.configWrites() == sent && a.Engine.Gate().Held, "古い頼みで停止が解けました")
}

// AC-0007-42-STATUS
func TestAC_0007_42_Status(t *testing.T) {
	_, a := heldOlder(t)
	out := show(t, a)
	for _, s := range []string{"今の版: v1.0.0", "求める版の印: v1.1.0", "進み具合: 入れ替え待ちで止めている", "止めている理由: 求める版の印（v1.1.0）より古い"} {
		if !strings.Contains(out, s) {
			t.Fatalf("%q がありません", s)
		}
	}
}

// AC-0007-43-STATUS-FAIL-REASON
func TestAC_0007_43_StatusFailReason(t *testing.T) {
	w, a := failsWith(t, domain.ErrDigest, func(w *world, _ *pc) { w.files["v1.1.0"] = []byte("tampered") })
	a.Offline()
	w.run(30 * time.Second)
	a.Online()
	w.run(5 * time.Second)
	refuse := rapp.RefuseIfHeld(a.Engine.Store)
	out := show(t, a)
	t.Logf("実際: 断る理由=%q", refuse)
	w.want(strings.HasPrefix(errString(refuse), "新しい版への入れ替えを待っている\n") && strings.Contains(out, "止めている理由: GitHub の値と合わない"), "理由がすり替わりました")
}

// AC-0007-21-CONFIRM-JOIN（常駐が動いたまま、別のプロセスのコマンドがやめて加え直した）
func TestAC_0007_21_RejoinWhileDaemonRuns(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	path := filepath.Join(t.TempDir(), "state.json")
	a.Engine.Store = &rinfra.StateFile{Path: path}
	if err := a.Engine.Store.Save(a.Engine.State()); err != nil {
		t.Fatal(err)
	}
	d := a.Engine // コマンドは、同じ PC の中の覚えを読む別の部品として動く
	cmd := &rapp.Engine{
		Vault: d.Vault, Notices: d.Notices, Cipher: d.Cipher, FS: d.FS, Clock: d.Clock,
		Store: &rinfra.StateFile{Path: path}, Events: d.Events, Items: d.Items, EntryDir: d.EntryDir, Autostart: d.Autostart, Every: d.Every, HoldForUpdate: true,
	}
	if err := errors.Join(cmd.Leave(true), cmd.Join("A")); err != nil {
		t.Fatal(err)
	}
	held := a.Engine.Gate().Held
	took, ok := w.until(time.Minute, func() bool { return !a.Engine.Gate().Held })
	t.Logf("実際: 加え直した直後の停止=%v、常駐が確かめて解くまで=%s（%v）", held, took, ok)
	w.want(held && ok && a.u.State() == domain.Running, "常駐が停止に気づかず、止まったままです")
}

// AC-0007-13-HOLD-OLDER（取り込みと、保管庫への片付け・一覧の時刻の書き込みも止める）
func TestAC_0007_13_HoldStopsPullAndHousekeeping(t *testing.T) {
	w, a := heldOlder(t)
	b := w.joined("B", "v1.0.0")
	b.disabled = true // 自動アップデートを止めた PC は、止まらずに送る
	b.boot()
	b.Write(L1, "from-b")
	_, sent := w.until(time.Minute, func() bool { return b.Has(L2, "from-b") && w.configWrites() > 0 })
	w.run(time.Minute)
	pulled := a.Has(L1, "from-b") || a.Has(L2, "from-b")
	b.off = true
	writes := w.w.Cloud.Writes
	w.run(25 * time.Hour)
	t.Logf("実際: PC B は送った=%v、PC A が取り込んだ=%v、25 時間に PC A が保管庫へ書いた・消した回数=%d", sent, pulled, w.w.Cloud.Writes-writes)
	w.want(sent && !pulled && w.w.Cloud.Writes == writes, "停止のあいだに、取り込むか保管庫へ書きました")
}
