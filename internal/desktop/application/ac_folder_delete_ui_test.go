package application_test

import (
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/desktop/application"
	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// フォルダーの項目の中のファイルを消す操作（FEAT-0017 の REQ-0017-14〜22・INV-0311・POL-0009）の受入基準のうち、
// 端末のコマンド（引数の読み方・終了コード）と画面（選ぶ窓・確かめの窓）で確かめるもの。写しの口の判定は
// internal/replication/infrastructure/ac_folder_delete_test.go で確かめます。選ぶ窓の「やめる」・閉じるは、
// 画面がその後に何も呼ばないことで表します（spec/detail/features.md の「受入基準の検査のしかた」）。

// AC-0017-30-FOLDER-PATH（端末）
func TestAC_0017_30_FolderPathTerminal(t *testing.T) {
	_, a, p := joined(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	r := runItem(a, "y\n", true, "delete", "skills", "a.md")
	took := p.until(time.Minute, "PC B から a.md が消える", func() bool { return p.Missing(F1 + "/a.md") })
	t.Logf("実際: 出力=%q、終了コード=%d、PC B まで=%s、b.md=%v/%v、x/c.md=%v/%v、項目=%q", r.out, r.code, took,
		a.Has(F1+"/b.md", "b"), p.Has(F1+"/b.md", "b"), a.Has(F1+"/x/c.md", "c"), p.Has(F1+"/x/c.md", "c"), a.ItemState("skills"))
	check(t, r.code == 0 && strings.Contains(r.out, "消しますか [y/N]") && strings.Contains(r.out, "1 個のファイルを全 PC から消しました"), "答えか終了コードが違います")
	check(t, a.Missing(F1+"/a.md") && a.Has(F1+"/b.md", "b") && p.Has(F1+"/b.md", "b") && a.Has(F1+"/x/c.md", "c") && p.Has(F1+"/x/c.md", "c") &&
		a.FS.HasDir(F1) && a.ItemState("skills") != "", "a.md だけが消えていないか、フォルダーか項目が残っていません")
}

// AC-0017-32-FOLDER-ALL（端末）
func TestAC_0017_32_FolderAllTerminal(t *testing.T) {
	_, a, p := joined(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	r := runItem(a, "", false, "delete", "skills", "--yes")
	p.until(time.Minute, "PC B から 3 つが消える", func() bool {
		return p.Missing(F1+"/a.md") && p.Missing(F1+"/b.md") && p.Missing(F1+"/x/c.md")
	})
	t.Logf("実際: 出力=%q、終了コード=%d、フォルダー=%v/%v、項目=%q", r.out, r.code, a.FS.HasDir(F1), p.FS.HasDir(F1), a.ItemState("skills"))
	check(t, r.code == 0 && strings.Contains(r.out, "skills の中の 3 個のファイルを全 PC から消しました") && !strings.Contains(r.out, "[y/N]"), "答えか終了コードが違います")
	check(t, a.FS.HasDir(F1) && p.FS.HasDir(F1) && a.ItemState("skills") != "", "フォルダーか項目が残っていません")
}

// AC-0017-33-FILE-ITEM-PATH（端末：2 つ目からの引数をパスとして写しの口に渡し、使い方の誤りなら終了コード 1）
func TestAC_0017_33_FileItemPathTerminal(t *testing.T) {
	w, a, p := joined(t, "a.md", "a")
	a.Write(delL1, "v1")
	a.AddItem("a", delL1)
	w.Settle()
	cases := [][]string{{"a", "x.md"}, {"skills", "../out.md"}, {"skills", "/etc/x"}, {"skills", "a//b"}, {"skills", "./a"}}
	for _, c := range cases {
		writes := w.Cloud.Writes
		r := runItem(a, "", false, append([]string{"delete"}, append(c, "--yes")...)...)
		w.Settle()
		t.Logf("実際: %v → 出力=%q、終了コード=%d、消す口=%d、保管庫へ書いた回数=%d", c, r.out, r.code, r.deletes, w.Cloud.Writes-writes)
		check(t, r.code == 1 && strings.Contains(r.out, "使い方の誤り") && r.deletes == 0 && w.Cloud.Writes == writes, "%v を使い方の誤りとして断っていません", c)
	}
	check(t, a.Has(delL1, "v1") && a.Has(F1+"/a.md", "a") && p.Has(F1+"/a.md", "a"), "置き場所が変わりました")
}

// excludedJoined は、skills（a.md・b.md・c.md と、除外 *.log に当たる d.log）を desk と、トレイの出ている laptop が同期している場です。
func excludedJoined(t *testing.T) (*rinfra.World, *rinfra.Device, *trayPC) {
	t.Helper()
	w := world()
	a, b := w.AddDevice("desk", pass), w.AddDevice("laptop", pass)
	put(a, F1, "a.md", "a", "b.md", "b", "c.md", "c", "d.log", "d")
	a.AddFolderWith("skills", []string{"*.log"}, F1)
	w.Step(time.Minute)
	p := withTray(t, w, b)
	p.FS.Mkdir(F1)
	p.do("item set-location", map[string]any{"name": "skills", "path": F1})
	p.until(5*time.Minute, "用意：そろった", func() bool { return p.Has(F1+"/a.md", "a") && p.Has(F1+"/b.md", "b") && p.Has(F1+"/c.md", "c") })
	w.Settle()
	return w, a, p
}

// AC-0017-34-FOLDER-BUTTON
func TestAC_0017_34_FolderButton(t *testing.T) {
	w, a, p := excludedJoined(t)
	list := p.do("delete-list", map[string]any{"name": "skills"}).(map[string]any)
	writes := w.Cloud.Writes
	w.Settle() // 選ぶ窓で「やめる」：何も呼ばない
	stopped := p.calls["delete-check"] == 0 && p.calls["item delete"] == 0 && w.Cloud.Writes == writes && a.Has(F1+"/a.md", "a") && p.Has(F1+"/a.md", "a")
	p.do("delete-list", map[string]any{"name": "skills"})
	paths := []string{"a.md", "b.md"}
	c := p.do("delete-check", map[string]any{"name": "skills", "paths": paths}).(map[string]any)
	ans := p.do("item delete", map[string]any{"name": "skills", "token": c["token"], "paths": paths}).(map[string]any)
	p.until(time.Minute, "a.md と b.md が全 PC から消える", func() bool {
		return a.Missing(F1+"/a.md") && a.Missing(F1+"/b.md") && p.Missing(F1+"/a.md") && p.Missing(F1+"/b.md")
	})
	w.Settle()
	t.Logf("実際: 選ぶ窓の一覧=%v（%v）、やめたときに変わらない=%v、確かめの文=%q、答え=%v %q、c.md=%v/%v", list["paths"], list["note"], stopped, c["text"], ans["kind"], ans["text"],
		a.Has(F1+"/c.md", "c"), p.Has(F1+"/c.md", "c"))
	check(t, strings.Join(texts(list["paths"]), ",") == "a.md,b.md,c.md" && list["note"] == nil, "選ぶ窓の一覧が違います")
	check(t, stopped, "選ぶ窓でやめた後に、呼んだか変わりました")
	check(t, c["ask"] == true && strings.Contains(str(c["text"]), "2 個のファイル"), "確かめの窓の文に 2 個が出ません")
	check(t, ans["refused"] == false && ans["partial"] == false && a.Has(F1+"/c.md", "c") && p.Has(F1+"/c.md", "c"), "c.md が残っていません")
}

// AC-0017-35-FOLDER-CONFIRM-TEXT（端末と画面で同じ文）
func TestAC_0017_35_FolderConfirmTextBoth(t *testing.T) {
	_, a, p := joined(t, "a.md", "a", "b.md", "b", "c.md", "c")
	r := runItem(p.Device, "n\n", true, "delete", "skills")
	c := p.do("delete-check", map[string]any{"name": "skills"}).(map[string]any)
	text := str(c["text"])
	t.Logf("実際: 画面の文=%q、端末の出力=%q", text, r.out)
	for _, want := range []string{"skills", "3 個のファイルを全 PC から消します", "30 日のあいだ戻せます", "フォルダーと項目は残り", "ファイルを作り直せばまた同期します"} {
		check(t, strings.Contains(text, want), "確かめの文に「%s」がありません", want)
	}
	check(t, strings.HasPrefix(r.out, text+"\n") && !strings.Contains(text, "写す") && r.code == 0 && a.Has(F1+"/a.md", "a"), "端末と画面で文が違うか、「写す」があるか、変わりました")
}

// AC-0017-37-FOLDER-NOTHING（端末の終了コード）
func TestAC_0017_37_FolderNothingTerminal(t *testing.T) {
	w, a, p := joined(t, "a.md", "a")
	miss := runItem(a, "", false, "delete", "skills", "z.md", "--yes")
	if ans := p.Engine.DeleteFile("skills", ""); ans.Refused {
		t.Fatalf("用意：消せません：%q", ans.Text)
	}
	p.until(time.Minute, "用意：PC A からも消える", func() bool { return a.Missing(F1 + "/a.md") })
	w.Settle()
	objects := len(w.Cloud.Objects())
	none := runItem(a, "", false, "delete", "skills", "--yes")
	t.Logf("実際: z.md=%q（%d）、すべて消えた後=%q（%d）、版の数=%d→%d", miss.out, miss.code, none.out, none.code, objects, len(w.Cloud.Objects()))
	check(t, miss.code == 0 && strings.Contains(miss.out, "z.md：見つかりません") && miss.deletes == 0, "見つからないパスの扱いが違います")
	check(t, none.code == 0 && none.deletes == 0 && len(w.Cloud.Objects()) == objects && !strings.Contains(none.out, "[y/N]"), "消すファイルが無いときの扱いが違います")
}

// AC-0017-38-FOLDER-REFUSE（端末の終了コードと画面：ネットが切れている場面。ほかの場面の判定は写しの試験）
func TestAC_0017_38_FolderRefuseBoth(t *testing.T) {
	w, a, p := joined(t, "a.md", "a")
	p.Offline()
	writes := w.Cloud.Writes
	list := p.do("delete-list", map[string]any{"name": "skills"}).(map[string]any)
	c := p.do("delete-check", map[string]any{"name": "skills"}).(map[string]any)
	r := runItem(p.Device, "", false, "delete", "skills", "--yes")
	t.Logf("実際: 選ぶ窓=%v %v、画面の確かめ=%v %q、端末=%q（%d）", list["paths"], list["note"], c["ask"], c["text"], r.out, r.code)
	check(t, strings.Join(texts(list["paths"]), ",") == "a.md" && list["note"] == application.OfflineDeleteNote, "つながっていないときの選ぶ窓が違います")
	check(t, c["ask"] == false && c["kind"] == "refused" && strings.Contains(str(c["text"]), "ネットにつながっていない"), "画面が理由を示して断っていません")
	check(t, r.code == 1 && strings.Contains(r.out, str(c["text"])) && r.deletes == 0, "端末が同じ理由で断らないか、終了コードが 1 ではありません")
	check(t, w.Cloud.Writes == writes && a.Has(F1+"/a.md", "a") && p.Has(F1+"/a.md", "a"), "変わりました")
}

// AC-0017-41-FOLDER-PARTIAL（端末の終了コード）
func TestAC_0017_41_FolderPartialTerminal(t *testing.T) {
	w, a, p := joined(t, "a.md", "a", "b.md", "b", "c.md", "c")
	stuck, clash := "", true
	a.Trouble.PutErr = func(k string) error { // 最初に消した印を置こうとした中のファイルだけ、ほかの PC の書き込みとぶつかり続ける
		if strings.HasPrefix(k, "m/") && stuck == "" {
			stuck = k
		}
		if k == stuck && clash {
			return rdomain.ErrPrecondition
		}
		return nil
	}
	first := runItem(a, "", false, "delete", "skills", "--yes")
	clash = false
	w.Settle()
	left := 0
	for _, f := range []string{"a.md", "b.md", "c.md"} {
		if p.Has(F1+"/"+f, f[:1]) {
			left++
		}
	}
	second := runItem(a, "", false, "delete", "skills", "--yes")
	p.until(time.Minute, "残りも全 PC から消える", func() bool {
		return p.Missing(F1+"/a.md") && p.Missing(F1+"/b.md") && p.Missing(F1+"/c.md")
	})
	t.Logf("実際: 1 回目=%q（%d）、PC B に残った数=%d、2 回目=%q（%d）", first.out, first.code, left, second.out, second.code)
	check(t, first.code == 1 && strings.Contains(first.out, "1 個のファイルは、保管庫に届かずに消せませんでした") && left == 1, "1 回目の答えか終了コードが違います")
	check(t, second.code == 0, "2 回目の終了コードが 0 ではありません")
}
