package application_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0010-01-START
func TestAC_0010_01_Start(t *testing.T) {
	w, a, b := sharing(t)
	b.Stopped = true
	a.Write(L1, "v2")
	w.Settle()
	p := withTray(t, w, b)
	first := p.parts.shows
	p.until(time.Minute, "止まっていた間の変更が届く", func() bool { return b.Has(L1, "v2") })
	t.Logf("実際: アイコン=%s（出ている=%v、始めたときに出した回数=%d）", p.parts.icon, p.parts.shown, first)
	check(t, p.parts.shown && first == 1 && p.parts.icon == domain.IconOK && p.tray.State() == domain.Running, "アイコンが 1 つ出ていません")
}

// AC-0010-02-START-NOT-JOINED
func TestAC_0010_02_StartNotJoined(t *testing.T) {
	w := world()
	a := w.AddDevice("desk", pass)
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	p := withTray(t, w, w.NewBlankDevice("laptop"))
	writes := w.Cloud.Writes
	w.Step(time.Minute)
	before, quiet := p.parts.icon, w.Cloud.Writes == writes
	p.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	p.do("join", map[string]any{"name": ""})
	p.until(time.Minute, "同期の一覧が届く", func() bool { return p.ItemState("a") == "listed" })
	p.do("item set-location", map[string]any{"name": "a", "path": L1})
	p.until(time.Minute, "起動し直さずに同期が始まる", func() bool { return p.Has(L1, "v1") && p.parts.icon == domain.IconOK })
	t.Logf("実際: 初めのアイコン=%s、同期しなかった=%v、PC の名前=%s、もう 1 つ動かした回数=%d", before, quiet, p.Engine.Membership().Name, p.Autostart.Starts)
	check(t, before == domain.IconNotJoined && quiet && p.Engine.Membership().Name == "laptop" && p.Autostart.Starts == 0, "加わる前の様子か、加わった後の始まり方が違います")
}

// AC-0010-03-JOIN-TERMINAL
func TestAC_0010_03_JoinTerminal(t *testing.T) {
	w := world()
	a := w.AddDevice("desk", pass)
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	d := w.NewBlankDevice("laptop")
	p := withTray(t, w, d)
	w.Settle()
	// 別のプロセスの端末のコマンド：同じ PC の状態・設定・鍵を使う、別の写しの部品。
	term := w.Terminal(d)
	if err := term.Vault.Setup(rinfra.TestSettings(), pass, ""); err != nil {
		t.Fatal(err)
	}
	if err := term.Engine.Join("laptop"); err != nil {
		t.Fatal(err)
	}
	p.until(time.Minute, "同期の一覧が届く", func() bool { return p.ItemState("a") == "listed" })
	if err := d.SetLocation("a", L1); err != nil {
		t.Fatal(err)
	}
	p.until(time.Minute, "その常駐が同期を始め、アイコンが動いているになる", func() bool { return p.Has(L1, "v1") && p.parts.icon == domain.IconOK })
	t.Logf("実際: もう 1 つ動かした回数=%d、登録=%v", d.Autostart.Starts, d.Autostart.Registered)
	check(t, d.Autostart.Starts == 0 && d.Autostart.Registered, "常駐が 1 つのままになっていません")
}

// AC-0010-04-SECOND
func TestAC_0010_04_Second(t *testing.T) {
	w, a, b := sharing(t)
	first := withTray(t, w, b)
	parts := &screenParts{clock: w.Clock.Now}
	second := &application.Tray{Desk: first.tray.Desk, Icon: parts, Window: parts, Notify: func(title, body string) error { parts.notes = append(parts.notes, title+"："+body); return nil }}
	printed := ""
	release, err := second.Claim(func() (func(), error) { return nil, rapp.ErrDaemonRunning }, func(s string) { printed += s })
	a.Write(L1, "v2")
	first.until(time.Minute, "1 つ目は動き続ける", func() bool { return b.Has(L1, "v2") })
	ok := release != nil
	t.Logf("実際: 2 つ目が始まった=%v、2 つ目の状態=%s、アイコンを出した回数=%d、知らせ=%q、端末=%q", ok, second.State(), parts.shows, parts.notes, printed)
	check(t, err == nil && !ok && second.State() == domain.Exited && parts.shows == 0 && len(parts.notes) == 1 && strings.Contains(parts.notes[0], "すでに動いています") && strings.Contains(printed, "すでに動いています"), "2 つ目の終わり方が違います")
	check(t, second.Start() != nil, "終わったトレイがアイコンを出しました")
}

// AC-0010-04-SECOND（ロックのファイルを作れないなど、ほかの理由で始められないときは、動いているとは言わない）
func TestClaimOtherError(t *testing.T) {
	w := world()
	parts := &screenParts{clock: w.Clock.Now}
	d := w.NewBlankDevice("laptop")
	tr := &application.Tray{Desk: &application.Desk{Engine: d.Engine}, Icon: parts, Window: parts, Notify: func(title, body string) error { parts.notes = append(parts.notes, title+"："+body); return nil }}
	release, err := tr.Claim(func() (func(), error) { return nil, errors.New("アクセスが拒否されました") }, func(string) {})
	t.Logf("実際: 誤り=%v、知らせ=%q、状態=%s", err, parts.notes, tr.State())
	check(t, release == nil && err != nil && len(parts.notes) == 1 && strings.Contains(parts.notes[0], "アクセスが拒否されました") && !strings.Contains(parts.notes[0], "すでに"), "始められない理由が示されません")
}

// AC-0010-05-EXPLORER・AC-0010-06-NO-ARG-TERMINAL
func TestAC_0010_05_06_Launch(t *testing.T) {
	cases := []struct {
		what       string
		args       []string
		own, tray  bool
		wantLaunch application.Launch
	}{
		{"エクスプローラーから引数なし", nil, true, true, application.LaunchDaemon},
		{"端末から引数なし", nil, false, true, application.LaunchUsage},
		{"Linux で引数なし", nil, true, false, application.LaunchUsage},
		{"daemon", []string{"daemon"}, false, true, application.LaunchDaemon},
		{"端末のコマンド", []string{"status"}, false, true, application.LaunchCommand},
	}
	for _, c := range cases {
		got := application.LaunchOf(c.args, c.own, c.tray)
		t.Logf("実際: %s=%s", c.what, got)
		check(t, got == c.wantLaunch, "%s の動き方が違います", c.what)
	}
	// 開いた後：動いていなければトレイが始まり、動いていれば知らせて終わる。
	w := world()
	d := w.NewBlankDevice("laptop")
	parts := &screenParts{clock: w.Clock.Now}
	open := func(hold func() (func(), error)) (*application.Tray, bool) {
		tr := &application.Tray{Desk: &application.Desk{Engine: d.Engine}, Icon: parts, Window: parts, Notify: func(title, body string) error { parts.notes = append(parts.notes, title); return nil }}
		if release, _ := tr.Claim(hold, func(string) {}); release == nil {
			return tr, false
		}
		return tr, tr.Start() == nil
	}
	_, started := open(func() (func(), error) { return func() {}, nil })
	shows := parts.shows
	other, again := open(func() (func(), error) { return nil, rapp.ErrDaemonRunning })
	t.Logf("実際: 動いていないとき始まった=%v（アイコン %d 回）、動いているとき始まった=%v（状態=%s、知らせ=%q）", started, shows, again, other.State(), parts.notes)
	check(t, started && shows == 1 && !again && parts.shows == 1 && len(parts.notes) == 1, "エクスプローラーから開いたときの動き方が違います")
}

// AC-0010-08-FOLLOW・AC-0010-09-AUTH
func TestAC_0010_08_09_Follow(t *testing.T) {
	w, _, b := sharing(t)
	p := withTray(t, w, b)
	w.Settle()
	var turned time.Time
	inner := b.Engine.OnHealth
	b.Engine.OnHealth = func(ev rdomain.SyncHealthChanged) { turned = w.Clock.Now(); inner(ev) }
	was := p.parts.icon
	b.Offline()
	p.until(time.Minute, "つながっていないになる", func() bool { return p.parts.icon == domain.IconOffline })
	off := p.parts.changed.Sub(turned)
	net := p.menu()
	b.Online()
	p.until(time.Minute, "動いているに戻る", func() bool { return p.parts.icon == domain.IconOK })
	on := p.parts.changed.Sub(turned)
	b.AuthFail(true)
	p.until(time.Minute, "認証の失敗でも、つながっていないになる", func() bool { return p.parts.icon == domain.IconOffline })
	auth := p.menu()
	b.AuthFail(false)
	p.until(time.Minute, "動いているに戻る", func() bool { return p.parts.icon == domain.IconOK })
	t.Logf("実際: 初め=%s、印が変わってからアイコンまで=%s・%s、ネットのとき=%q、認証のとき=%q", was, off, on, net, auth)
	check(t, was == domain.IconOK && off <= 5*time.Second && on <= 5*time.Second, "5 秒以内に変わりません")
	check(t, strings.Contains(net, "つながっていない") && !strings.Contains(net, "認証") && strings.Contains(auth, "認証に失敗"), "メニューの文で理由を見分けられません")
}

// AC-0010-10-HELD
func TestAC_0010_10_Held(t *testing.T) {
	w, _, b := sharing(t)
	c := w.AddDevice("third", pass)
	c.Write(L1, "local")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Settle()
	p := withTray(t, w, c)
	w.Settle()
	pendingIcon, free := p.parts.icon, p.menu()
	if err := c.Engine.RequestHold("新しい版への入れ替えを待っている"); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	t.Logf("実際: 停止の前=%s %q、停止の後=%s %q", pendingIcon, free, p.parts.icon, p.menu())
	check(t, pendingIcon == domain.IconPendingChoice && p.parts.icon == domain.IconPendingChoice, "選び待ちのアイコンになりません")
	check(t, strings.Contains(p.menu(), "新しい版への入れ替えを待っている") && strings.Contains(p.menu(), "停止が解けたら選べます") && !strings.Contains(free, "停止が解けたら"), "停止の理由と、停止が解けたら選べることが出ません")
	_ = b
}

// AC-0010-12-START-STATE
func TestAC_0010_12_StartState(t *testing.T) {
	w, _, _ := sharing(t)
	c := w.AddDevice("third", pass)
	c.Write(L1, "local")
	w.Settle()
	_ = c.SetLocation("a", L1)
	w.Settle()
	c.Stopped = true
	if !c.IsPending("a") {
		t.Fatal("準備：選び待ちになっていません")
	}
	w.Settle()
	d := w.Restart(c)
	p := withTray(t, w, d)
	start := w.Clock.Now()
	first := p.parts.icon
	took := p.until(5*time.Second, "選び待ちになる", func() bool { return p.parts.icon == domain.IconPendingChoice })
	t.Logf("実際: 出したときのアイコン=%s、%s から %s 後に選び待ち", first, start, took)
}

// AC-0010-13-REMOVED
func TestAC_0010_13_Removed(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, b)
	w.Settle()
	if err := a.Engine.RemoveOther("laptop"); err != nil {
		t.Fatal(err)
	}
	p.until(time.Minute, "外されたになる", func() bool { return p.parts.icon == domain.IconRemoved })
	a.Write(L1, "v2")
	w.Step(time.Minute)
	t.Logf("実際: メニュー=%q、PC B の a が変わらない=%v、トレイの状態=%s", p.menu(), b.Has(L1, "v1"), p.tray.State())
	check(t, strings.Contains(p.menu(), "ほかの PC から外されました") && b.Has(L1, "v1") && p.tray.State() == domain.Running && p.parts.shown, "同期が止まらないか、トレイが残っていません")
}

// AC-0010-14-BAD-ENTRY
func TestAC_0010_14_BadEntry(t *testing.T) {
	w := world()
	a, b := w.AddDevice("desk", pass), w.AddDevice("laptop", pass)
	a.AddItem("a")
	w.Settle()
	p := withTray(t, w, b)
	w.Settle()
	was := p.parts.icon
	a.Write(rinfra.EntryPath("a"), "tomonari-entry 1\nname other\nremoved false\n")
	p.until(time.Minute, "記載の形の誤りになる", func() bool { return p.parts.icon == domain.IconBadEntry })
	menu := p.menu()
	a.AddItem("a")
	p.until(time.Minute, "直ると外れる", func() bool { return p.parts.icon == domain.IconOK })
	t.Logf("実際: 初め=%s、メニュー=%q、直した後=%q", was, menu, p.menu())
	check(t, was == domain.IconOK && strings.Contains(menu, "形の誤り") && !strings.Contains(p.menu(), "形の誤り"), "記載の形の誤りの出し方が違います")
}

// AC-0010-16-QUIT（実行ファイルのプロセスが終わることは、cmd/tomonari の組み立てで stop に常駐の終わりを待たせて確かめる）
func TestAC_0010_16_Quit(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, b)
	w.Settle()
	order := ""
	p.tray.Quit(func() {
		order = "止めるときアイコンは出ている"
		if !p.parts.shown {
			order = "止める前にアイコンが消えた"
		}
		b.Stopped = true
	})
	a.Write(L1, "v2")
	w.Step(time.Minute)
	t.Logf("実際: %s、終わった後のアイコン=%v、画面を閉じた=%d、状態=%s、PC B の a が変わらない=%v", order, p.parts.shown, p.parts.closed, p.tray.State(), b.Has(L1, "v1"))
	check(t, order == "止めるときアイコンは出ている" && !p.parts.shown && p.parts.closed == 1 && p.tray.State() == domain.Exited && b.Has(L1, "v1"), "終了のしかたが違います")
	p.tray.OnHealth(rdomain.SyncHealthChanged{})
	check(t, !p.parts.shown, "終わった後にアイコンが出直しました")
}

// AC-0010-26-NO-WEBVIEW
func TestAC_0010_26_NoWebView(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, b)
	p.parts.noWeb = true
	p.tray.OpenScreen(application.PageStatus)
	a.Write(L1, "v2")
	p.until(time.Minute, "同期は動き続ける", func() bool { return b.Has(L1, "v2") })
	t.Logf("実際: 知らせ=%q、アイコン=%v", p.parts.notes, p.parts.shown)
	check(t, len(p.parts.notes) == 1 && strings.Contains(p.parts.notes[0], "WebView2 ランタイム") && strings.Contains(p.parts.notes[0], "端末の tomonari コマンド") && p.parts.shown, "案内が示されません")
}

// AC-0010-31-LOG
func TestAC_0010_31_Log(t *testing.T) {
	w, _, b := sharing(t)
	p := withTray(t, w, b)
	p.tray.OpenLog()
	p.do("log", nil)
	t.Logf("実際: 開く部品に渡したもの=%q", p.parts.opened)
	check(t, len(p.parts.opened) == 2 && p.parts.opened[0] == p.tray.Desk.LogPath && p.parts.opened[1] == p.tray.Desk.LogPath, "常駐のログが渡されません")
}
