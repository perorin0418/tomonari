package infrastructure_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/update/domain"
)

// この中は、保管庫にはつながるのに求める版の印を読み出せないとき・応答が無いとき・送りが長引くときの受入基準です。

var errDenied = errors.New("AccessDenied: 403")

const unread = "求める版の印を保管庫から読み出せない"

func (w *world) now() time.Time { return w.w.Clock.Now() }

// heldUnread は、v1.1.0 で同期していて（印も v1.1.0）、印だけが権限の誤りで読み出せなくなって止めている PC A を作ります。
func heldUnread(t *testing.T) (*world, *pc) {
	t.Helper()
	w, a := synced(t, "v1.1.0")
	a.Trouble.MarkErr = errDenied
	_, ok := w.until(2*time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(a.Trouble.MarkOKAt)
	t.Logf("実際: 直近に読み出せてから止まるまで=%s（%v）", took, ok)
	w.want(ok && took <= time.Minute, "1 分以内に止まっていません")
	return w, a
}

// AC-0007-62-READ-FAIL-HOLD
func TestAC_0007_62_ReadFailHold(t *testing.T) {
	w, a := heldUnread(t)
	b := w.joined("B", "v1.1.0").boot() // ほかの PC は読み出せる
	w.run(5 * time.Second)
	before, _ := a.Read(L1)
	sent := w.configWrites()
	b.Write(L1, "from-b")
	w.run(10 * time.Second)
	w.want(w.configWrites() > sent, "前提：PC B の変更が保管庫に届いていません")
	writes := w.markWrites()
	b.off = true
	now, _ := a.Read(L1)
	stopped := a.stopped()
	err := a.Engine.Restore("a", "")
	out := show(t, a)
	t.Logf("実際: PC A の L1=%q→%q、戻すコマンド=%q、印を書いた回数=%d", before, now, err, w.markWrites()-writes)
	w.want(stopped && now == before && !a.Has(L1, "from-b") && w.markWrites() == writes, "同期を続けたか、印を書きました")
	w.want(strings.HasPrefix(errString(err), "求める版の印を確かめている（"+unread+"）\n"), "コマンドを断っていません")
	w.want(strings.Contains(out, "求める版の印を確かめている（"+unread+"）"), "状態に理由がありません")
}

// AC-0007-63-READ-FAIL-ONCE
func TestAC_0007_63_ReadFailOnce(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	number, gets := a.Engine.Gate().Number, a.Trouble.MarkGets
	a.Trouble.MarkErr = errDenied
	_, failed := w.until(time.Minute, func() bool { return a.Trouble.MarkGets > gets })
	a.Trouble.MarkErr = nil
	held := false
	w.until(2*time.Minute, func() bool { held = held || a.Engine.Gate().Held; return false })
	t.Logf("実際: 1 回だけ失敗した=%v、その後 2 分に止まった=%v、停止の番号=%d→%d", failed, held, number, a.Engine.Gate().Number)
	w.want(failed && !held && a.Engine.Gate().Number == number && a.syncs(), "1 回の誤りで止めました")
}

// AC-0007-64-READ-FAIL-RECOVER
func TestAC_0007_64_ReadFailRecover(t *testing.T) {
	w, a := heldUnread(t)
	a.Write(L1, "while-held")
	w.run(47 * time.Second)
	early := a.Has(L2, "while-held")
	a.Trouble.MarkErr = nil
	resumed, ok := w.until(time.Minute, func() bool { return !a.Engine.Gate().Held })
	arrived, got := w.until(time.Minute, func() bool { return a.Has(L2, "while-held") })
	t.Logf("実際: 止めている間に届いた=%v、読み出せてから再開まで=%s、再開から L2 に届くまで=%s（%v）", early, resumed, arrived, got)
	w.want(!early && ok && resumed <= 15*time.Second && got && arrived <= 5*time.Second, "再開が遅いか、書き換えが届きません")
}

// AC-0007-65-READ-FAIL-RAISED
func TestAC_0007_65_ReadFailRaised(t *testing.T) {
	w, a := heldUnread(t)
	w.publish("v1.2.0")
	w.setMark("v1.2.0")
	a.Write(L1, "while-held")
	w.run(time.Minute)
	before := a.version()
	a.Trouble.MarkErr = nil
	released := false
	took, ok := w.until(time.Minute, func() bool {
		released = released || a.version() == "v1.1.0" && (!a.Engine.Gate().Held || a.Has(L2, "while-held"))
		return a.version() == "v1.2.0"
	})
	t.Logf("実際: 読み出せるまでの版=%s、入れ替わるまで=%s（%v）、入れ替わる前に再開した=%v", before, took, ok, released)
	w.want(before == "v1.1.0" && ok && !released && a.syncs(), "同期を再開したか、入れ替わっていません")
}

// disabledUnread は、自動アップデートを止めて v1.0.0 で同期していて、印（v1.1.0）だけを読み出せない PC A を作ります。
func disabledUnread(t *testing.T) (*world, *pc) {
	t.Helper()
	w := newWorld(t)
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.0.0")
	a.disabled = true
	a.boot()
	w.run(5 * time.Second)
	w.want(a.syncs(), "準備：同期していません")
	a.Trouble.MarkErr = errDenied
	return w, a
}

// AC-0007-66-READ-FAIL-DISABLED
func TestAC_0007_66_ReadFailDisabled(t *testing.T) {
	w, a := disabledUnread(t)
	number, heldFor := a.Engine.Gate().Number, time.Duration(0)
	for i := 0; i < 5; i++ {
		w.until(59500*time.Millisecond, func() bool {
			if a.Engine.Gate().Held {
				heldFor += 500 * time.Millisecond
			}
			return false
		})
	}
	times := a.Engine.Gate().Number - number
	t.Logf("実際: 5 分に停止に入った回数=%d、見回りの後も止まっていた長さ=%s", times, heldFor)
	w.want(times == 1 && heldFor <= time.Second && a.syncs(), "止まり直したか、同期していません")
}

// AC-0007-67-READ-FAIL-WHILE-HELD
func TestAC_0007_67_ReadFailWhileHeld(t *testing.T) {
	w, a := failsWith(t, domain.ErrDigest, func(w *world, _ *pc) { w.files["v1.1.0"] = []byte("tampered") })
	number := a.Engine.Gate().Number
	a.Trouble.MarkErr = errDenied
	w.run(time.Minute)
	refuse, st := errString(rapp.RefuseIfHeld(a.Engine.Store)), a.status()
	t.Logf("実際: 停止の番号=%d→%d、失敗の理由=%q、断る理由=%q", number, a.Engine.Gate().Number, st.Reason, refuse)
	w.want(a.Engine.Gate().Number > number, "前提：読み出せない誤りに気づいていません")
	w.want(a.stopped() && st.Reason == "GitHub の値と合わない" && strings.HasPrefix(refuse, "新しい版への入れ替えを待っている\n"), "理由が変わったか、同期しました")
}

// AC-0007-68-READ-FAIL-WHILE-CONFIRMING
func TestAC_0007_68_ReadFailWhileConfirming(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v9.0.0")
	a.gh.Offline = true
	a.boot()
	w.run(5 * time.Second)
	before := a.status().Reason
	a.Trouble.MarkErr = errDenied
	w.run(time.Minute)
	during := a.status().Reason
	a.gh.Offline = false
	a.Write(L1, "while-held")
	w.run(10 * time.Minute)
	early := !a.Engine.Gate().Held || a.Has(L2, "while-held")
	a.Trouble.MarkErr = nil
	took, ok := w.until(time.Minute, func() bool { return !a.Engine.Gate().Held })
	t.Logf("実際: 理由=%q→%q、GitHub だけつながった 10 分に始めた=%v、読み出せてから始めるまで=%s（%v）、印=%s", before, during, early, took, ok, w.mark())
	w.want(strings.Contains(before, "GitHub") && strings.Contains(during, unread), "待っている理由が違います")
	w.want(!early && ok && w.mark() == "v1.1.0" && a.syncs(), "印を読み出せる前に始めたか、始まらないか、印を上げました")
}

// AC-0007-70-START-READ-FAIL
func TestAC_0007_70_StartReadFail(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.1.0")
	a.Trouble.MarkErr = errDenied
	writes, sent := w.markWrites(), w.configWrites()
	a.boot()
	a.Write(L1, "at-start")
	ran := false
	w.until(time.Minute, func() bool { ran = ran || a.Has(L2, "at-start") || w.configWrites() > sent; return false })
	reason := a.status().Reason
	t.Logf("実際: 読み出せない 1 分に同期した=%v、理由=%q、印を書いた回数=%d", ran, reason, w.markWrites()-writes)
	w.want(!ran && strings.Contains(reason, unread) && w.markWrites() == writes, "同期したか、印を書きました")
	a.Trouble.MarkErr = nil
	w.run(15 * time.Second)
	w.want(a.syncs(), "読み出せるようになっても始まりません")
}

// AC-0007-71-NO-CHECK-WHILE-CONFIRMING
func TestAC_0007_71_NoCheckWhileConfirming(t *testing.T) {
	w, a := heldUnread(t)
	lists := a.gh.Lists
	w.run(40 * time.Minute)
	during := a.gh.Lists - lists
	a.Trouble.MarkErr = nil
	took, ok := w.until(time.Minute, func() bool { return a.gh.Lists > lists })
	w.run(time.Minute)
	t.Logf("実際: 読み出せない 40 分に見に行った回数=%d、読み出せてから見に行くまで=%s（%v）、その後の回数=%d", during, took, ok, a.gh.Lists-lists)
	w.want(during == 0 && ok && took <= 15*time.Second && a.gh.Lists-lists == 1, "確かめている間に見に行ったか、比べ終えても見に行きません")
}

// longSend は、1 つのファイルの送りが終わらないようにして L1 を書き換え、送り始めて 5 秒たったら during を呼びます。
// 止まった（または送りが打ち切られた）時刻が分かるまで進め、during から打ち切りまでの長さを返します。
func (p *pc) longSend(content string, during func()) time.Duration {
	p.w.t.Helper()
	var at time.Time
	p.Trouble.SendTime = 100 * time.Hour
	p.Trouble.OnSend = func(d time.Duration) {
		if d >= 5*time.Second && at.IsZero() {
			at = p.w.now()
			during()
		}
		if d > 10*time.Minute {
			p.Trouble.SendTime = 0 // 打ち切られない：試験を終わらせる
		}
	}
	p.Write(L1, content)
	_, cut := p.w.until(time.Minute, func() bool { return p.Trouble.Cuts > 0 })
	took := p.w.now().Sub(at)
	p.w.t.Logf("実際: 送りの途中で起きてから、送りが打ち切られて見回りが終わるまで=%s（打ち切り=%v）、ログ=%q", took, cut, p.warns)
	p.w.want(cut && took <= time.Minute, "1 分以内に打ち切っていません")
	return took
}

// arrives は、いまの版の新しい PC B を加えて、content が保管庫から届くかを見ます（打ち切った変更が失われていないか）。
func (w *world) arrives(v, content string) bool {
	b := w.joined("B", v).boot()
	took, ok := w.until(2*time.Minute, func() bool { return b.Has(L1, content) })
	w.t.Logf("実際: 打ち切ったファイルが、保管庫からほかの PC に届いた=%v（%s）", ok, took)
	return ok
}

// AC-0007-72-INTERRUPT-RAISED
func TestAC_0007_72_InterruptRaised(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	var at time.Time
	a.longSend("long", func() {
		at = w.now()
		w.publish("v1.1.0")
		w.setMark("v1.1.0")
		a.gh.Offline = true // 入れ替わる前の様子を見る
	})
	_, held := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(at)
	stopped := a.stopped()
	t.Logf("実際: 印が置かれてから止まるまで=%s（%v）", took, held)
	w.want(held && took <= time.Minute && stopped, "1 分以内に止まっていません")
	a.Trouble.SendTime, a.gh.Offline = 0, false
	last, _ := a.Read(L1)
	w.run(11 * time.Minute)
	w.want(a.version() == "v1.1.0" && w.arrives("v1.1.0", last), "入れ替わらないか、打ち切ったファイルが届きません")
}

// AC-0007-78-INTERRUPT-READ-FAIL
func TestAC_0007_78_InterruptReadFail(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	w.run(31 * time.Second)
	a.longSend("long", func() { a.Trouble.MarkErr = errDenied })
	_, held := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(a.Trouble.MarkOKAt)
	t.Logf("実際: 直近に読み出せてから止まるまで=%s（%v）、理由=%q", took, held, a.status().Reason)
	w.want(held && took <= time.Minute && a.stopped() && strings.Contains(a.status().Reason, unread), "1 分以内に止まっていません")
}

// AC-0007-79-INTERRUPT-SAME
func TestAC_0007_79_InterruptSame(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v9.0.0").boot()
	w.run(5 * time.Second)
	w.want(a.syncs(), "準備：同期していません")
	number := a.Engine.Gate().Number
	a.longSend("long", func() {
		w.publish("v1.2.0")
		w.setMark("v1.2.0")
		a.Trouble.SendTime = 90 * time.Second // 送り直しは、打ち切られずに終わる
	})
	_, sent := w.until(2*time.Minute, func() bool { return a.Trouble.SendTime > 0 && w.configWrites() > 1 })
	g := a.Engine.Gate()
	t.Logf("実際: 停止=%v（番号 %d→%d）、送り直せた=%v、打ち切られた回数=%d", g.Held, number, g.Number, sent, a.Trouble.Cuts)
	a.Trouble.SendTime = 0
	w.want(!g.Held && g.Number == number && sent && a.Trouble.Cuts == 1 && w.arrives("v9.0.0", "long"), "止まったか、打ち切ったファイルが届きません")
}

// AC-0007-80-INTERRUPT-NO-ANSWER
func TestAC_0007_80_InterruptNoAnswer(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.longSend("long", func() {
		a.Trouble.MarkHang = true
		w.publish("v1.1.0")
		w.setMark("v1.1.0")
		a.gh.Offline = true
	})
	a.Trouble.SendTime = 0
	took := w.now().Sub(a.Trouble.MarkOKAt)
	sent := w.configWrites()
	w.run(30 * time.Second)
	resent := w.configWrites() - sent
	a.Trouble.MarkHang = false
	w.run(30 * time.Second)
	t.Logf("実際: 直近に読み出せてから打ち切りまで=%s、印を読めない 30 秒と読めた後 30 秒に送った回数=%d・%d、理由=%q", took, resent, w.configWrites()-sent-resent, a.status().Reason)
	w.want(took <= time.Minute, "1 分以内に打ち切っていません")
	w.want(resent == 0 && w.configWrites() == sent && a.Engine.Gate().Held, "印と比べる前に送り直しました")
}

// AC-0007-84-DISABLED-LONG-SEND
func TestAC_0007_84_DisabledLongSend(t *testing.T) {
	w, a := disabledUnread(t)
	number := a.Engine.Gate().Number
	w.run(time.Minute)
	w.want(a.Engine.Gate().Number == number+1 && !a.Engine.Gate().Held, "準備：一度止まって解けていません")
	a.Trouble.SendTime = 40 * time.Second
	before := w.configWrites()
	a.Write(L1, "forty")
	_, sent := w.until(2*time.Minute, func() bool { return w.configWrites() > before })
	t.Logf("実際: 40 秒かかる送りが届いた=%v、打ち切られた回数=%d", sent, a.Trouble.Cuts)
	w.want(sent && a.Trouble.Cuts == 0, "打ち切ったか、届きません")
}

// AC-0007-69-STALE-COMMAND
func TestAC_0007_69_StaleCommand(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.0.0")
	a := w.joined("A", "v1.1.0")
	a.inst.exe = []byte("my own build") // リリースの v1.1.0 と中身が違う
	a.bootAs("v1.1.0")
	w.run(5 * time.Second)
	w.want(a.syncs() && w.mark() == "v1.0.0", "準備：資格の無い版で同期していません")
	b := w.joined("B", "v1.0.0")
	a.off, b.off = true, true
	w.setMark("v1.1.0")
	content, _ := a.Read(L1)
	writes := w.w.Cloud.Writes
	check := a.Engine.PreviewDelete("a")         // 確かめの口
	del := a.Engine.DeleteFile("a", check.Token) // 消す口（確かめの口が返した版の識別を添える）
	for name, err := range map[string]error{
		"戻す（restore）": a.Engine.Restore("a", ""), "別の PC を外す": a.Engine.RemoveOther("B"),
		"参加をやめる（leave）": a.Engine.Leave(true), "選び待ちで選ぶ（choose）": a.ChooseShared("a"),
		"項目の設定ファイルを消す（確かめの口）": deleteRefused(check.Kind, check.Text),
		"項目の設定ファイルを消す（消す口）":   deleteRefused(del.Kind, del.Text),
	} {
		lines := strings.Split(errString(err), "\n")
		t.Logf("実際: %s → %q", name, err)
		w.want(len(lines) == 2 && lines[0] == "求める版の印を確かめている" && strings.Contains(lines[1], "常駐（tomonari daemon）が確かめ終えて同期を始めると使えます"), "%s を断っていません", name)
	}
	t.Logf("実際: 停止=%v、保管庫へ書いた回数=%d、L1 が変わった=%v", a.Engine.Gate().Held, w.w.Cloud.Writes-writes, !a.Has(L1, content))
	w.want(!a.Engine.Gate().Held && w.w.Cloud.Writes == writes && a.Has(L1, content), "断ったのに変えました")
	a.bootAs("v1.1.0")
	w.run(5 * time.Second)
	err := a.Engine.Restore("a", "")
	t.Logf("実際: 常駐が比べ終えた後の戻す=%v（状態=%s）", err, a.u.State())
	w.want(errors.Is(err, rapp.ErrNoBackup), "比べ終えても受け付けません") // 戻せる版が無い、という本来の答えまで進む
	p := a.Engine.PreviewDelete("a")
	t.Logf("実際: 常駐が比べ終えた後の消す操作の確かめ=%s、その後の保管庫の部品=%T", p.Kind, a.Engine.Vault)
	w.want(p.Kind == rapp.DeleteAll && fmt.Sprintf("%T", a.Engine.Vault) == "infrastructure.MemoryVault", "消す操作を受け付けないか、見張りの後に保管庫の部品が元に戻りません")
}

// deleteRefused は、消す操作の答えを、断ったときだけ誤りにします（端末のコマンドが終了コード 1 で終える場面）。
func deleteRefused(kind rapp.DeleteKind, text string) error {
	if kind != rapp.DeleteRefused {
		return nil
	}
	return errors.New(text)
}

// AC-0007-73-STALE-COMMAND-OLDER
func TestAC_0007_73_StaleCommandOlder(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.off = true
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	first := a.Engine.Restore("a", "")
	a.gh.Offline = true
	a.boot()
	w.run(5 * time.Second)
	second := a.Engine.Restore("a", "")
	a.gh.Offline = false
	w.run(11 * time.Minute)
	third := a.Engine.Restore("a", "")
	t.Logf("実際: 常駐が動く前=%q、比べ終えた後=%q、%s に入れ替わった後=%v", first, second, a.version(), third)
	w.want(strings.HasPrefix(errString(first), "求める版の印を確かめている\n") && strings.HasPrefix(errString(second), "新しい版への入れ替えを待っている\n"), "断る理由が違います")
	w.want(a.version() == "v1.1.0" && errors.Is(third, rapp.ErrNoBackup), "入れ替わった後に受け付けません")
}

// AC-0007-74-COMMAND-OFFLINE
func TestAC_0007_74_CommandOffline(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.off = true
	w.setMark("v1.1.0")
	a.Offline()
	err := a.Engine.Leave(true)
	t.Logf("実際: つながらないときに参加をやめる=%v、状態=%s", err, a.Engine.Membership().State)
	w.want(err == nil && a.Engine.Membership().State == "left", "印を理由に断りました")
}

// refusedUnchanged は、消す前の版があるときに戻すコマンドを打ち、断られて何も変わらないことを確かめます。
func refusedUnchanged(t *testing.T, w *world, a *pc, want string) {
	t.Helper()
	writes := w.w.Cloud.Writes
	err := a.Engine.Restore("a", "")
	_, exists := a.Read(L1)
	t.Logf("実際: 戻す=%q、停止=%v、保管庫へ書いた回数=%d、L1 が戻った=%v", err, a.Engine.Gate().Held, w.w.Cloud.Writes-writes, exists)
	w.want(strings.Contains(errString(err), want) && !a.Engine.Gate().Held && w.w.Cloud.Writes == writes && !exists, "断っていないか、何かを変えました")
}

// deleted は、項目 a が消されて、戻せる消す前の版がある PC A を作ります（常駐は止めておく）。
// 置き場所でファイルを消しても、もう消したとはみなさない（INV-0150）ので、消した印と消す前の版は、前の tomonari の版の
// PC が置いた形で保管庫に直接置いて表します（消す操作 FEAT-0017 は CHG-0001 のパート B）。
func deleted(t *testing.T) (*world, *pc) {
	t.Helper()
	w, a := synced(t, "v1.0.0")
	w.want(a.syncs(), "準備：同期していません")
	content, _ := a.Read(L1)
	if err := w.w.PutOldTombstone(a.Device, "a", w.now(), w.now(), content, "old-pc", w.now()); err != nil {
		t.Fatal(err)
	}
	w.run(30 * time.Second)
	w.want(a.Missing(L1) && a.Missing(L2), "準備：消した印が届いていません")
	a.off = true
	return w, a
}

// AC-0007-75-COMMAND-READ-FAIL
func TestAC_0007_75_CommandReadFail(t *testing.T) {
	w, a := deleted(t)
	a.Trouble.MarkErr = errDenied
	refusedUnchanged(t, w, a, "AccessDenied")
	a.Trouble.MarkErr = nil
	err := a.Engine.Restore("a", "")
	t.Logf("実際: 読み出せるようになった後の戻す=%v", err)
	w.want(err == nil, "読み出せても戻せません")
}

// AC-0007-81-COMMAND-NO-ANSWER
func TestAC_0007_81_CommandNoAnswer(t *testing.T) {
	w, a := deleted(t)
	a.Trouble.MarkHang = true
	refusedUnchanged(t, w, a, "保管庫の応答が無い")
}

// AC-0007-76-COMMAND-DISABLED
func TestAC_0007_76_CommandDisabled(t *testing.T) {
	w, a := deleted(t)
	a.disabled = true
	w.setMark("v1.1.0")
	refusedUnchanged(t, w, a, "求める版の印を確かめている\n")
	a.boot()
	w.run(5 * time.Second)
	err := a.Engine.Restore("a", "")
	t.Logf("実際: 同じ引数で常駐が動いた後の戻す=%v、版=%s", err, a.version())
	w.want(err == nil && a.version() == "v1.0.0", "印を読み終えても受け付けません")
}

// AC-0007-77-FORMAT-BACK
func TestAC_0007_77_FormatBack(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	w.putMark(unknownMark)
	w.run(35 * time.Second)
	w.setMark("v1.1.0")
	w.run(35 * time.Second)
	stopped, reason := a.stopped(), a.status().Reason
	w.publish("v1.2.0")
	w.run(31 * time.Minute)
	t.Logf("実際: 読める形に戻った後も止まっている=%v、理由=%q、v1.2.0 が出た後の版=%s", stopped, reason, a.version())
	w.want(stopped && reason == "求める版の印が読めない" && a.version() == "v1.2.0" && a.syncs(), "同期を再開したか、入れ替わりません")
}

// AC-0007-83-DISABLED-START-READ-FAIL
func TestAC_0007_83_DisabledStartReadFail(t *testing.T) {
	w := newWorld(t)
	w.setMark("v1.1.0")
	a := w.joined("A", "v1.0.0")
	a.disabled = true
	a.Trouble.MarkErr = errDenied
	a.boot()
	w.run(5 * time.Second)
	t.Logf("実際: 停止=%v、状態=%s", a.Engine.Gate().Held, a.u.State())
	w.want(!a.Engine.Gate().Held && a.syncs(), "停止が解けないか、同期が始まりません")
}

// REQ-0007-17（コマンドの送りが長引いている途中で印が変わっても、打ち切る。コマンドは自分では停止に入らない）
func TestCommandInterrupted(t *testing.T) {
	w, a := deleted(t)
	a.Trouble.SendTime = 100 * time.Hour
	var at time.Time
	a.Trouble.OnSend = func(d time.Duration) {
		if at.IsZero() {
			at = w.now()
			w.setMark("v1.1.0")
		}
		if d > 10*time.Minute {
			a.Trouble.SendTime = 0
		}
	}
	err := a.Engine.Restore("a", "")
	t.Logf("実際: 印が変わってから %s で戻った。誤り=%v、停止=%v", w.now().Sub(at), err, a.Engine.Gate().Held)
	w.want(a.Trouble.Cuts == 1 && w.now().Sub(at) <= time.Minute && !a.Engine.Gate().Held, "1 分以内に打ち切っていません")
}

// AC-0007-82-ITEM-COMMAND（端末で打つのと同じ入口からは、cmd/tomonari の TestAC_0007_82 で確かめる）
func TestAC_0007_82_ItemCommand(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.off = true
	w.setMark("v1.1.0")
	gets := a.Trouble.MarkGets
	accept := rapp.RefuseIfHeld(a.Engine.Store) // 項目のコマンドが、受け付けるかを決める口
	_, add := a.List.Add("b")
	_, remove := a.List.Remove("b")
	t.Logf("実際: 受け付けるか=%v、足す=%v、外す=%v、印を読んだ回数=%d", accept, add, remove, a.Trouble.MarkGets-gets)
	w.want(accept == nil && add == nil && remove == nil && a.Trouble.MarkGets == gets, "停止していないのに断りました")
}

// REQ-0007-16・REQ-0007-17（参加をやめるコマンドの送りを打ち切っても、送り待ちを捨てず、参加もやめない）
func TestLeaveInterrupted(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	a.Offline()
	a.Write(L1, "queued")
	w.run(5 * time.Second)
	a.off = true
	a.Online()
	a.Trouble.SendTime = 100 * time.Hour
	raised := false
	a.Trouble.OnSend = func(d time.Duration) {
		if !raised {
			raised = true
			w.setMark("v1.1.0")
		}
		if d > 10*time.Minute {
			a.Trouble.SendTime = 0
		}
	}
	err := a.Engine.Leave(true)
	state, queued := a.Engine.Membership().State, a.Engine.QueueLength()
	t.Logf("実際: 誤り=%q、参加の状態=%s、送り待ち=%d、打ち切り=%d", err, state, queued, a.Trouble.Cuts)
	w.want(a.Trouble.Cuts == 1 && strings.HasPrefix(errString(err), "求める版の印を確かめている\n") && state == "joined" && queued == 1, "送り待ちを捨てたか、参加をやめました")
	a.Trouble.SendTime = 0
	a.boot()
	w.run(11 * time.Minute)
	w.want(a.version() == "v1.1.0" && w.arrives("v1.1.0", "queued"), "打ち切った変更が届きません")
}

// REQ-0007-16（印の読み取りのときだけつながらず、すぐにつながっても、印を確かめないまま保管庫へ書かない）
func TestCommandOfflineThenOnline(t *testing.T) {
	w, a := deleted(t)
	w.setMark("v1.1.0")
	a.Trouble.MarkErr = rapp.ErrOffline
	writes := w.w.Cloud.Writes
	err := a.Engine.Restore("a", "")
	_, exists := a.Read(L1)
	t.Logf("実際: 戻す=%q、保管庫へ書いた回数=%d、L1 が戻った=%v", err, w.w.Cloud.Writes-writes, exists)
	w.want(errors.Is(err, rapp.ErrOffline) && w.w.Cloud.Writes == writes && !exists, "確かめないまま書きました")
	a.Trouble.MarkErr = nil
	w.setMark("v1.0.0")
	a.boot()
	w.run(5 * time.Second)
	err = a.Engine.Restore("a", "")
	t.Logf("実際: 確かめられた後の戻す=%v", err)
	w.want(err == nil, "後のコマンドまで、つながらないままです")
}

// REQ-0007-17（見張りが見つけた変わった印を、読み直せなくても、変わったことを忘れずに止める）
func TestFoundMarkKept(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.gh.Offline = true // 入れ替わる前の様子を見る
	raised := false
	a.Trouble.OnMarkRead = func() {
		if raised {
			a.Trouble.MarkErr = errDenied // 見つけた次の読み取りから、読み出せない
		}
	}
	a.longSend("long", func() {
		raised = true
		w.setMark("v1.1.0")
	})
	a.Trouble.SendTime = 0
	sent := w.configWrites()
	w.run(time.Second)
	t.Logf("実際: 打ち切りの後の停止=%v、送り直した回数=%d、理由=%q", a.Engine.Gate().Held, w.configWrites()-sent, a.status().Reason)
	w.want(a.Engine.Gate().Held && w.configWrites() == sent && strings.Contains(a.status().Reason, "求める版の印（v1.1.0）より古い"), "変わったと知りながら同期を続けました")
}

// REQ-0007-17・POL-0141（知らせの設定（SNS）の応答が長引いている間に印が変わっても、1 分以内に止める）
func TestNoticeInterrupted(t *testing.T) {
	w := newWorld(t)
	w.setMark("v1.0.0")
	a := w.joined("A", "v1.0.0")
	a.gh.Offline = true
	a.Trouble.NoticeTime = 100 * time.Hour
	var at time.Time
	a.Trouble.OnSend = func(d time.Duration) {
		if at.IsZero() {
			at = w.now()
			w.setMark("v1.1.0")
		}
		if d > 10*time.Minute {
			a.Trouble.NoticeTime = 0
		}
	}
	a.boot()
	_, held := w.until(time.Minute, func() bool { return !at.IsZero() && a.Engine.Gate().Held })
	took := w.now().Sub(at)
	t.Logf("実際: 印が変わってから止まるまで=%s（%v）、打ち切り=%d", took, held, a.Trouble.Cuts)
	w.want(held && took <= time.Minute && a.Trouble.Cuts == 1 && a.stopped(), "1 分以内に止まっていません")
}

// REQ-0007-15（読み出せずに止めている間に、読み取りの応答が無くなっても、印と比べ終えるまで再開しない）
func TestNoAnswerWhileHeld(t *testing.T) {
	w, a := heldUnread(t)
	a.Trouble.MarkErr, a.Trouble.MarkHang = nil, true
	a.Write(L1, "while-held")
	released := false
	w.until(time.Minute, func() bool { released = released || !a.Engine.Gate().Held || a.Has(L2, "while-held"); return false })
	a.Trouble.MarkHang = false
	_, resumed := w.until(time.Minute, func() bool { return a.Has(L2, "while-held") })
	t.Logf("実際: 応答の無い 1 分に再開した=%v、読み出せた後に再開した=%v", released, resumed)
	w.want(!released && resumed, "印と比べる前に再開したか、再開しません")
}

// REQ-0007-15（長いコマンドを待っていた間に読み出せなくなっていても、直近に読み出せてから 1 分以内に止める）
func TestStaleAfterLongWait(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	a.Trouble.MarkErr = errDenied
	w.w.Clock.Advance(a.Trouble.MarkOKAt.Add(52 * time.Second).Sub(w.now())) // この間、見回りはロックを待っている
	_, held := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(a.Trouble.MarkOKAt)
	t.Logf("実際: 直近に読み出せてから止まるまで=%s（%v）", took, held)
	w.want(held && took <= time.Minute, "1 分以内に止まっていません")
}

// REQ-0007-16（常駐が新しい印を読んでから比べ終えるまでの間に打ったコマンドも断る）
func TestCommandWhileUnsettled(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v9.0.0").boot()
	w.run(5 * time.Second)
	compare := a.Engine.OnMark
	var during error
	a.Engine.OnMark = func(ev rapp.RequiredVersionChanged) {
		during = a.Engine.Restore("a", "")
		compare(ev)
	}
	w.setMark("v1.2.0")
	w.run(35 * time.Second)
	after := a.Engine.Restore("a", "")
	t.Logf("実際: 比べ終える前の戻す=%q、比べ終えた後の戻す=%v", during, after)
	w.want(strings.HasPrefix(errString(during), "求める版の印を確かめている\n") && errors.Is(after, rapp.ErrNoBackup), "比べ終える前に受け付けたか、後も断りました")
}

// REQ-0004（戻す途中でつながりが切れたときに、「戻せる版が無い」と示さない）
func TestRestoreReadCut(t *testing.T) {
	w, a := deleted(t)
	a.Trouble.GetErr = func(key string) error {
		if strings.HasPrefix(key, "b/") {
			return rapp.ErrOffline
		}
		return nil
	}
	err := a.Engine.Restore("a", "")
	t.Logf("実際: 戻す=%v", err)
	w.want(errors.Is(err, rapp.ErrOffline) && !errors.Is(err, rapp.ErrNoBackup), "読めていないだけなのに、版が無いと示しました")
}

// REQ-0007-10（知らない新しい形の印で止まった PC は、起動し直しても、入れ替わるまで再開しない）
func TestFormatBackAfterRestart(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	w.putMark(unknownMark)
	w.run(35 * time.Second)
	w.setMark("v1.1.0")
	a.boot()
	w.run(35 * time.Second)
	stopped, reason := a.stopped(), a.status().Reason
	w.publish("v1.2.0")
	w.run(31 * time.Minute)
	t.Logf("実際: 起動し直した後も止まっている=%v、理由=%q、v1.2.0 が出た後の版=%s", stopped, reason, a.version())
	w.want(stopped && reason == "求める版の印が読めない" && a.version() == "v1.2.0" && a.syncs(), "起動し直して再開したか、入れ替わりません")
}

// INV-0501（入れ替えた版が取り下げられた後は、起動し直しても、その版で印を上げない）
func TestWithdrawnAfterRestart(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.2.0")
	w.run(31 * time.Minute)
	w.want(a.version() == "v1.2.0" && w.mark() == "v1.2.0", "準備：入れ替わっていません")
	w.releases = []domain.Release{release("v1.1.0"), release("v1.0.0")}
	w.run(31 * time.Minute) // 見回りで、一覧から消えたことを知る
	a.off = true
	w.setMark("v1.1.0") // 壊れた印を、ほかの PC が置き直した
	a.boot()
	w.run(time.Minute)
	t.Logf("実際: 起動し直した後の印=%s、注意=%q、同期=%v", w.mark(), a.status().Note, a.syncs())
	w.want(w.mark() == "v1.1.0" && a.syncs(), "取り下げられた版で印を上げました")
}

// E2E-0021（取ってきている間に印を確かめ直しても、比べ終えたらすぐに見に行く）
func TestReconfirmWhileDownloading(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	once := false
	a.gh.OnDownload = func() {
		if once {
			return
		}
		once = true
		a.Trouble.MarkErr = errDenied
		for i := 0; i < 120 && !a.Engine.Gate().Held; i++ {
			w.w.Clock.Advance(500 * time.Millisecond)
			_ = a.Engine.Tick(true)
		}
		a.Trouble.MarkErr = nil
	}
	_, started := w.until(31*time.Minute, func() bool { return once })
	took, ok := w.until(time.Minute, func() bool { return a.version() == "v1.1.0" })
	t.Logf("実際: 取り始めた=%v、確かめ直してから入れ替わるまで=%s（%v）", started, took, ok)
	w.want(started && ok, "次の見回りまで入れ替わりません")
}

// REQ-0007-16（印の書き込みに外れて新しい印を読んだ後も、比べ終えるまでのコマンドを断る）
func TestCommandAfterLostWrite(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0")
	w.setMark("v1.1.0")
	a := w.joined("A", "v9.0.0").boot()
	w.run(5 * time.Second)
	stale := a.Engine.Mark()
	w.setMark("v1.2.0")
	_, written, werr := a.Engine.WriteMark([]byte("x"), stale)
	during := a.Engine.Restore("a", "")
	w.run(time.Second)
	after := a.Engine.Restore("a", "")
	t.Logf("実際: 書けた=%v（%v）、比べ終える前の戻す=%q、比べ終えた後の戻す=%v", written, werr, during, after)
	w.want(!written && werr == nil && strings.HasPrefix(errString(during), "求める版の印を確かめている\n") && errors.Is(after, rapp.ErrNoBackup), "比べ終える前に受け付けたか、後も断りました")
}

// REQ-0007-17（長いコマンドを待っていた後に長い送りが続いても、直近に読み出せてから 1 分以内に打ち切る）
func TestStaleThenLongSend(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	a.Trouble.MarkErr = errDenied
	a.Write(L1, "long")
	a.Trouble.SendTime = 100 * time.Hour
	a.Trouble.OnSend = func(d time.Duration) {
		if d > 10*time.Minute {
			a.Trouble.SendTime = 0
		}
	}
	w.w.Clock.Advance(a.Trouble.MarkOKAt.Add(46 * time.Second).Sub(w.now()))
	_, held := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(a.Trouble.MarkOKAt)
	t.Logf("実際: 直近に読み出せてから止まるまで=%s（%v）、打ち切り=%d", took, held, a.Trouble.Cuts)
	w.want(held && took <= time.Minute && a.Trouble.Cuts == 1, "1 分以内に止まっていません")
}

// REQ-0007-10（ほかの理由で止まっている間に読んだ、知らない新しい形の印も、起動し直しても忘れない）
func TestFormatSeenWhileHeld(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	a.gh.Offline = true
	w.setMark("v1.2.0")
	w.run(35 * time.Second)
	w.putMark(unknownMark)
	w.run(35 * time.Second)
	w.setMark("v1.1.0")
	a.boot()
	w.run(35 * time.Second)
	t.Logf("実際: 起動し直した後の状態=%s、理由=%q", a.u.State(), a.status().Reason)
	w.want(a.stopped() && a.status().Reason == "求める版の印が読めない", "起動し直して再開しました")
}

// INV-0501（取り下げた版が同じ中身でまた公開されたら、資格を確かめ直す）
func TestRepublished(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	keep := w.releases
	w.releases = nil
	w.run(31 * time.Minute)
	gone := a.status().Note
	w.releases = keep
	if len(w.releases) == 0 {
		w.publish("v1.0.0")
	}
	w.run(31 * time.Minute)
	t.Logf("実際: 取り下げの間の注意=%q、公開し直した後の注意=%q", gone, a.status().Note)
	w.want(gone != "" && a.status().Note == "", "公開し直しても、リリースに無い版のままです")
}

// folderSend は、フォルダーの項目を同期している PC で、中のファイルの送りを終わらせず、送り始めて 5 秒たったら during を呼びます。
func (p *pc) folderSend(during func()) time.Duration {
	p.w.t.Helper()
	p.FS.Mkdir("/home/u/skills")
	p.AddFolder("skills", "/home/u/skills")
	p.Write("/home/u/skills/a.md", "a")
	p.w.run(20 * time.Second)
	var at time.Time
	p.Trouble.Latency = func(op, key string) time.Duration {
		if op == "put" && strings.HasPrefix(key, "m/") {
			return 10 * time.Minute
		}
		return 0
	}
	p.Trouble.OnWait = func(_, _ string, d time.Duration) { // 本物の常駐と同じく、送っている間も見回りと自動アップデートが動く
		if d >= 5*time.Second && at.IsZero() {
			at = p.w.now()
			during()
		}
		p.stepAside()
	}
	p.Write("/home/u/skills/a.md", "long")
	_, cut := p.w.until(time.Minute, func() bool { return p.Trouble.Cuts > 0 })
	took := p.w.now().Sub(at)
	p.w.t.Logf("実際: 中のファイルの送りの途中で起きてから、打ち切るまで=%s（打ち切り=%v）", took, cut)
	p.w.want(cut && !at.IsZero() && took <= time.Minute, "1 分以内に打ち切っていません")
	return took
}

// REQ-0007-17：フォルダーの項目の中のファイルを送っている途中でも、印が上がったら 1 分以内に止まり、入れ替わった後に届く。
func TestFolderSendRaised(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	var at time.Time
	a.folderSend(func() {
		at = w.now()
		w.publish("v1.1.0")
		w.setMark("v1.1.0")
		a.gh.Offline = true
	})
	_, held := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(at)
	stopped := a.stopped()
	a.Trouble.Latency, a.gh.Offline = nil, false
	w.run(11 * time.Minute)
	left := a.Folder("skills").Left
	t.Logf("実際: 印が置かれてから止まるまで=%s（%v）、入れ替わった版=%s、届け残り=%d", took, held, a.version(), left)
	w.want(held && took <= time.Minute && stopped && a.version() == "v1.1.0" && left == 0, "止まらないか、入れ替わらないか、届きません")
}

// REQ-0007-17：フォルダーの項目の中のファイルを送っている途中で印を読めなくなっても、1 分以内に止まる。
func TestFolderSendMarkUnread(t *testing.T) {
	w, a := synced(t, "v1.1.0")
	w.run(31 * time.Second)
	a.folderSend(func() { a.Trouble.MarkErr = errDenied })
	_, held := w.until(time.Minute, func() bool { return a.Engine.Gate().Held })
	took := w.now().Sub(a.Trouble.MarkOKAt)
	t.Logf("実際: 直近に読み出せてから止まるまで=%s（%v）、理由=%q", took, held, a.status().Reason)
	w.want(held && took <= time.Minute && a.stopped() && strings.Contains(a.status().Reason, unread), "1 分以内に止まっていません")
}

// AC-0007-69-STALE-COMMAND（補助：消す操作がロックの外で保管庫とやり取りしている間に、ほかの PC が印を上げたら、
// 印の見張りがやり取りを打ち切り、消した印を置かずに断る。REQ-0007-17）
func TestAC_0007_69_DeleteCutByMark(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.run(5 * time.Second)
	w.want(a.syncs(), "準備：同期していません")
	content, _ := a.Read(L1)
	p := a.Engine.PreviewDelete("a")
	w.want(p.Ask, "準備：確かめの口が「消す」と答えません（%s）", p.Text)
	a.Trouble.SendOnly = "b/" // 消す前の版の送りが長引く
	a.Trouble.SendTime = 100 * time.Hour
	var at time.Time
	a.Trouble.OnSend = func(d time.Duration) {
		if d >= 5*time.Second && at.IsZero() {
			at = w.now()
			w.publish("v1.1.0")
			w.setMark("v1.1.0") // ほかの PC が印を上げる
		}
		if d > 10*time.Minute {
			a.Trouble.SendTime = 0 // 打ち切られない：試験を終わらせる
		}
	}
	ans := a.Engine.DeleteFile("a", p.Token)
	a.Trouble.SendTime, a.Trouble.OnSend, a.Trouble.SendOnly = 0, nil, ""
	took := w.now().Sub(at)
	t.Logf("実際: 答え=%s %q、印が変わってから打ち切るまで=%s、打ち切り=%d、L1=%v", ans.Kind, ans.Text, took, a.Trouble.Cuts, a.Has(L1, content))
	w.want(ans.Refused && a.Trouble.Cuts > 0 && took <= time.Minute, "印が変わってもやり取りを打ち切らないか、断りません")
	w.want(a.Has(L1, content) && countB(w) == 0, "置き場所が変わったか、消す前の版が残りました")
}

func countB(w *world) int {
	n := 0
	for k := range w.w.Cloud.Objects() {
		if strings.HasPrefix(k, "b/") {
			n++
		}
	}
	return n
}
