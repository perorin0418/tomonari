package application_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
	ssapp "github.com/perorin0418/tomonari/internal/syncset/application"
	ssdomain "github.com/perorin0418/tomonari/internal/syncset/domain"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

// terminal は、同じ PC で打つ端末のコマンドの結果です。
func (p *trayPC) terminal(input string, args ...string) (string, error) {
	out := &bytes.Buffer{}
	if args[0] == "item" {
		hooks := sspres.Hooks{
			Count: func(item string, ps []string) (string, error) {
				return p.Engine.ExcludeCountText(rapp.ItemName(item), ps)
			},
			DiscardSealed: func(item, file string) error { return p.Engine.DiscardSealed(rapp.ItemName(item), file) }}
		err := (&sspres.CLI{Service: p.List, Out: out, Hooks: hooks, Input: sspres.Input{In: bufio.NewReader(strings.NewReader(input))}}).Run(args[1:])
		return out.String(), err
	}
	term := p.w.Terminal(p.Device)
	c := &rpres.CLI{Engine: term.Engine, Vault: term.Vault, Out: out, In: bufio.NewReader(strings.NewReader(input)), Sleep: p.w.Step,
		Hostname: func() (string, error) { return p.Name, nil }, ReadSecret: func(string) (string, error) { return pass, nil }}
	err := c.Run(args[0], args[1:])
	return out.String(), err
}

// AC-0010-18-ALL-OPS
func TestAC_0010_18_AllOps(t *testing.T) {
	screen := application.Operations()
	var missing, terminal []string
	for _, c := range rpres.Commands() {
		terminal = append(terminal, c)
	}
	for _, c := range sspres.Commands() {
		terminal = append(terminal, "item "+c)
	}
	for _, c := range terminal {
		if !slices.Contains(screen, c) {
			missing = append(missing, c)
		}
	}
	slices.Sort(terminal)
	t.Logf("実際: 端末の操作 %d 個=%v、画面から呼べないもの=%v", len(terminal), terminal, missing)
	if len(terminal) < 15 || len(missing) != 0 {
		t.Fatal("画面から呼べない操作があります")
	}
}

// AC-0010-19-SAME-REFUSAL
func TestAC_0010_19_SameRefusal(t *testing.T) {
	refused := func(p *trayPC, what string, op string, args map[string]any, term ...string) {
		t.Helper()
		r := p.call(op, args)
		_, err := p.terminal("", term...)
		text := ""
		if err != nil {
			text = err.Error()
		}
		t.Logf("実際: %s：画面=%v %q、端末=%q", what, r["ok"], r["error"], text)
		check(t, r["ok"] == false && r["error"] == text && text != "", "%s の断り方が、画面と端末で違います", what)
	}
	w, a, b := sharing(t)
	p := withTray(t, w, b)
	refused(p, "名前の決まりに合わない項目", "item add", map[string]any{"name": "a b", "kind": "file"}, "item", "add", "a b")
	p.do("item add", map[string]any{"name": "b", "kind": "file"})
	refused(p, "同じファイルの置き場所", "item set-location", map[string]any{"name": "b", "path": L1}, "item", "set-location", "b", L1)

	c := withTray(t, w, w.NewDevice("third"))
	c.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	refused(c, "使用中の PC の名前", "join", map[string]any{"name": "desk"}, "join", "--name", "desk")

	// 消す前の版は、前の tomonari の版の PC が置いた形で保管庫に直接置いて表す（消す操作 FEAT-0017 は CHG-0001 のパート B）。
	if err := w.PutOldTombstone(a, "a", w.Clock.Now(), w.Clock.Now(), "v1", "desk", w.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	w.Settle()
	vs := p.do("versions", map[string]any{"name": "a"}).([]any)
	id := vs[0].(map[string]any)["id"].(string)
	a.Stopped, b.Stopped, c.Stopped = true, true, true
	w.Step(30*24*time.Hour + time.Hour)
	refused(p, "30 日を過ぎた版", "restore", map[string]any{"name": "a", "version": id}, "restore", "a", "--version", id)
	b.Stopped = false
	w.Settle()

	if err := b.Engine.RequestHold("新しい版への入れ替えを待っている"); err != nil {
		t.Fatal(err)
	}
	refused(p, "停止中のやめる操作", "leave", nil, "leave")
	check(t, b.Engine.Joined(), "停止中にやめました")
}

// AC-0010-20-LEAVE-CONFIRM
func TestAC_0010_20_LeaveConfirm(t *testing.T) {
	w, _, b := sharing(t)
	b.Write(L2, "b1")
	b.AddItem("b", L2)
	w.Settle()
	p := withTray(t, w, b)
	w.Settle()
	b.Offline()
	w.Settle()
	b.Write(L1, "v2")
	b.Write(L2, "b2")
	w.Settle()
	queue := p.do("status", nil).(map[string]any)["queue"]
	r := p.call("leave", map[string]any{"yes": false})
	// 確かめに「続けない」と答えると、画面はもう何も呼ばない。
	w.Settle()
	t.Logf("実際: 送り待ち=%v、答え=%v（尋ねること=%v、件数=%v、文=%v）、加わったまま=%v", queue, r["ok"], r["ask"], r["count"], r["error"], b.Engine.Joined())
	check(t, r["ok"] == false && r["ask"] == "queue" && r["count"] == queue && queue == 2.0 && b.Engine.Joined(), "送り待ち 2 件が示されないか、参加が変わりました")
	p.do("leave", map[string]any{"yes": true})
	check(t, !b.Engine.Joined(), "続けると答えても、やめられません")
}

// AC-0010-21-ONLY-OWN-PAGE
func TestAC_0010_21_OnlyOwnPage(t *testing.T) {
	w, _, b := sharing(t)
	p := withTray(t, w, b)
	msg := `{"id":1,"op":"item add","args":{"name":"evil","kind":"file"}}`
	for _, src := range []string{"https://example.com/", "http://tomonari.localhost.example.com/", "http://tomonari.localhost:8080/", "https://tomonari.localhost/", "http://x@tomonari.localhost/", "null", "", "about:blank", "file:///C:/x.html"} {
		got, nav := p.tray.Desk.Handle(src, msg), application.AllowNavigation(src)
		t.Logf("実際: 出どころ %q：答え=%q、移せる=%v", src, got, nav)
		check(t, got == "" && !nav && p.ItemState("evil") == "", "%q からの呼び出しか移動を受け付けました", src)
	}
	own := application.Origin + "/index.html"
	ok := decode(t, p.tray.Desk.Handle(own, msg))
	t.Logf("実際: 自分の中身から：答え=%v、移せる=%v", ok["ok"], application.AllowNavigation(own))
	check(t, ok["ok"] == true && application.AllowNavigation(own) && p.ItemState("evil") == "listed", "自分の中身からの呼び出しが受け付けられません")
	check(t, p.tray.Desk.Handle(own, "{") == "" && p.call("format-disk", nil)["ok"] == false, "読めない頼みか、無い操作を受け付けました")
}

// joining は、共有と違うファイル（a と b）を持つ、まだ加わっていない PC で、画面を開いている場面です。
func joining(t *testing.T) (w *rinfra.World, a *rinfra.Device, p *trayPC) {
	t.Helper()
	w = world()
	a = w.AddDevice("desk", pass)
	a.Write(L1, "shared-a")
	a.Write(L2, "shared-b")
	a.AddItem("a", L1)
	a.AddItem("b", L2)
	w.Settle()
	w.Step(time.Hour)
	d := w.NewBlankDevice("laptop")
	d.Write(L1, "local-a")
	d.Write(L2, "local-b")
	p = withTray(t, w, d)
	p.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	p.do("join", map[string]any{"name": "laptop"})
	p.do("await", nil)
	return w, a, p
}

func side(it any, key string) map[string]any { return it.(map[string]any)[key].(map[string]any) }

// AC-0010-22-JOIN-CHOOSE
func TestAC_0010_22_JoinChoose(t *testing.T) {
	w, a, p := joining(t)
	p.do("item set-location", map[string]any{"name": "a", "path": L1})
	p.do("item set-location", map[string]any{"name": "b", "path": L2})
	start := w.Clock.Now()
	got := p.do("await", map[string]any{"names": []string{"a", "b"}}).(map[string]any)
	took := w.Clock.Now().Sub(start)
	items := got["items"].([]any)
	if len(items) != 2 || took > 30*time.Second {
		t.Fatalf("30 秒以内に 2 つ示されません：%v（%s）", got, took)
	}
	for _, it := range items {
		local, shared := it.(map[string]any)["locals"].([]any)[0].(map[string]any), side(it, "shared")
		t.Logf("実際: %v：手元=%v（%v）、共有=%v（%v）、示すまで=%s", it.(map[string]any)["name"], local["text"], local["at"], shared["text"], shared["at"], took)
		check(t, strings.HasPrefix(local["text"].(string), "local-") && strings.HasPrefix(shared["text"].(string), "shared-") && local["at"] != nil && shared["at"] != nil && local["diff"] != "", "手元と共有の中身と時刻が示されません")
	}
	p.do("shown", map[string]any{"names": []string{"a", "b"}})
	p.do("choose", map[string]any{"name": "a", "location": L1, "token": items[0].(map[string]any)["token"]})
	p.do("choose", map[string]any{"name": "b", "shared": true, "token": items[1].(map[string]any)["token"]})
	p.until(time.Minute, "選んだとおりにそろう", func() bool {
		return a.Has(L1, "local-a") && p.Has(L1, "local-a") && a.Has(L2, "shared-b") && p.Has(L2, "shared-b")
	})
	w.Step(2 * time.Minute)
	t.Logf("実際: 選び待ちの通知=%d", p.PendingNotices())
	check(t, p.PendingNotices() == 0, "見せたのに通知しました")
}

// AC-0010-23-JOIN-TIMEOUT
func TestAC_0010_23_JoinTimeout(t *testing.T) {
	w, _, p := joining(t)
	p.Offline()
	w.Settle()
	p.do("item set-location", map[string]any{"name": "a", "path": L1})
	start := w.Clock.Now()
	got := p.do("await", map[string]any{"names": []string{"a"}}).(map[string]any)
	took := w.Clock.Now().Sub(start)
	waiting := got["waiting"].([]any)
	t.Logf("実際: 待った長さ=%s、待っている項目=%v、案内=%v", took, waiting, got["later"])
	check(t, took == 30*time.Second && len(waiting) == 1 && strings.Contains(waiting[0].(map[string]any)["reason"].(string), "保管庫につながっていない"), "30 秒で理由が示されません")
	check(t, strings.Contains(got["later"].(string), "タスクトレイ"), "トレイから選べることが示されません")
}

// AC-0010-24-JOIN-LATER
func TestAC_0010_24_JoinLater(t *testing.T) {
	w, a, p := joining(t)
	p.do("item set-location", map[string]any{"name": "a", "path": L1})
	first := p.do("await", map[string]any{"names": []string{"a"}}).(map[string]any)
	// 選ばずに閉じる。しばらくして、トレイのメニューから選び待ちを開く。
	w.Step(time.Hour)
	m := p.tray.Menu()
	p.tray.OpenScreen(application.PagePending)
	again := p.do("pending", nil).(map[string]any)
	fi, ai := first["items"].([]any), again["items"].([]any)
	t.Logf("実際: メニューの選び待ち=%v、開いたページ=%v、初め=%d 件、後で=%d 件", m.Pending, p.parts.pages, len(fi), len(ai))
	if !m.Pending || len(p.parts.pages) != 1 || p.parts.pages[0] != application.PagePending || len(fi) != 1 || len(ai) != 1 || ai[0].(map[string]any)["name"] != "a" {
		t.Fatal("同じ項目が示されません")
	}
	check(t, p.Has(L1, "local-a") && a.Has(L1, "shared-a"), "選ぶ前に変わりました")
	p.do("choose", map[string]any{"name": "a", "shared": true, "token": ai[0].(map[string]any)["token"]})
	p.until(time.Minute, "選んだとおりにそろう", func() bool { return p.Has(L1, "shared-a") && p.parts.icon == domain.IconOK })
}

// AC-0010-25-PASSPHRASE（画面の部品の保存場所そのものは、Windows の上で手で確かめる。ここでは、必ず当てる設定を確かめる）
func TestAC_0010_25_Passphrase(t *testing.T) {
	w, a, p := joining(t)
	var logs []string
	p.tray.OnErr = func(err error) { logs = append(logs, err.Error()) }
	bad := p.call("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass + "x"})
	broken := p.tray.Desk.Handle(application.Origin+"/", `{"id":1,"op":"setup","args":{"passphrase":"`+pass+`","name":5}}`)
	w.Settle()
	files, _ := p.FS.List("/")
	all := ""
	for _, dir := range []string{"/", rinfra.EntryDir, "/home/u/.claude", "/home/u/work"} {
		names, _ := p.FS.List(dir)
		for _, n := range names {
			s, _ := p.Read(strings.TrimSuffix(dir, "/") + "/" + n)
			all += n + s
		}
	}
	st, _ := json.Marshal(p.Engine.State())
	all += string(st) + fmt.Sprint(p.Settings.Saved, logs, p.parts.notes, p.BadNotes.Bodies, bad, broken) + string(p.KeyStore.Key)
	set := application.Settings()
	t.Logf("実際: PC の中（状態・設定・ログ・鍵・答え %d バイト）に合言葉=%v、保管庫に合言葉=%v、画面の合言葉の保存=%v、自動入力=%v、違う合言葉の答え=%v", len(all), strings.Contains(all, pass), w.VaultHasPlain(pass), set.PasswordAutosave, set.Autofill, bad["error"])
	check(t, !strings.Contains(all, pass) && !w.VaultHasPlain(pass) && !set.PasswordAutosave && !set.Autofill, "合言葉がどこかに残っています")
	check(t, bad["ok"] == false && p.Engine.Joined(), "違う合言葉が受け付けられました")
	_, _ = files, a
}

// 画面の「状態」と「PC」の中身。
func TestStatusAndDevices(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, b)
	w.Settle()
	s := p.do("status", nil).(map[string]any)
	ds := p.do("devices", nil).([]any)
	t.Logf("実際: 状態=%v、PC=%v", s, ds)
	check(t, s["joined"] == true && s["device"] == "laptop" && s["items"] == 1.0 && s["icon"] == "ok" && len(ds) == 2, "状態か PC の一覧が違います")
	p.do("remove-device", map[string]any{"name": "desk"})
	w.Settle()
	check(t, a.Engine.Health().Removed, "PC を外せません")
	r := p.call("restore", map[string]any{"name": "a"})
	check(t, r["ok"] == false && r["error"] != "", "戻せる版が無いのに戻しました")
}

// 前の版の中身と、いまの共有の中身との違いを見られる。つながっていない間に見せた選び待ちは、共有の中身を見てから選ばせる。
func TestVersionContentAndUnseenChoice(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, b)
	a.Offline()
	w.Settle()
	a.Write(L1, "line1\nold\n")
	w.Step(time.Minute)
	b.Write(L1, "line1\nnew\n")
	w.Settle()
	a.Online()
	w.Settle()
	vs := p.do("versions", map[string]any{"name": "a"}).([]any)
	v := p.do("version", map[string]any{"name": "a", "version": vs[0].(map[string]any)["id"]}).(map[string]any)
	none := p.call("version", map[string]any{"name": "a", "version": "zzz"})
	t.Logf("実際: 版=%d 個、違い=%q、無い版=%v", len(vs), v["diff"], none["error"])
	check(t, strings.Contains(v["diff"].(string), "-new") && strings.Contains(v["diff"].(string), "+old") && none["ok"] == false, "前の版の違いが見られません")

	b.Write(L2, "mine")
	_ = b.SetLocation("a", L2)
	w.Settle()
	b.Offline()
	w.Settle()
	hidden := p.do("pending", nil).(map[string]any)["items"].([]any)[0].(map[string]any)
	p.do("shown", map[string]any{"names": []string{"a"}, "tokens": map[string]string{"a": hidden["token"].(string)}})
	off := p.call("choose", map[string]any{"name": "a", "token": hidden["token"], "location": L2})
	b.Online()
	w.Settle()
	unseen := p.call("choose", map[string]any{"name": "a", "token": hidden["token"], "location": L2})
	t.Logf("実際: つながっていない間=%v、つながった後に見せ直す前=%v（%v）", off["error"], unseen["error"], unseen["ask"])
	check(t, off["ok"] == false && off["ask"] == nil && strings.Contains(off["error"].(string), "つながっていない"), "つながっていない理由が示されません")
	check(t, unseen["ok"] == false && unseen["ask"] == "stale" && !a.Has(L1, "mine"), "見せていない共有の中身を置き換えました")
}

// REQ-0010-06（置き場所だけが断られたときは、項目は足せたことと、断った理由の両方を返す。外された項目への指定は、そのことを返す）
func TestAddItemPartly(t *testing.T) {
	_, _, p := joining(t)
	r := p.do("item add", map[string]any{"name": "new", "kind": "file", "path": "relative.txt"}).(map[string]any)
	p.do("item remove", map[string]any{"name": "new"})
	set := p.do("item set-location", map[string]any{"name": "new", "path": L2}).(map[string]any)
	var locs any
	for _, it := range p.do("item list", nil).(map[string]any)["items"].([]any) {
		if m := it.(map[string]any); m["name"] == "new" {
			locs = m["locations"]
		}
	}
	t.Logf("実際: 断った理由=%v、一覧の状態=%q、外した項目への指定=%v、外した項目の置き場所=%v", r["refused"], p.ItemState("new"), set["state"], locs)
	check(t, strings.Contains(fmt.Sprint(r["refused"]), "絶対パス") && set["state"] == "removed" && len(locs.([]any)) == 1, "足せたことか、断った理由が分かりません")
}

// brokenLocations は、壊れて読めない置き場所のファイルです。
type brokenLocations struct{ ssapp.LocationStore }

func (brokenLocations) Load() (*ssdomain.DeviceLocations, error) {
	return nil, errors.New("置き場所を覚えるファイルが壊れています")
}

// REQ-0010-06・INV-0301（設定か置き場所のファイルを読めなくても、状態の残りと理由を返し、画面から直せるようにする）
func TestStatusWithBrokenFiles(t *testing.T) {
	w, _, p := joining(t)
	p.Tolerant = true
	p.List.Locations = brokenLocations{p.List.Locations}
	w.Settle()
	s := p.do("status", nil).(map[string]any)
	t.Logf("実際: 読めなかったもの=%v、参加=%v、アイコン=%v", s["troubles"], s["joined"], s["icon"])
	check(t, len(s["troubles"].([]any)) == 1 && s["joined"] == true && s["icon"] == string(domain.IconBadEntry) && s["unlisted"] == true, "理由が示されないか、動いているのままです")
}

// brokenConfig は、壊れて読めない保管庫の設定です。
type brokenConfig struct{ rapp.Opener }

func (brokenConfig) Settings() (rapp.Settings, bool, error) {
	return rapp.Settings{}, true, errors.New("設定ファイルが壊れています")
}

// REQ-0010-06（加わったまま保管庫の設定が壊れても、理由を示し、「済み」とは言わず、同じ画面から入れ直せる）
func TestSetupAgainWithBrokenConfig(t *testing.T) {
	_, _, p := joining(t)
	good := p.Vault.Opener
	p.Settings.Saved = rapp.Settings{} // 入れ直しで残ったことが分かるように
	p.Vault.Opener = brokenConfig{good}
	s := p.do("status", nil).(map[string]any)
	p.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "passphrase": pass})
	p.Vault.Opener = good
	after := p.do("status", nil).(map[string]any)
	t.Logf("実際: 読めなかったもの=%v、済み=%v → 入れ直した後の済み=%v、バケット=%v", s["troubles"], s["setUp"], after["setUp"], after["bucket"])
	check(t, len(s["troubles"].([]any)) == 1 && s["joined"] == true && s["setUp"] == false && after["setUp"] == true && after["bucket"] == "tomonari-test", "入れ直せません")
}

// REQ-0006-02（送り待ちが無いままつながらないときは、件数ではなく、つながらないことを示して確かめる）
func TestLeaveOffline(t *testing.T) {
	w, _, p := joining(t)
	p.Offline()
	w.Settle()
	r := p.call("leave", nil)
	t.Logf("実際: 尋ね方=%v、文=%v", r["ask"], r["error"])
	check(t, r["ask"] == "leave-offline" && strings.Contains(fmt.Sprint(r["error"]), "保管庫につながらない"), "つながらないことを示しません")
}

// otherVault は、設定が壊れていて、別の保管庫につながる口です。
type otherVault struct {
	brokenConfig
	keys *rapp.KeyService
}

func (o otherVault) Open(rapp.Settings) (*rapp.KeyService, error) { return o.keys, nil }

// REQ-0006-03（加わったまま設定が壊れたときに、別の保管庫を入れたら、何も書かずに断る）
func TestSetupOtherVaultWithBrokenConfig(t *testing.T) {
	for _, used := range []bool{false, true} { // 空のバケット・同じ合言葉の別の保管庫
		_, _, p := joining(t)
		w2 := world()
		other := w2.NewDevice("other")
		if used {
			other = w2.AddDevice("other", pass)
		}
		writes := w2.Cloud.Writes
		p.Vault.Opener = otherVault{brokenConfig{p.Vault.Opener}, other.Keys}
		r := p.call("setup", map[string]any{"bucket": "wrong", "region": "ap-northeast-1", "passphrase": pass, "again": pass})
		t.Logf("実際: 使われている保管庫=%v → 答え=%v、書き込み=%d", used, r["error"], w2.Cloud.Writes-writes)
		check(t, r["ok"] != true && strings.Contains(fmt.Sprint(r["error"]), "ほかの保管庫") && w2.Cloud.Writes == writes, "別の保管庫につながりました")
	}
}

// POL-0301（同じアイコンでも、知らせだけを受け取れないことと、つながっていないことは、吹き出しで見分けられる）
func TestTitleForNoticesOnly(t *testing.T) {
	tray := domain.NewTray()
	down := domain.SyncHealth{Running: true, Offline: true, OfflineText: "保管庫につながっていない"}
	part := domain.SyncHealth{Running: true, Offline: true, NoticesOnly: true, OfflineText: "知らせを受け取れない"}
	if err := tray.Start(down); err != nil {
		t.Fatal(err)
	}
	changed := tray.Observe(part)
	t.Logf("実際: 見出し=%q → %q、出し直す=%v、文=%q", down.Title(), part.Title(), changed, part.Lines())
	check(t, changed && down.Icon() == part.Icon() && part.Title() != down.Title() && !strings.Contains(strings.Join(part.Lines(), ""), "つながっていません"), "見分けられません")
}
