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

// フォルダーの項目の中のファイルを消す操作（FEAT-0017 の REQ-0017-14〜22・INV-0152）の受入基準のうち、写しの口で確かめるもの。
// 端末の終了コードと聞き方は syncset、画面の窓は desktop の試験で確かめます。

// confirmDelete は、確かめの口を呼んでから、返った版の識別で消す口を呼びます（端末で y と答えたのと同じ）。
func confirmDelete(t *testing.T, d *rinfra.Device, paths ...string) (application.DeletePreview, application.DeleteAnswer) {
	t.Helper()
	p := d.Engine.PreviewDelete("skills", paths...)
	if !p.Ask {
		t.Fatalf("確かめの口が断りました：%+v", p)
	}
	return p, d.Engine.DeleteFile("skills", p.Token, paths...)
}

// AC-0017-30：パスを書くと、そのファイルだけを全 PC から消し、ほかのファイルと置き場所のフォルダーと項目は残る。
func TestAC_0017_30_FolderPath(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	_, ans := confirmDelete(t, a, "a.md")
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(F1 + "/a.md") })
	w.Settle()
	t.Logf("実際: 答え=%s（断った=%v、一部=%v）%q、PC B から消えるまで=%s、残り=%v/%v、戻せる版=%s、項目=%q", ans.Kind, ans.Refused, ans.Partial, ans.Text, took,
		same(a, F1, "b.md", "b", "x/c.md", "c"), same(b, F1, "b.md", "b", "x/c.md", "c"), memberVersions(b, "a.md"), b.ItemState("skills"))
	if ans.Kind != application.DeleteAll || ans.Refused || ans.Partial || !ok || !a.Missing(F1+"/a.md") || !same(a, F1, "b.md", "b", "x/c.md", "c") ||
		!same(b, F1, "b.md", "b", "x/c.md", "c") || !a.FS.HasDir(F1) || !strings.Contains(memberVersions(b, "a.md"), string(domain.BeforeDelete)) || b.ItemState("skills") == "" {
		t.Fatal("パスを書いて消したときの扱いが違います")
	}
}

// AC-0017-31：サブフォルダーを書くと、その下のすべてを消し、空になったサブフォルダーも全 PC で消す。
func TestAC_0017_31_FolderSubfolder(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "x/c.md", "c", "x/y/d.md", "d")
	erase(t, a, "x")
	took, ok := w.Until(time.Minute, func() bool { return b.Missing(F1+"/x/c.md") && b.Missing(F1+"/x/y/d.md") && !b.FS.HasDir(F1+"/x") })
	w.Settle()
	t.Logf("実際: PC B で消えるまで=%s（%v）、x が残る=%v/%v、a.md=%v/%v", took, ok, a.FS.HasDir(F1+"/x"), b.FS.HasDir(F1+"/x"), a.Has(F1+"/a.md", "a"), b.Has(F1+"/a.md", "a"))
	if !ok || a.FS.HasDir(F1+"/x") || a.FS.HasDir(F1+"/x/y") || !a.Has(F1+"/a.md", "a") || !b.Has(F1+"/a.md", "a") || !a.FS.HasDir(F1) || !b.FS.HasDir(F1) {
		t.Fatal("サブフォルダーの消し方が違います")
	}
}

// AC-0017-32：パスを書かなければ、中のすべてを全 PC から消し、置き場所のフォルダーと項目は残る。
func TestAC_0017_32_FolderAll(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	ans := erase(t, a)
	_, ok := w.Until(time.Minute, func() bool {
		return b.Missing(F1+"/a.md") && b.Missing(F1+"/b.md") && b.Missing(F1+"/x/c.md")
	})
	w.Settle()
	t.Logf("実際: 答え=%s %q、PC B から消えた=%v、置き場所=%v/%v、項目=%q", ans.Kind, ans.Text, ok, a.FS.HasDir(F1), b.FS.HasDir(F1), b.ItemState("skills"))
	if ans.Kind != application.DeleteAll || !strings.Contains(ans.Text, "3 個のファイルを全 PC から消しました") || !ok || !a.FS.HasDir(F1) || !b.FS.HasDir(F1) || b.ItemState("skills") == "" {
		t.Fatal("すべてを消したときの扱いが違います")
	}
}

// AC-0017-33：ファイルの項目にパスを書いたときと、使えない形のパスを書いたときは、使い方の誤りとして何も変えずに断る。
func TestAC_0017_33_FileItemPath(t *testing.T) {
	w, a, _ := folderPair(t, "a.md", "a")
	a.Write(L1, "v1")
	a.AddItem("a", L1)
	w.Settle()
	before := w.Cloud.Writes
	for _, c := range []struct{ name, path string }{{"a", "x.md"}, {"skills", "../out.md"}, {"skills", "/etc/x"}, {"skills", "a//b"}, {"skills", "./a"}} {
		p := a.Engine.PreviewDelete(domain.ItemName(c.name), c.path)
		ans := a.Engine.DeleteFile(domain.ItemName(c.name), "", c.path)
		t.Logf("実際: %s %s：確かめ=%v %q、消す=%v %q", c.name, c.path, p.Refused, p.Text, ans.Refused, ans.Text)
		check(t, p.Refused && ans.Refused && strings.Contains(ans.Text, "使い方の誤り"), "使い方の誤りとして断っていません："+c.path)
	}
	check(t, w.Cloud.Writes == before && a.Has(F1+"/a.md", "a") && a.Has(L1, "v1"), "断ったのに変わりました")
}

// AC-0017-34（写しの口の分）：選ぶための一覧には、同期している中のファイルだけが出て、除外に当たるものは出ない。選んだ 2 つだけを消す。
func TestAC_0017_34_FolderList(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.log"}, "a.md", "a", "b.md", "b", "c.md", "c", "d.log", "d")
	list, err := a.Engine.ListDeletable("skills")
	if err != nil {
		t.Fatal(err)
	}
	p, ans := confirmDelete(t, a, "a.md", "b.md")
	_, ok := w.Until(time.Minute, func() bool { return b.Missing(F1+"/a.md") && b.Missing(F1+"/b.md") })
	t.Logf("実際: 一覧=%v（つながっていない=%v）、確かめの文=%q、答え=%s、c.md=%v/%v", list.Paths, list.Offline, p.Text, ans.Kind, a.Has(F1+"/c.md", "c"), b.Has(F1+"/c.md", "c"))
	if strings.Join(list.Paths, ",") != "a.md,b.md,c.md" || list.Offline || !strings.Contains(p.Text, "2 個のファイル") || !ok || !a.Has(F1+"/c.md", "c") || !b.Has(F1+"/c.md", "c") {
		t.Fatal("選んで消すときの扱いが違います")
	}
}

// AC-0017-35：確かめの文に、項目の名前・数・30 日戻せること・フォルダーと項目が残ることが入り、「写す」は無い。
func TestAC_0017_35_FolderConfirmText(t *testing.T) {
	_, a, _ := folderPair(t, "a.md", "a", "b.md", "b", "c.md", "c")
	p := a.Engine.PreviewDelete("skills")
	t.Logf("実際: 答えの種類=%s、確かめの文=%q", p.Kind, p.Text)
	for _, want := range []string{"skills", "3 個のファイルを全 PC から消します", "30 日のあいだ戻せます", "フォルダーと項目は残り", "ファイルを作り直せばまた同期します"} {
		check(t, strings.Contains(p.Text, want), "確かめの文に「"+want+"」がありません")
	}
	check(t, p.Kind == application.DeleteAll && p.Ask && p.Token != "" && !strings.Contains(p.Text, "写す") && same(a, F1, "a.md", "a", "b.md", "b", "c.md", "c"), "答えが違うか、「写す」があるか、変わりました")
}

// AC-0017-36：除外に当たるファイルと、まだ共有されていないファイルは消さず、理由を添える。
func TestAC_0017_36_FolderExcluded(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	put(a, F1, "x/a.md", "a", "x/b.log", "A の記録")
	put(b, F1, "x/b.log", "B の記録")
	a.AddFolderWith("skills", []string{"*.log"}, F1)
	shareFolder(t, w, b, F1)
	w.Until(2*time.Minute, func() bool { return b.Has(F1+"/x/a.md", "a") })
	w.Settle()
	a.Stopped = true
	a.Write(F1+"/x/n.md", "まだ送っていない")
	ans := w.Terminal(a).Engine.DeleteFile("skills", "", "x")
	a.Stopped = false
	_, ok := w.Until(time.Minute, func() bool { return b.Missing(F1 + "/x/a.md") })
	t.Logf("実際: 答え=%q、PC B から消えた=%v、b.log=%q/%q、n.md=%q", ans.Text, ok, mustRead(a, F1+"/x/b.log"), mustRead(b, F1+"/x/b.log"), mustRead(a, F1+"/x/n.md"))
	if !ok || !a.Missing(F1+"/x/a.md") || !a.Has(F1+"/x/b.log", "A の記録") || !b.Has(F1+"/x/b.log", "B の記録") || !a.Has(F1+"/x/n.md", "まだ送っていない") ||
		!strings.Contains(ans.Text, "x/b.log：除外に当たるので消しません") || !strings.Contains(ans.Text, "x/n.md：まだ共有されていないので消しません") {
		t.Fatal("消さないファイルの扱いが違います")
	}
}

// AC-0017-37：消すファイルが無ければ「消すファイルが無い」と答えて何も変えない。どれにも当たらないパスは「見つかりません」と示す。
func TestAC_0017_37_FolderNothing(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	erase(t, b)
	w.Until(time.Minute, func() bool { return a.Missing(F1+"/a.md") && a.Missing(F1+"/b.md") })
	w.Settle()
	before := len(w.Cloud.Objects())
	none := a.Engine.DeleteFile("skills", "")
	after := len(w.Cloud.Objects())
	a.Write(F1+"/k.md", "k")
	w.Until(time.Minute, func() bool { return b.Has(F1+"/k.md", "k") })
	w.Settle()
	before2 := len(w.Cloud.Objects())
	miss := a.Engine.DeleteFile("skills", "", "z.md")
	t.Logf("実際: すべて消えた後=%s %q（版の数 %d→%d）、z.md=%s %q（版の数 %d→%d）", none.Kind, none.Text, before, after, miss.Kind, miss.Text, before2, len(w.Cloud.Objects()))
	if none.Kind != application.DeleteNothing || none.Refused || after != before || miss.Kind != application.DeleteNothing || miss.Refused || !strings.Contains(miss.Text, "z.md：見つかりません") ||
		len(w.Cloud.Objects()) != before2 || !a.Has(F1+"/k.md", "k") {
		t.Fatal("消すファイルが無いときの扱いが違います")
	}
}

// AC-0017-38：除外の記載・この PC の中の覚えが読めずに止まっている、除外をまだ読み終えていない、ネットが切れているときは、何も変えずに断る。
func TestAC_0017_38_FolderRefuse(t *testing.T) {
	try := func(name string, w *rinfra.World, d *rinfra.Device, want string) {
		t.Helper()
		before := memberState(w)
		p := d.Engine.PreviewDelete("skills")
		ans := d.Engine.DeleteFile("skills", "")
		t.Logf("実際: %s：確かめ=%v %q、消す=%v %q", name, p.Refused, p.Text, ans.Refused, ans.Text)
		if !p.Refused || !ans.Refused || !strings.Contains(ans.Text, want) || memberState(w) != before || !d.Has(F1+"/a.md", "a") {
			t.Errorf("%s：断られないか、理由が違うか、変わりました", name)
		}
	}
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b")
	b.Tolerant = true
	b.Offline()
	try("ネットが切れている", w, b, "ネットにつながっていない")
	b.Online()
	w.Settle()
	exclude(t, a, "*.key")
	w.Step(time.Minute)
	failExcludes(b, func() bool { return true })
	try("除外を読み終えていない", w, b, "いまは消せません")
	b.Trouble.GetErr = nil
	key := ""
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "x/") {
			key = k
		}
	}
	if _, err := a.Engine.Vault.Put(key+"0", []byte("壊れた記載"), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	w.Step(3 * time.Minute)
	try("除外の記載が読めない", w, b, "同期を止めている")

	w, _, b = folderPair(t, "a.md", "a", "b.md", "b")
	spoil(t, w, b, nil)
	try("この PC の中の覚えが読めない", w, b, "同期の覚えを読めません")
}

// AC-0017-39：消したことで空になったサブフォルダーだけを消し、除外に当たるファイルか飛ばしたものが残るサブフォルダーと、
// 初めから空のフォルダーは残す。
func TestAC_0017_39_FolderSubfolderKeep(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	put(a, F1, "x/a.md", "a", "x/b.log", "記録", "y/c.md", "c")
	a.FS.Mkdir(F1 + "/e")
	a.AddFolderWith("skills", []string{"*.log"}, F1)
	shareFolder(t, w, b, F1)
	w.Until(2*time.Minute, func() bool { return b.Has(F1+"/y/c.md", "c") && b.Has(F1+"/x/a.md", "a") })
	b.FS.Links[F1+"/y/l"] = "/etc"
	w.Settle()
	erase(t, a, "x/a.md", "y/c.md")
	_, ok := w.Until(time.Minute, func() bool { return b.Missing(F1+"/y/c.md") && b.Missing(F1+"/x/a.md") })
	w.Settle()
	t.Logf("実際: PC A の x=%v・y=%v・e=%v、PC B の y=%v、置き場所=%v", a.FS.HasDir(F1+"/x"), a.FS.HasDir(F1+"/y"), a.FS.HasDir(F1+"/e"), b.FS.HasDir(F1+"/y"), a.FS.HasDir(F1))
	if !ok || !a.FS.HasDir(F1+"/x") || a.FS.HasDir(F1+"/y") || !b.FS.HasDir(F1+"/y") || !a.FS.HasDir(F1+"/e") || !a.FS.HasDir(F1) {
		t.Fatal("空になったサブフォルダーの扱いが違います")
	}
}

// AC-0017-40：選び待ちの PC で消すと、対象に当たる違うファイルの手元と保管庫の中身を残して選び待ちから外し、残りは選び待ちのまま。
func TestAC_0017_40_FolderPending(t *testing.T) {
	for _, both := range []bool{false, true} {
		w, a, c := newcomer(t, []string{"a.md", "Y", "b.md", "b"}, []string{"a.md", "X", "b.md", "Cb"})
		w.Step(time.Minute)
		was := asked(c)
		paths := []string{"a.md"}
		if both {
			paths = append(paths, "b.md")
		}
		erase(t, c, paths...)
		_, ok := w.Until(time.Minute, func() bool { return a.Missing(F1+"/a.md") && c.Missing(F1+"/a.md") })
		w.Settle()
		kept := memberVersions(c, "a.md")
		t.Logf("実際: 両方=%v：初めの一覧=%q、消えた=%v、a.md の戻せる版=%s、残りの一覧=%q、b.md=%q/%q", both, was, ok, kept, asked(c), mustRead(a, F1+"/b.md"), mustRead(c, F1+"/b.md"))
		if was != "違う：a.md,b.md｜無い：" || !ok || strings.Count(kept, string(domain.BeforeDelete)) != 2 {
			t.Fatal("選び待ちで消したときの扱いが違います")
		}
		if both {
			check(t, asked(c) == "" && a.Missing(F1+"/b.md") && c.Missing(F1+"/b.md") && strings.Count(memberVersions(c, "b.md"), string(domain.BeforeDelete)) == 2, "選び待ちが終わっていません")
		} else {
			check(t, asked(c) == "違う：b.md｜無い：" && a.Has(F1+"/b.md", "b") && c.Has(F1+"/b.md", "Cb"), "残りが選び待ちのままになっていません")
		}
	}
}

// AC-0017-41：一部の中のファイルで消した印を置けなければ、そのファイルを残してほかを消し、答えに数と理由を添える。もう一度で残りを消す。
func TestAC_0017_41_FolderPartial(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "c.md", "c")
	key := ""
	for k := range w.Cloud.Objects() {
		if path, _, _ := memberAt(t, w, a, k); strings.HasPrefix(k, "m/") && path == "b.md" {
			key = k
		}
	}
	if key == "" {
		t.Fatal("用意：b.md の置き場所が分かりません")
	}
	clash := true
	a.Trouble.PutErr = func(k string) error {
		if k == key && clash {
			return domain.ErrPrecondition
		}
		return nil
	}
	first := a.Engine.DeleteFile("skills", "")
	clash = false
	_, ok := w.Until(time.Minute, func() bool { return b.Missing(F1+"/a.md") && b.Missing(F1+"/c.md") })
	keptB := b.Has(F1+"/b.md", "b") && a.Has(F1+"/b.md", "b")
	// 消せずに残った b.md の、消す前の版が増えていない（ぶつかってやり直した回と、断ったときに置いた分を片付けた。INV-0151 の (5)）。
	keptVersions := memberVersions(a, "b.md")
	second := a.Engine.DeleteFile("skills", "")
	_, ok2 := w.Until(time.Minute, func() bool { return b.Missing(F1+"/b.md") && a.Missing(F1+"/b.md") })
	afterVersions := memberVersions(a, "b.md")
	t.Logf("実際: 1 回目=%s（一部=%v、断った=%v）%q、a・c が消えた=%v、b が残った=%v、1 回目の後の b の戻せる版=%s、2 回目=%s（一部=%v）%q、b が消えた=%v、2 回目の後の b の戻せる版=%s",
		first.Kind, first.Partial, first.Refused, first.Text, ok, keptB, keptVersions, second.Kind, second.Partial, second.Text, ok2, afterVersions)
	if !first.Partial || first.Refused || !strings.Contains(first.Text, "1 個のファイルは、保管庫に届かずに消せませんでした") || !ok || !keptB ||
		second.Kind != application.DeleteAll || second.Partial || second.Refused || !ok2 {
		t.Fatal("一部を消せなかったときの扱いが違います")
	}
	if strings.Count(keptVersions, string(domain.BeforeDelete)) != 0 || strings.Count(afterVersions, string(domain.BeforeDelete)) != 1 {
		t.Fatal("消せなかったファイルの消す前の版が残りすぎています")
	}
}

// memberAt は、保管庫の名前 k の中のファイルのパスです。
func memberAt(t *testing.T, w *rinfra.World, d *rinfra.Device, k string) (path string, exists bool, content string) {
	t.Helper()
	o, ok := w.Cloud.Objects()[k]
	if !ok {
		return "", false, ""
	}
	var env struct {
		Q string `json:"q"`
		E bool   `json:"e"`
		C []byte `json:"c"`
	}
	plain, err := d.Engine.Cipher.Open(o.Data)
	if err != nil || json.Unmarshal(plain, &env) != nil {
		return "", false, ""
	}
	return env.Q, env.E, string(env.C)
}

// AC-0017-42：1 回の消す操作で消したものは、まとめて戻す操作で 1 回で戻る。
func TestAC_0017_42_FolderTogether(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "x/c.md", "c")
	erase(t, a)
	w.Until(time.Minute, func() bool { return b.Missing(F1+"/a.md") && b.Missing(F1+"/x/c.md") })
	w.Settle()
	id := versionOf(t, b, "a.md")
	plan, err := b.Engine.PlanRestore("skills", id)
	if err != nil {
		t.Fatal(err)
	}
	n, err := b.Engine.RestoreTogether("skills", id)
	took, ok := w.Until(3*time.Minute, func() bool {
		return same(a, F1, "a.md", "a", "b.md", "b", "x/c.md", "c") && same(b, F1, "a.md", "a", "b.md", "b", "x/c.md", "c")
	})
	t.Logf("実際: 示した数=%d、戻した数=%d（%v）、戻るまで=%s（%v）", plan.Files, n, err, took, ok)
	if plan.Files != 3 || n != 3 || err != nil || !ok {
		t.Fatal("まとめて戻っていません")
	}
}

// AC-0017-43：消した後に、常駐がファイルを作り直さず、保管庫は消した印のまま。
func TestAC_0017_43_FolderNotRestored(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "k.md", "k")
	erase(t, a, "a.md")
	w.Step(30 * time.Second)
	found, exists, _ := vaultMember(t, w, a, "a.md")
	t.Logf("実際: PC A の a.md が無い=%v、保管庫=あり%v・中身%v、PC B の a.md が無い=%v", a.Missing(F1+"/a.md"), found, exists, b.Missing(F1+"/a.md"))
	if !a.Missing(F1+"/a.md") || !found || exists || !b.Missing(F1+"/a.md") {
		t.Fatal("消した後に作り直しました")
	}
}

// AC-0017-44：マウントが外れた置き場所は変えずに残し、マウントし直したら、届いている消した印を当てはめる。
func TestAC_0017_44_FolderUncopyableKept(t *testing.T) {
	w, a, _ := drivePair(t, "a.md", "a", "k.md", "k")
	a.FS.Mkdir(F2)
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(2*time.Minute, func() bool { return a.Has(F2+"/a.md", "a") })
	w.Settle()
	unplug(a, false)
	w.Settle()
	ans := erase(t, a, "a.md")
	gone, under := a.Missing(F2+"/a.md"), underMount(a)
	puts := memberPuts(w)
	plug(a)
	took, ok := w.Until(10*time.Second, func() bool { return a.Missing(EXT + "/a.md") })
	w.Settle()
	t.Logf("実際: 答え=%q、L2 から消えた=%v、マウント先の下=%v、マウントし直してから L1 で消えるまで=%s（%v）、保管庫へ送った数=%d→%d", ans.Text, gone, under, took, ok, puts, memberPuts(w))
	if !gone || len(under) != 0 || !ok || memberPuts(w) != puts {
		t.Fatal("同期できない置き場所の扱いが違います")
	}
}
