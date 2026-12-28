package application_test

import (
	"bufio"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	"github.com/perorin0418/tomonari/internal/desktop/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	rpres "github.com/perorin0418/tomonari/internal/replication/presentation"
)

// 画面の「ファイルを消す」（FEAT-0017 の REQ-0017-02・INV-0311）と、同期できない場所の表示（FEAT-0010 の REQ-0010-13・POL-0301）。
// 確かめの窓の「やめる」・閉じる・「消す」は、画面が呼ぶ操作（delete-check・item delete）の並びで表します。

func str(v any) string { s, _ := v.(string); return s }

// AC-0017-04-BUTTON
func TestAC_0017_04_Button(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, a)
	for _, how := range []string{"やめる", "窓を閉じる"} {
		c := p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
		writes := w.Cloud.Writes
		w.Settle() // 「やめる」・閉じる：何も呼ばない
		t.Logf("実際: %s → 確かめの窓を出す=%v、文=%q、消す口の呼び出し=%d、保管庫へ書いた回数=%d、A=%v、B=%v", how, c["ask"], c["text"], p.calls["item delete"], w.Cloud.Writes-writes, a.Has(L1, "v1"), b.Has(L1, "v1"))
		check(t, p.calls["item delete"] == 0, "%s の後に、消す口を呼びました", how)
		check(t, c["ask"] == true && w.Cloud.Writes == writes && a.Has(L1, "v1") && b.Has(L1, "v1"), "%s の後に変わりました", how)
	}
	c := p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
	ans := p.do("item delete", map[string]any{"name": "a", "token": c["token"]}).(map[string]any)
	p.until(time.Minute, "全 PC から消える", func() bool { return a.Missing(L1) && b.Missing(L1) })
	t.Logf("実際: 「消す」の後の窓の文=%q（%v）、消す口の呼び出し=%d", ans["text"], ans["kind"], p.calls["item delete"])
	check(t, p.calls["item delete"] == 1, "「消す」で消す口を 1 回呼んでいません")
	check(t, ans["kind"] == "delete" && strings.HasPrefix(str(ans["text"]), "a の設定ファイルを消しました"), "窓に答えの文「消した」が出ません")
}

// AC-0017-05-CONFIRM-TEXT（画面の文が、写しの確かめの口の文と同じ）
func TestAC_0017_05_ConfirmTextScreen(t *testing.T) {
	w, a, _ := sharing(t)
	p := withTray(t, w, a)
	want := a.PreviewDelete("a").Text
	c := p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
	t.Logf("実際: 写しの確かめの文=%q、画面の確かめの文=%q", want, c["text"])
	check(t, c["text"] == want && !strings.Contains(want, "写す"), "画面の確かめの文が、写しの文と同じではありません")
}

// AC-0017-19-WAITING
func TestAC_0017_19_Waiting(t *testing.T) {
	w, a, b := sharing(t)
	p := withTray(t, w, a)
	c := p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
	var again, check2 map[string]any
	a.Trouble.GetErr = func(key string) error {
		w.Clock.Advance(10 * time.Second) // 保管庫の返事が 10 秒遅れる
		if strings.HasPrefix(key, "f/") && again == nil {
			// 答えが返る前に、もう一度「ファイルを消す」を押す
			check2 = p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
			again = p.do("item delete", map[string]any{"name": "a", "token": c["token"]}).(map[string]any)
		}
		return nil
	}
	ans := p.do("item delete", map[string]any{"name": "a", "token": c["token"]}).(map[string]any)
	a.Trouble.GetErr = nil
	p.until(time.Minute, "PC B からも消える", func() bool { return b.Missing(L1) })
	t.Logf("実際: 待つ間に押した=%v・%v、答え=%v %q、保管庫の消す前の版=%d", check2, again, ans["kind"], ans["text"], countPrefix(w, "b/"))
	check(t, check2["text"] == application.Deleting && check2["ask"] != true, "待つ間に確かめの窓を出しました")
	check(t, again["text"] == application.Deleting && again["kind"] == "busy", "待つ間に消す口をもう一度呼びました")
	check(t, ans["kind"] == "delete" && countPrefix(w, "b/") == 1, "消せないか、消す前の版が 1 つではありません")
}

// AC-0017-21-PREVIEW-REFUSED-BUTTON
func TestAC_0017_21_PreviewRefusedButton(t *testing.T) {
	t.Run("ネットが切れている", func(t *testing.T) {
		w, a, _ := sharing(t)
		p := withTray(t, w, a)
		a.Offline()
		writes := w.Cloud.Writes
		c := p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
		t.Logf("実際: 確かめの窓を出す=%v、文=%q", c["ask"], c["text"])
		check(t, c["ask"] == false && strings.Contains(str(c["text"]), "ネットにつながっていないので消せません") && w.Cloud.Writes == writes && a.Has(L1, "v1"), "窓を出したか、理由が出ないか、変わりました")
	})
	t.Run("ほかの PC が消していた", func(t *testing.T) {
		w, a, b := sharing(t)
		p := withTray(t, w, a)
		_ = b.Delete("a")
		p.until(time.Minute, "PC A にも届く", func() bool { return a.Missing(L1) })
		writes := w.Cloud.Writes
		c := p.do("delete-check", map[string]any{"name": "a"}).(map[string]any)
		t.Logf("実際: 確かめの窓を出す=%v、文=%q", c["ask"], c["text"])
		check(t, c["ask"] == false && strings.Contains(str(c["text"]), "すでに消えているか") && w.Cloud.Writes == writes, "窓を出したか、「消すファイルが無い」の文が出ないか、変わりました")
	})
}

const (
	poolPath = "/mnt/pool/x/.claude/settings.json"
	poolDir  = "/mnt/pool"
)

// unmounted は、項目 a の置き場所がマウントの下にあり、トレイが「動いている」PC で、マウントを外した直後の場面です。
func unmounted(t *testing.T) *trayPC {
	t.Helper()
	w := world()
	a := w.AddDevice("desk", pass)
	a.Tolerant = true
	a.FS.Mount(poolDir, "fuse.mergerfs")
	a.Write(poolPath, "v1")
	a.AddItem("a", poolPath)
	w.Settle()
	p := withTray(t, w, a)
	w.Settle()
	if p.parts.icon != domain.IconOK {
		t.Fatalf("前提：アイコンが「動いている」ではありません（%s）", p.parts.icon)
	}
	a.FS.Unmount(poolDir)
	return p
}

// AC-0010-32-UNCOPYABLE-MENU
func TestAC_0010_32_UncopyableMenu(t *testing.T) {
	p := unmounted(t)
	p.w.Step(60 * time.Second)
	at60 := p.tray.Menu()
	p.w.Step(6 * time.Second)
	at66 := p.tray.Menu()
	want := "同期できない場所：a（.claude/settings.json、マウントが外れている。マウントし直すか、置き場所を指定し直してください）"
	t.Logf("実際: 60 秒=%q、66 秒=%q・%q、アイコン=%s、通知=%v", at60.Places, at66.Places, at66.Details, p.parts.icon, p.parts.notes)
	check(t, len(at60.Places) == 0 && at60.Details == "", "60 秒の時点でメニューに出ました")
	check(t, len(at66.Places) == 1 && at66.Places[0] == want && at66.Details == "詳しくは状態の画面", "66 秒の時点でメニューに出ません")
	check(t, p.parts.icon == domain.IconOK && at66.Icon == domain.IconOK && len(p.parts.notes) == 0 && !strings.Contains(strings.Join(at66.Places, ""), "写す"), "アイコンが変わったか、通知が頼まれたか、「写す」があります")
}

// AC-0010-33-UNCOPYABLE-VIEW
func TestAC_0010_33_UncopyableView(t *testing.T) {
	p := unmounted(t)
	p.w.Step(66 * time.Second)
	s := p.do("status", nil).(map[string]any)
	rows, _ := s["uncopyable"].([]any)
	var out strings.Builder
	cli := &rpres.CLI{Engine: p.Engine, Out: &out, In: bufio.NewReader(strings.NewReader(""))}
	if err := cli.Status(false); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 画面の表=%v、tomonari status=%q", rows, out.String())
	check(t, len(rows) == 1, "画面の表に 1 行出ていません")
	if len(rows) == 1 {
		r := rows[0].(map[string]any)
		line := "項目: " + str(r["item"]) + "　置き場所: " + str(r["path"]) + "　理由: " + str(r["reason"]) + "　直し方: " + str(r["fix"])
		check(t, r["item"] == "a" && r["path"] == poolPath && r["reason"] == "マウントが外れている" && str(r["fix"]) != "", "表の欄が違います")
		check(t, strings.Contains(out.String(), line), "tomonari status と同じ中身ではありません")
	}
	p.FS.Mount(poolDir, "fuse.mergerfs")
	p.until(5*time.Second, "メニューと画面から a の行が消える", func() bool {
		s := p.do("status", nil).(map[string]any)
		rows, _ := s["uncopyable"].([]any)
		return len(p.tray.Menu().Places) == 0 && p.tray.Menu().Details == "" && len(rows) == 0
	})
}

// countPrefix は、保管庫の中身のうち、名前が prefix で始まるものの数です。
func countPrefix(w *rinfra.World, prefix string) int {
	n := 0
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, prefix) {
			n++
		}
	}
	return n
}
