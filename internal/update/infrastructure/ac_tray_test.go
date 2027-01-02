package infrastructure_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	dapp "github.com/perorin0418/tomonari/internal/desktop/application"
	ddomain "github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	uapp "github.com/perorin0418/tomonari/internal/update/application"
	udomain "github.com/perorin0418/tomonari/internal/update/domain"
	upres "github.com/perorin0418/tomonari/internal/update/presentation"
)

// ここは、トレイ（desktop）・写し・自動アップデートを、1 つの常駐として動かして確かめるテストです（cmd/tomonari の組み立てと同じつなぎ方）。

type trayIcon struct {
	icon  ddomain.TrayIcon
	shown bool
}

func (i *trayIcon) Show(icon ddomain.TrayIcon, _ string) { i.icon, i.shown = icon, true }
func (i *trayIcon) Hide()                                { i.shown = false }
func (i *trayIcon) Open(dapp.Page) error                 { return nil }
func (i *trayIcon) Close()                               {}

type tray struct {
	*dapp.Tray
	*trayIcon
	p *pc
}

func (p *pc) withTray() *tray {
	icon := &trayIcon{}
	desk := &dapp.Desk{Engine: p.Engine, Vault: p.Vault, Items: p.List, Update: func() uapp.Status { return p.u.Status() }, Sleep: p.w.run,
		Hostname: func() (string, error) { return p.Name, nil }}
	p.Vault.Engine = p.Engine
	t := &tray{Tray: &dapp.Tray{Desk: desk, Icon: icon, Window: icon, Notify: p.notes.Notify, OnErr: func(err error) { p.w.t.Error(err) }}, trayIcon: icon, p: p}
	p.Engine.DaemonRunning = func() bool { return true }
	p.Engine.OnHealth = t.OnHealth
	if err := t.Start(); err != nil {
		p.w.t.Fatal(err)
	}
	return t
}

func (t *tray) menu() string { return strings.Join(t.Menu().Lines, " / ") }

func (t *tray) call(op, args string) map[string]any {
	t.p.w.t.Helper()
	var out map[string]any
	s := t.Desk.Handle(dapp.Origin+"/", fmt.Sprintf(`{"id":1,"op":%q,"args":%s}`, op, args))
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.p.w.t.Fatalf("画面への答えを読めません：%q", s)
	}
	return out
}

func (t *tray) do(op, args string) any {
	t.p.w.t.Helper()
	r := t.call(op, args)
	if r["ok"] != true {
		t.p.w.t.Fatalf("画面の %s が断られました：%v", op, r["error"])
	}
	return r["data"]
}

// AC-0010-11-HELD-CONFIRMING
func TestAC_0010_11_HeldConfirming(t *testing.T) {
	menus := map[string]string{}
	{ // 求める版の印を確かめている途中：動き出したが、まだ保管庫とやり取りできていない
		w := newWorld(t)
		w.publish("v1.0.0")
		p := w.joined("A", "v1.0.0").boot()
		p.gh.Offline = true
		tr := p.withTray()
		w.run(2 * time.Second)
		menus["確かめている"] = tr.menu()
	}
	{ // 印より古い：新しい版をまだ取ってこられていない
		w, p := synced(t, "v1.0.0")
		tr := p.withTray()
		p.gh.Offline = true
		w.setMark("v1.2.0")
		w.run(time.Minute)
		menus["待っている"] = tr.menu()
	}
	{ // 入れ替えに失敗
		w, p := synced(t, "v1.0.0")
		tr := p.withTray()
		w.publish("v1.2.0")
		w.edit("v1.2.0", func(r *udomain.Release) { r.Assets[0].Digest = "sha256:" + strings.Repeat("0", 64) })
		w.setMark("v1.2.0")
		w.run(time.Minute)
		menus["失敗した"] = tr.menu()
	}
	for k, m := range menus {
		t.Logf("実際: %s停止のメニュー=%q", k, m)
	}
	const wait = "新しい版への入れ替えを待っている"
	want := strings.Contains(menus["確かめている"], "求める版の印を確かめている") && !strings.Contains(menus["確かめている"], wait) &&
		strings.Contains(menus["待っている"], wait) && !strings.Contains(menus["待っている"], "失敗") &&
		strings.Contains(menus["失敗した"], wait) && strings.Contains(menus["失敗した"], "v1.2.0 への入れ替えに失敗：GitHub の値と合わない")
	if !want {
		t.Fatal("3 つの停止を見分けられません")
	}
}

// AC-0010-15-LEAVE-TERMINAL
func TestAC_0010_15_LeaveTerminal(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	tr := p.withTray()
	w.run(5 * time.Second)
	was := tr.icon
	if err := w.w.Terminal(p.Device).Engine.Leave(false); err != nil {
		t.Fatal(err)
	}
	took, ok := w.until(time.Minute, func() bool { return tr.icon == ddomain.IconNotJoined })
	stopped := p.stopped()
	w.publish("v1.1.0")
	lists := p.gh.Lists
	w.run(2 * time.Hour)
	t.Logf("実際: %s → %s まで=%s（%v）、進み具合=%s、GitHub を見に行った回数=%d、版=%s、トレイ=%v（%s）", was, tr.icon, took, ok, p.status().Progress, p.gh.Lists-lists, p.version(), tr.shown, tr.State())
	w.want(was == ddomain.IconOK && ok && stopped && p.status().Progress == uapp.NotJoinedProgress && p.gh.Lists == lists && p.version() == "v1.0.0", "同期か自動アップデートが止まりません")
	w.want(tr.shown && tr.State() == ddomain.Running, "トレイが残っていません")
}

// AC-0010-17-QUIT-REPLACING
func TestAC_0010_17_QuitReplacing(t *testing.T) {
	for _, fail := range []bool{false, true} {
		w, p := synced(t, "v1.0.0")
		tr := p.withTray()
		w.publish("v1.1.0")
		w.setMark("v1.1.0")
		w.run(3 * time.Second)
		if p.version() == "v1.1.0" {
			// 印が上がるとすぐ入れ替わるので、入れ替えの途中で止めるために、起動し直しの頼みを遅らせて作り直す。
			w, p = synced(t, "v1.0.0")
			tr = p.withTray()
		}
		inside, resume := make(chan struct{}), make(chan struct{})
		p.inst.OnRestart = func() error {
			close(inside)
			<-resume
			if fail {
				return errDenied
			}
			return nil
		}
		w.publish("v1.1.0")
		ctx, cancel := context.WithCancel(context.Background())
		ended := make(chan error, 1)
		go func() {
			ended <- p.u.Run(ctx, func(ctx context.Context) error { <-ctx.Done(); return nil })
		}()
		w.w.Clock.Advance(uapp.CheckInterval)
		<-inside
		quit := make(chan struct{})
		go func() {
			tr.Quit(func() { cancel(); <-ended })
			close(quit)
		}()
		early := false
		select {
		case <-quit:
			early = true
		case <-time.After(700 * time.Millisecond):
		}
		iconWhile := tr.State()
		close(resume)
		<-quit
		t.Logf("実際: 起動し直しの失敗=%v、済む前に終わった=%v（その間の状態=%s）、終わった後の実行ファイル=%q・.old=%q、状態=%s、アイコン=%v", fail, early, iconWhile, p.inst.exe, p.inst.old, tr.State(), tr.shown)
		want := "v1.1.0"
		if fail {
			want = "v1.0.0"
		}
		w.want(!early && tr.State() == ddomain.Exited && !tr.shown && len(p.inst.exe) > 0 && versionOf(p.inst.exe) == want, "入れ替えが済む前に終わったか、実行ファイルがありません")
	}
}

// AC-0010-27-UPDATE-VIEW
func TestAC_0010_27_UpdateView(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	tr := p.withTray()
	w.publish("v1.2.0")
	w.edit("v1.2.0", func(r *udomain.Release) { r.Assets[0].Digest = "sha256:" + strings.Repeat("0", 64) })
	w.setMark("v1.2.0")
	w.run(time.Minute)
	view := tr.do("status", "{}").(map[string]any)["update"].(map[string]any)
	var out bytes.Buffer
	if err := (&upres.CLI{Store: p.mem, Alive: func() bool { return true }, Version: "v1.0.0", Out: &out}).Status(); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 画面=%v、端末=%q", view, out.String())
	n := 0
	for _, k := range []string{"version", "mark", "progress", "failed", "reason", "note"} {
		if s, _ := view[k].(string); s != "" {
			n++
			w.want(strings.Contains(out.String(), ": "+s+"\n"), "端末に %s（%s）が同じ中身で出ません", k, s)
		}
	}
	w.want(n == 5 && view["version"] == "v1.0.0" && view["mark"] == "v1.2.0" && view["failed"] == "v1.2.0" && view["reason"] == "GitHub の値と合わない", "画面の中身が違います")
}

// AC-0010-28-REMOVED-REPLACING
func TestAC_0010_28_RemovedReplacing(t *testing.T) {
	for _, fail := range []bool{false, true} {
		w, p := synced(t, "v1.0.0")
		other := w.joined("B", "v1.0.0").boot()
		w.run(5 * time.Second)
		tr := p.withTray()
		var during string
		p.inst.OnRestart = func() error { // 置き換えて、起動し直しを頼んでいる途中で、外されたことに気づく
			if err := other.Engine.RemoveOther("A"); err != nil {
				t.Fatal(err)
			}
			took, _ := w.w.Until(time.Minute, func() bool { return tr.icon == ddomain.IconRemoved })
			p.Write(L1, "after-removed")
			w.w.Step(10 * time.Second)
			during = fmt.Sprintf("外されたと気づくまで=%s、L2 に写らない=%v、進み具合=%s", took, !p.Has(L2, "after-removed"), p.u.State())
			if tr.icon != ddomain.IconRemoved || p.Has(L2, "after-removed") {
				t.Error("外されてすぐに同期が止まりません")
			}
			if fail {
				return errDenied
			}
			return nil
		}
		w.publish("v1.1.0")
		w.until(uapp.CheckInterval+time.Minute, func() bool { return during != "" })
		w.run(time.Minute)
		lists := p.gh.Lists
		w.run(2 * time.Hour)
		want := "v1.1.0"
		if fail {
			want = "v1.0.0"
		}
		t.Logf("実際: 起動し直しの失敗=%v、途中=[%s]、済んだ後の実行ファイル=%q、進み具合=%s、その後に見に行った回数=%d", fail, during, p.inst.exe, p.status().Progress, p.gh.Lists-lists)
		w.want(during != "" && versionOf(p.inst.exe) == want && p.status().Progress == uapp.NotJoinedProgress && p.gh.Lists == lists, "実行ファイルがそろってから、自動アップデートが止まっていません")
	}
}

// AC-0010-29-REJOIN
func TestAC_0010_29_Rejoin(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	tr := p.withTray()
	boots := p.boots
	tr.do("leave", `{"yes":true}`)
	w.run(5 * time.Second)
	left := p.status().Progress
	w.setMark("v1.1.0") // やめている間に、求める版が上がった（リリースはまだ見えない）
	p.gh.Offline = true
	writes := w.configWrites()
	tr.do("join", `{"name":""}`)
	p.Write(L1, "while-confirming")
	w.run(30 * time.Second)
	held, wrote := p.Engine.Gate().Held, w.configWrites()-writes
	w.publish("v1.0.0", "v1.1.0")
	p.gh.Offline = false
	_, up := w.until(uapp.CheckInterval+time.Minute, func() bool { return p.version() == "v1.1.0" })
	t.Logf("実際: やめた後=%s、加え直した後の停止=%v、その間に書いた回数=%d、起動し直した回数=%d、自動アップデートが動いた=%v", left, held, wrote, p.boots-boots, up)
	w.want(left == uapp.NotJoinedProgress && held && wrote == 0 && up, "加え直した後の始まり方が違います")

	// 印が同じなら、起動し直さずに、確かめ終えてから同期が始まる。
	w, p = synced(t, "v1.0.0")
	tr = p.withTray()
	boots = p.boots
	tr.do("leave", `{"yes":true}`)
	w.run(5 * time.Second)
	tr.do("join", `{"name":""}`)
	first := p.Engine.Gate().Held
	w.run(30 * time.Second)
	resolvePending(t, p)
	w.run(10 * time.Second)
	t.Logf("実際: 加え直した直後の停止=%v、起動し直した回数=%d、アイコン=%s、進み具合=%s", first, p.boots-boots, tr.icon, p.status().Progress)
	w.want(first && p.boots == boots && tr.icon == ddomain.IconOK && p.status().Progress == "同期している" && p.syncs(), "起動し直さずに同期が始まりません")
}

func resolvePending(t *testing.T, p *pc) {
	t.Helper()
	if it, ok := p.Pending("a"); ok {
		t.Logf("準備: 選び待ち（%s）を共有で選ぶ", it.Reason)
		if err := p.ChooseShared("a"); err != nil {
			t.Fatal(err)
		}
	}
}

// AC-0010-30-OFFLINE-NOTICED
func TestAC_0010_30_OfflineNoticed(t *testing.T) {
	for _, uploading := range []bool{false, true} {
		w, p := synced(t, "v1.0.0")
		tr := p.withTray()
		w.run(40 * time.Second)
		if tr.icon != ddomain.IconOK {
			t.Fatalf("準備：%s", tr.icon)
		}
		var noticed, back time.Time
		inner := p.Engine.OnHealth
		p.Engine.OnHealth = func(ev rdomain.SyncHealthChanged) {
			inner(ev)
			if ev.Health.Offline && noticed.IsZero() {
				noticed = w.now()
			}
			if !ev.Health.Offline && !noticed.IsZero() && back.IsZero() {
				back = w.now()
			}
		}
		var cut time.Time
		if uploading {
			p.Trouble.SendTime = 100 * time.Hour
			p.Trouble.OnSend = func(d time.Duration) {
				if d >= 5*time.Second && cut.IsZero() {
					cut = w.now()
					p.Gate.Hang.Store(true)
				}
			}
			p.Write(L1, "big")
			w.run(3 * time.Second)
		} else {
			cut = w.now()
			p.Gate.Hang.Store(true)
			w.run(500 * time.Millisecond)
		}
		for w.now().Sub(cut) < 2*time.Minute {
			w.run(500 * time.Millisecond)
		}
		restored := w.now()
		p.Gate.Hang.Store(false)
		p.Trouble.SendTime = 0
		w.until(2*time.Minute, func() bool { return !back.IsZero() })
		t.Logf("実際: 送っている途中=%v、切ってから気づくまで=%s、戻してから外れるまで=%s、アイコン=%s", uploading, noticed.Sub(cut), back.Sub(restored), tr.icon)
		w.want(!noticed.IsZero() && noticed.Sub(cut) <= time.Minute && !back.IsZero() && back.Sub(restored) <= time.Minute, "1 分以内に気づきません")
		if uploading {
			w.want(w.arrives("v1.0.0", "big"), "途中で切れた変更が届きません")
		}
	}
}

// AC-0010-28-REMOVED-REPLACING（取ってきている間に外された・参加をやめたときは、取ってこられなくても失敗とせず、入れ替えない）
func TestRemovedWhileDownloading(t *testing.T) {
	for _, c := range []struct{ leave, cut bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
		w, p := synced(t, "v1.0.0")
		other := w.joined("B", "v1.0.0").boot()
		w.run(5 * time.Second)
		other.off = true
		notes := p.notes.Count()
		p.gh.OnDownload = func() {
			p.gh.OnDownload = nil
			p.gh.Cut = c.cut
			if c.leave {
				_ = p.Engine.Leave(true)
			} else {
				_ = other.Engine.RemoveOther("A")
				w.w.Until(time.Minute, func() bool { return !p.Engine.Joined() })
			}
		}
		w.publish("v1.1.0")
		w.until(uapp.CheckInterval+time.Minute, func() bool { return len(p.gh.Downloads) > 0 })
		w.run(time.Minute)
		st := p.status()
		t.Logf("実際: 参加をやめた=%v、途中で切れた=%v、取ってきた回数=%d、実行ファイル=%q、失敗=%q、進み具合=%s、知らせ=%d", c.leave, c.cut, len(p.gh.Downloads), p.inst.exe, st.Failed, st.Progress, p.notes.Count()-notes)
		w.want(len(p.gh.Downloads) == 1 && versionOf(p.inst.exe) == "v1.0.0" && len(p.inst.staged) == 0 && st.Failed == "" && st.Progress == uapp.NotJoinedProgress && p.notes.Count() == notes, "入れ替えたか、失敗と知らせました")
	}
}

// REQ-0010-05（取ってきている間に終了を頼まれたら、入れ替えを始めずに終わる）
func TestQuitBeforeReplacing(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	inside, resume := make(chan struct{}), make(chan struct{})
	p.gh.OnDownload = func() { p.gh.OnDownload = nil; close(inside); <-resume }
	w.publish("v1.1.0")
	w.w.Clock.Advance(uapp.CheckInterval)
	ctx, cancel := context.WithCancel(context.Background())
	ended, sent := make(chan error, 1), make(chan struct{})
	go func() {
		ended <- p.u.Run(ctx, func(context.Context) error { <-sent; return nil }) // 見回りは、送りが長引いてすぐには戻らない
	}()
	<-inside
	cancel()
	time.Sleep(100 * time.Millisecond)
	close(resume)
	time.Sleep(time.Second)
	close(sent)
	<-ended
	t.Logf("実際: 実行ファイル=%q、起動し直した回数=%d、残った別名=%q、失敗の記録=%v、知らせ=%d", p.inst.exe, p.inst.Restarts, p.inst.staged, p.mem.m.Failed, p.notes.Count())
	w.want(versionOf(p.inst.exe) == "v1.0.0" && p.inst.Restarts == 0 && len(p.inst.staged) == 0 && p.mem.m.Failed == nil && p.notes.Count() == 0, "終了を選んだ後に入れ替えました")
}

// INV-0501（印の書き直しを待つ間に自分の版が取り下げられたら、印を上げ直さない）
func TestNoRaiseAfterWithdrawn(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.1.0", "v1.2.0")
	w.setMark("v1.1.0")
	c := w.joined("C", "v1.2.0").boot()
	w.run(5 * time.Second)
	w.want(w.mark() == "v1.2.0", "準備：印を上げていません")
	c.Trouble.PutErr = func(key string) error {
		if key == w.markKey() {
			return errDenied
		}
		return nil
	}
	w.setMark("v1.1.0")
	w.run(time.Minute)
	kept := w.releases[:0:0]
	for _, r := range w.releases {
		if r.Version.String() != "v1.2.0" {
			kept = append(kept, r)
		}
	}
	w.releases = kept
	w.run(uapp.CheckInterval + time.Minute)
	c.Trouble.PutErr = nil
	w.run(2 * time.Minute)
	t.Logf("実際: 書けるようになった後の印=%s", w.mark())
	w.want(w.mark() == "v1.1.0", "取り下げられた版で印を上げ直しました")
}

// INV-0506・REQ-0010-10（加わっていない間も、引数で自動アップデートを止めていることを示す）
func TestDisabledShownBeforeJoin(t *testing.T) {
	w := newWorld(t)
	p := w.newPC("A", "v1.0.0")
	p.disabled = true
	p.boot()
	w.run(2 * time.Second)
	t.Logf("実際: 進み具合=%s、添え書き=%s", p.status().Progress, p.status().Note)
	w.want(p.status().Progress == uapp.NotJoinedProgress && strings.Contains(p.status().Note, "自動アップデートを止めて"), "止めていることを示しません")
}

// REQ-0010-05・POL-0141（同期が止まるのを待つ間に終了を頼まれたら、入れ替えずに終わり、自分が止めた分は戻す）
func TestQuitWhileWaitingForHold(t *testing.T) {
	w, p := synced(t, "v1.0.0")
	ctx, cancel := context.WithCancel(context.Background())
	reached := false
	p.onHold = func() { reached = true; cancel(); time.Sleep(200 * time.Millisecond) }
	w.publish("v1.1.0")
	w.w.Clock.Advance(uapp.CheckInterval)
	_ = p.u.Run(ctx, func(ctx context.Context) error { <-ctx.Done(); time.Sleep(time.Second); return nil })
	refused := rapp.RefuseIfHeld(p.Engine.Store)
	t.Logf("実際: 待つ間に終了した=%v、実行ファイル=%q、起動し直した回数=%d、失敗の記録=%v、端末のコマンドを断る理由=%v", reached, p.inst.exe, p.inst.Restarts, p.mem.m.Failed, refused)
	w.want(reached && versionOf(p.inst.exe) == "v1.0.0" && p.inst.Restarts == 0 && len(p.inst.staged) == 0 && p.mem.m.Failed == nil && refused == nil, "終了を選んだ後に入れ替えたか、止めたままにしました")
}

// INV-0502（入れ替えをやめて終わる間に、ほかの PC が印を上げていたら、停止を戻さない。古い版のまま端末から書かせないため）
func TestQuitWhileMarkRises(t *testing.T) {
	for _, late := range []bool{false, true} { // 印のイベントが、停止を戻す前に届く・後に届く
		w, p := synced(t, "v1.0.0")
		ctx, cancel := context.WithCancel(context.Background())
		ticked := make(chan struct{})
		p.onHold = func() {
			w.setMark("v1.1.0")
			w.w.Clock.Advance(rapp.MarkRecheckInterval)
			go func() {
				if late {
					time.Sleep(300 * time.Millisecond)
				}
				_ = p.Engine.Tick(true) // 印を読み、イベントを渡す（入れ替えの側が手を放すまで待つ）
				close(ticked)
			}()
			time.Sleep(100 * time.Millisecond)
			cancel()
			time.Sleep(50 * time.Millisecond)
		}
		w.publish("v1.1.0")
		w.w.Clock.Advance(uapp.CheckInterval)
		_ = p.u.Run(ctx, func(ctx context.Context) error { <-ctx.Done(); <-ticked; return nil })
		refused := rapp.RefuseIfHeld(p.Engine.Store)
		t.Logf("実際: 後に届く=%v、実行ファイル=%q、端末のコマンドを断る理由=%v", late, p.inst.exe, refused)
		w.want(versionOf(p.inst.exe) == "v1.0.0" && refused != nil, "印より古い版のまま、停止を戻しました")
	}
}
