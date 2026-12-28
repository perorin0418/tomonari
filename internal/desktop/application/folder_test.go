package application_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	rdomain "github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	sspres "github.com/perorin0418/tomonari/internal/syncset/presentation"
)

const (
	F1  = "/home/u/.claude/skills"
	F2  = "/home/u/work/skills"
	EXT = "/mnt/ext/skills"
)

func put(d *rinfra.Device, root string, files ...string) {
	for i := 0; i+1 < len(files); i += 2 {
		d.Write(root+"/"+files[i], files[i+1])
	}
}

// folders は、skills を F1 で同期している desk と、トレイの出ている laptop です。
func folders(t *testing.T, files ...string) (*rinfra.World, *rinfra.Device, *trayPC) {
	t.Helper()
	w := world()
	a, b := w.AddDevice("desk", pass), w.AddDevice("laptop", pass)
	a.FS.Mkdir(F1)
	put(a, F1, files...)
	a.AddFolder("skills", F1)
	w.Step(time.Minute)
	p := withTray(t, w, b)
	w.Settle()
	return w, a, p
}

// joined は、folders の laptop にも置き場所を指定して、そろった場です。
func joined(t *testing.T, files ...string) (*rinfra.World, *rinfra.Device, *trayPC) {
	t.Helper()
	w, a, p := folders(t, files...)
	p.FS.Mkdir(F1)
	p.do("item set-location", map[string]any{"name": "skills", "path": F1})
	p.until(5*time.Minute, "用意：そろった", func() bool {
		for i := 0; i+1 < len(files); i += 2 {
			if !p.Has(F1+"/"+files[i], files[i+1]) {
				return false
			}
		}
		return true
	})
	w.Settle()
	return w, a, p
}

// item は、画面の状態に出る項目です。
func (p *trayPC) item(name string, args map[string]any) map[string]any {
	p.t.Helper()
	for _, it := range p.do("status", args).(map[string]any)["list"].([]any) {
		if m := it.(map[string]any); m["name"] == name {
			return m
		}
	}
	p.t.Fatalf("画面の状態に %s がありません", name)
	return nil
}

func texts(v any) []string {
	out := []string{}
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

func (p *trayPC) status(args ...string) string {
	p.t.Helper()
	out, err := p.terminal("", append([]string{"status"}, args...)...)
	if err != nil {
		p.t.Fatal(err)
	}
	return out
}

// AC-0011-25：画面では種類を選んで足し、断り方は端末と同じ。
func TestAC_0011_25_Screen(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	p.FS.Mkdir(F1)
	p.do("item add", map[string]any{"name": "a", "kind": "file"})
	none := p.call("item add", map[string]any{"name": "skills", "path": F1})
	p.do("item add", map[string]any{"name": "skills", "kind": "folder", "path": F1})
	it := p.item("skills", nil)
	other := p.call("item add", map[string]any{"name": "a", "kind": "folder"})
	_, err := p.terminal("", "item", "add", "--folder", "a")
	t.Logf("実際: 種類なし=%v %q、足した項目=%v %v、ファイルの項目をフォルダーとして=%q（端末=%v）", none["ok"], none["error"], it["kind"], it["locations"], other["error"], err)
	check(t, none["ok"] == false && strings.Contains(none["error"].(string), "選んで"), "種類を選ばせていません")
	check(t, it["kind"] == "folder" && texts(it["locations"])[0] == F1, "フォルダーの項目になっていません")
	check(t, err != nil && other["ok"] == false && other["error"] == err.Error(), "断り方が端末と違います")
}

// AC-0011-29：形の誤った記載は、手がかりを見て、種類を選んで直す。
func TestAC_0011_29_ScreenRepair(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	p.FS.Mkdir(F1)
	p.do("item add", map[string]any{"name": "skills", "kind": "folder", "path": F1})
	w.Settle()
	files, _ := p.FS.List(rinfra.EntryDir)
	p.Write(rinfra.EntryDir+"/"+files[0], "こわれた")
	w.Settle()
	bad := p.item("skills", nil)
	none := p.call("item add", map[string]any{"name": "skills"})
	p.do("item add", map[string]any{"name": "skills", "kind": bad["hint"]})
	good := p.item("skills", nil)
	t.Logf("実際: 状態=%v、手がかり=%v、種類なし=%q、直した後=%v %v", bad["state"], bad["hint"], none["error"], good["state"], good["kind"])
	check(t, bad["state"] == "invalid" && bad["fixable"] == true && bad["hint"] == "folder", "手がかりがありません")
	check(t, none["ok"] == false && strings.Contains(none["error"].(string), "選んで"), "種類を選ばせていません")
	check(t, good["state"] == "listed" && good["kind"] == "folder", "直っていません")
}

// REQ-0011-02・REQ-0011-14：前の版の PC が外したフォルダーの項目は、画面でも直し方を示し、フォルダーとして足し直せる。
func TestReaddAfterOldVersion(t *testing.T) {
	w := world()
	a := w.AddDevice("desk", pass)
	a.FS.Mkdir(F1)
	a.AddFolder("skills", F1)
	w.Settle()
	a.Write("/tomonari/entries/skills", "tomonari-entry 1\nname skills\nremoved true\n")
	p := withTray(t, w, a)
	w.Settle()
	row := func() map[string]any { // 外した項目は、状態ではなく一覧にだけ出る
		for _, it := range p.do("item list", nil).(map[string]any)["items"].([]any) {
			if m := it.(map[string]any); m["name"] == "skills" {
				return m
			}
		}
		return map[string]any{}
	}
	it := row()
	notes := texts(it["notes"])
	p.do("item add", map[string]any{"name": "skills", "kind": "folder"})
	w.Settle()
	now := row()
	t.Logf("実際: 状態=%v、案内=%q、足し直す種類=%v、足し直した後=%v・%v・案内 %v", it["state"], notes, it["again"], now["state"], now["kind"], texts(now["notes"]))
	check(t, it["state"] == "removed" && slices.Equal(texts(it["again"]), []string{"file", "folder"}) && len(notes) == 1 && strings.Contains(notes[0], "フォルダーの項目として足し直して"), "直し方が出ません")
	check(t, now["state"] == "listed" && now["kind"] == "folder" && len(texts(now["notes"])) == 0, "フォルダーとして足し直せません")
}

// REQ-0011-02：もう一度足すときの種類は、決まっていれば 1 つ、分からなければ 2 つを示す。黙って種類を変えない。
func TestReaddKinds(t *testing.T) {
	again := func(p *trayPC) (string, []string) {
		for _, it := range p.do("item list", nil).(map[string]any)["items"].([]any) {
			if m := it.(map[string]any); m["name"] == "skills" {
				return fmt.Sprint(m["state"]), texts(m["again"])
			}
		}
		return "", nil
	}
	const old = "tomonari-entry 1\nname skills\nremoved true\n"
	for _, c := range []struct {
		name string
		make func(w *rinfra.World, a *rinfra.Device)
		want []string
	}{
		{"ファイルとして外した", func(_ *rinfra.World, a *rinfra.Device) { a.AddItem("skills"); takeOff(t, a, "skills") }, []string{"file"}},
		{"フォルダーとして外した", func(_ *rinfra.World, a *rinfra.Device) { a.AddFolder("skills"); takeOff(t, a, "skills") }, []string{"folder"}},
		{"フォルダーの置き場所が残っている", func(w *rinfra.World, a *rinfra.Device) {
			a.FS.Mkdir(F1)
			a.AddFolder("skills", F1)
			w.Settle()
			a.Write("/tomonari/entries/skills", old)
		}, []string{"file", "folder"}},
		{"置き場所は無く、除外の記載がある", func(w *rinfra.World, a *rinfra.Device) {
			a.AddFolderWith("skills", []string{"*.log"})
			w.Settle()
			a.Write("/tomonari/entries/skills", old)
		}, []string{"file", "folder"}},
	} {
		w := world()
		a := w.AddDevice("desk", pass)
		c.make(w, a)
		p := withTray(t, w, a)
		w.Settle()
		state, got := again(p)
		t.Logf("実際: %s：状態=%s、足し直せる種類=%v", c.name, state, got)
		check(t, state == "removed" && slices.Equal(got, c.want), "足し直せる種類が違います")
	}
}

func takeOff(t *testing.T, a *rinfra.Device, name string) {
	t.Helper()
	if _, err := a.List.Remove(name); err != nil {
		t.Fatal(err)
	}
}

// AC-0011-30：種類が合わない置き場所は、端末と画面の状態に、直し方と一緒に出る。
func TestAC_0011_30_KindView(t *testing.T) {
	w := world()
	a, b := w.AddDevice("desk", pass), w.AddDevice("laptop", pass)
	a.Offline()
	b.Offline()
	w.Settle()
	a.FS.Mkdir(F1)
	put(a, F1, "x.md", "x")
	a.AddFolder("a", F1)
	w.Step(time.Minute)
	b.Write(L1, "v")
	b.AddItem("a", L1)
	w.Settle()
	a.Online()
	b.Online()
	p := withTray(t, w, a)
	w.Step(90 * time.Second)
	w.Step(90 * time.Second)
	notes := texts(p.item("a", nil)["notes"])
	out := &bytes.Buffer{}
	if err := (&sspres.CLI{Service: a.List, Out: out}).Status(); err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 種類=%v、置き場所=%v、画面=%q、端末=%q", p.item("a", nil)["kind"], p.item("a", nil)["locations"], notes, out)
	stopped := p.item("a", nil)["stopped"]
	t.Logf("実際: 止めている項目がある=%v", stopped)
	check(t, stopped == true, "同期していないのに、同じ中身に保っていると示します")
	for _, want := range []string{F1, "種類が合わない", "戻せる版も消えました", "指定し直すか"} {
		check(t, len(notes) == 1 && strings.Contains(notes[0], want) && strings.Contains(out.String(), want), "%q が出ていません", want)
	}
}

// AC-0012-31：除外を足す前に、端末と同じ数を見せる。足すと、一覧の両方に出る。
func TestAC_0012_31_Screen(t *testing.T) {
	w, a, p := joined(t, "a.log", "a", "b.log", "b", "k.md", "k")
	a.Remove(F1 + "/b.log")
	p.until(time.Minute, "消えた", func() bool { return p.Missing(F1 + "/b.log") })
	w.Settle()
	args := map[string]any{"name": "skills", "excludes": []string{"*.log"}}
	ask := p.call("item exclude", args)
	term, err := p.terminal("n\n", "item", "exclude", "skills", "*.log")
	before := texts(p.item("skills", nil)["excludes"])
	args["yes"] = true
	p.do("item exclude", args)
	after := texts(p.item("skills", nil)["excludes"])
	list, _ := p.terminal("", "item", "list")
	t.Logf("実際: 確かめ=%v %q、端末=%q（%v）、足す前=%v、後=%v、端末の一覧=%q", ask["ask"], ask["error"], term, err, before, after, list)
	check(t, ask["ask"] == "confirm" && strings.Contains(term, ask["error"].(string)) && strings.Contains(term, "1 個のファイル") && strings.Contains(term, "1 個の版"), "数が端末と違います")
	check(t, len(before) == 0 && slices.Equal(after, []string{"*.log"}) && strings.Contains(list, "*.log"), "一覧に出ていません")
}

// AC-0012-21：除外を足す前に数を示し、了承しなければ何も変えない。
func TestAC_0012_21_Count(t *testing.T) {
	w, a, p := joined(t, "a.log", "a", "x/b.log", "b", "c.md", "c", "1.log", "1", "2.log", "2", "3.log", "3")
	for _, n := range []string{"1.log", "2.log", "3.log"} {
		a.Remove(F1 + "/" + n)
	}
	p.until(time.Minute, "消えた", func() bool { return p.Missing(F1+"/1.log") && p.Missing(F1+"/3.log") })
	w.Settle()
	objects, writes := len(w.Cloud.Objects()), w.Cloud.Writes
	out, err := p.terminal("n\n", "item", "exclude", "skills", "*.log")
	w.Settle()
	ex := texts(p.item("skills", nil)["excludes"])
	t.Logf("実際: 表示=%q（%v）、除外=%v、保管庫が同じ=%v、手元=%v", out, err, ex, objects == len(w.Cloud.Objects()) && writes == w.Cloud.Writes, p.Has(F1+"/a.log", "a"))
	check(t, strings.Contains(out, "2 個のファイル") && strings.Contains(out, "3 個の版"), "数が違います")
	check(t, len(ex) == 0 && objects == len(w.Cloud.Objects()) && writes == w.Cloud.Writes && p.Has(F1+"/a.log", "a") && p.Has(F1+"/x/b.log", "b"), "変わりました")
}

// AC-0012-22：つながっていなければ、数えられないことと、戻せなくなることを示し、了承すれば足す。
func TestAC_0012_22_CountOffline(t *testing.T) {
	w, _, p := joined(t, "a.log", "a", "c.md", "c")
	p.Offline()
	w.Settle()
	out, err := p.terminal("y\n", "item", "exclude", "skills", "*.log")
	ex := texts(p.item("skills", nil)["excludes"])
	t.Logf("実際: 表示=%q（%v）、除外=%v", out, err, ex)
	check(t, err == nil && strings.Contains(out, "数えられません") && strings.Contains(out, "戻せなくなります"), "示し方が違います")
	check(t, slices.Equal(ex, []string{"*.log"}), "足されていません")
}

// AC-0012-23：答えを読めない端末では、数と、了承を省く指定を示して断る。指定を付ければ足す。
func TestAC_0012_23_NoPrompt(t *testing.T) {
	_, _, p := joined(t, "a.log", "a", "c.md", "c")
	out, err := p.terminal("", "item", "exclude", "skills", "*.log")
	before := texts(p.item("skills", nil)["excludes"])
	_, yes := p.terminal("", "item", "exclude", "skills", "*.log", "--yes")
	after := texts(p.item("skills", nil)["excludes"])
	t.Logf("実際: 表示=%q、誤り=%v、除外=%v、--yes を付けて=%v、除外=%v", out, err, before, yes, after)
	check(t, err != nil && strings.Contains(out+err.Error(), "1 個のファイル") && strings.Contains(out+err.Error(), "--yes") && len(before) == 0, "断り方が違います")
	check(t, yes == nil && slices.Equal(after, []string{"*.log"}), "足されていません")
}

// AC-0013-20：飛ばしたものは 20 件と残りの数。すべてを見る指定で全件。端末と画面で同じ。
func TestAC_0013_20_SkipList(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	p.FS.Mkdir(F1)
	for i := range 25 {
		p.FS.Links[fmt.Sprintf("%s/link%02d", F1, i)] = "/etc/hosts"
	}
	p.AddFolder("skills", F1)
	w.Settle()
	short, full := p.item("skills", nil), p.item("skills", map[string]any{"all": true})
	ts, tf := p.status(), p.status("--all")
	count := func(ss []string) (n int) {
		for _, s := range ss {
			if strings.HasPrefix(strings.TrimSpace(s), "対象外のファイル：") {
				n++
			}
		}
		return n
	}
	s, f := skipLines(short), skipLines(full)
	t.Logf("実際: 画面=%d 件・%q、すべて=%d 件、端末=%d 件、すべて=%d 件", count(s), s[len(s)-1], count(f), count(strings.Split(ts, "\n")), count(strings.Split(tf, "\n")))
	check(t, count(s) == 20 && s[len(s)-1] == "ほか 5 件" && count(f) == 25 && len(f) == 25, "画面の件数が違います")
	for _, l := range s {
		check(t, strings.Contains(ts, l+"\n"), "端末に %q がありません", l)
	}
	for _, l := range f {
		check(t, strings.Contains(tf, l+"\n"), "端末のすべてに %q がありません", l)
	}
}

// skipLines は、画面に渡る対象外のファイルを、端末と同じ形の行にします。
func skipLines(it map[string]any) (out []string) {
	for _, s := range it["skipped"].([]any) {
		m := s.(map[string]any)
		out = append(out, fmt.Sprintf("対象外のファイル：%s/%s（%s）", m["location"], m["path"], m["reason"]))
	}
	if rest := it["rest"].(float64); rest > 0 {
		out = append(out, fmt.Sprintf("ほか %v 件", rest))
	}
	return out
}

// REQ-0013-07：ちょうど 21 件でも、残りの 1 件と、すべてを見る方法が出る。
func TestAC_0013_20_SkipListEdge(t *testing.T) {
	for n, want := range map[int]float64{20: 0, 21: 1} {
		w := world()
		p := withTray(t, w, w.AddDevice("desk", pass))
		p.FS.Mkdir(F1)
		for i := range n {
			p.FS.Links[fmt.Sprintf("%s/link%02d", F1, i)] = "/etc/hosts"
		}
		p.AddFolder("skills", F1)
		w.Settle()
		it, term := p.item("skills", nil), p.status()
		t.Logf("実際: %d 件：残り=%v、すべてを見る案内=%v", n, it["rest"], strings.Contains(term, "status --all"))
		check(t, it["rest"] == want && strings.Contains(term, "status --all") == (want > 0), "残りの出し方が違います")
	}
}

// REQ-0012-12・REQ-0012-16：画面から捨てるときは、了承を得てから捨て、見せたときから変わっていれば見せ直す。
func TestDiscardFromScreen(t *testing.T) {
	w, a, p := joined(t, "a.md", "a")
	if _, err := a.List.AddExcludes("skills", "*.key"); err != nil {
		t.Fatal(err)
	}
	p.until(time.Minute, "用意：除外が届いた", func() bool { return len(texts(p.item("skills", nil)["excludes"])) == 1 })
	w.Settle()
	key := ""
	for k := range w.Cloud.Objects() {
		if at := strings.LastIndex(k, "/") + 1; strings.HasPrefix(k, "x/") {
			key = k[:at] + strings.Repeat("0", len(k)-at)
		}
	}
	vault := rinfra.MemoryVault{Cloud: w.Cloud, Gate: &rinfra.NetGate{}, Clock: &rinfra.DeviceClock{Base: w.Clock}}
	put := func(s string) {
		if _, err := vault.Put(key, []byte(s), rdomain.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	there := func() bool { _, ok := w.Cloud.Objects()[key]; return ok }
	put("復号できない")
	w.Step(90 * time.Second)
	shown := func() string { return texts(p.item("skills", nil)["sealed"])[0] }
	args := map[string]any{"name": "skills", "file": shown()}
	ask := p.call("item discard-exclude", args)
	kept := there()
	put("別の、復号できない")
	args["yes"] = true
	changed := p.call("item discard-exclude", args)
	again, keptToo := shown(), there()
	args["file"] = again
	done := p.call("item discard-exclude", args)
	t.Logf("実際: 確かめ=%v %q（残っている=%v）、変わった後=%q（残っている=%v）、見せ直す名前=%s、捨てた=%v（残っている=%v）", ask["ask"], ask["error"], kept, changed["error"], keptToo, again, done["ok"], there())
	check(t, ask["ask"] == "confirm" && strings.Contains(ask["error"].(string), "送られる") && kept, "了承の取り方が違います")
	check(t, changed["ok"] == false && strings.Contains(changed["error"].(string), again) && keptToo, "変わった記載を消したか、見せ直していません")
	check(t, done["ok"] == true && !there(), "捨てられません")
}

// REQ-0013-07：置き場所が 2 つあっても、フォルダーの項目ごとに 20 件までと、残りの件数を 1 行で出す。
func TestAC_0013_20_SkipListTwoPlaces(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	for _, root := range []string{F1, F2} {
		p.FS.Mkdir(root)
		for i := range 15 {
			p.FS.Links[fmt.Sprintf("%s/link%02d", root, i)] = "/etc/hosts"
		}
	}
	p.AddFolder("skills", F1, F2)
	w.Settle()
	notes, all := skipLines(p.item("skills", nil)), skipLines(p.item("skills", map[string]any{"all": true}))
	term := p.status()
	t.Logf("実際: 画面=%d 行・最後=%q、すべて=%d 行、端末の件数=%d", len(notes), notes[len(notes)-1], len(all), strings.Count(term, "対象外のファイル："))
	check(t, len(notes) == 21 && notes[20] == "ほか 10 件" && len(all) == 30, "画面の件数が違います")
	check(t, strings.Count(term, "対象外のファイル：") == 20 && strings.Contains(term, "ほか 10 件"), "端末の件数が違います")
}

// AC-0013-36：届け残りの数が、端末と画面に出て、届いた後は消える。
func TestAC_0013_36_ProgressShown(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	p.FS.Mkdir(F1)
	for i := range 100 {
		put(p.Device, F1, fmt.Sprintf("f%03d.md", i), fmt.Sprint("中身", i))
	}
	sent := 0
	p.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			if sent++; sent > 30 {
				return fmt.Errorf("一時的な誤り")
			}
		}
		return nil
	}
	p.Tolerant = true
	p.AddFolder("skills", F1)
	w.Step(time.Minute)
	want := "届け終えていないファイルが 70 個あります"
	mid, midT := texts(p.item("skills", nil)["notes"]), p.status()
	p.Trouble.PutErr = nil
	p.until(5*time.Minute, "すべて届いた", func() bool { return len(texts(p.item("skills", nil)["notes"])) == 0 })
	end := p.status()
	t.Logf("実際: 途中の画面=%q、端末に出た=%v、届いた後の端末に出る=%v", mid, strings.Contains(midT, want), strings.Contains(end, "届け終えていない"))
	check(t, slices.Contains(mid, want) && strings.Contains(midT, want) && !strings.Contains(end, "届け終えていない"), "残りの数が違います")
}

// waiting は、desk が最初の分を送り終える前に止まり、laptop がそれを待っている場です。
func waiting(t *testing.T) (*rinfra.World, *rinfra.Device, *trayPC) {
	t.Helper()
	w := world()
	a, b := w.AddDevice("desk", pass), w.AddDevice("laptop", pass)
	put(a, F1, "a.md", "a", "b.md", "b", "c.md", "c")
	sent := 0
	a.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			if sent++; sent > 1 {
				return fmt.Errorf("一時的な誤り")
			}
		}
		return nil
	}
	a.Tolerant = true
	a.AddFolder("skills", F1)
	w.Step(30 * time.Second)
	put(b, F1, "a.md", "違う a", "b.md", "違う b")
	p := withTray(t, w, b)
	w.Settle()
	p.do("item set-location", map[string]any{"name": "skills", "path": F1})
	w.Step(20 * time.Second)
	return w, a, p
}

// AC-0014-20・AC-0014-29：待っていることと、待たずに始める操作が、端末・画面・トレイに出る。了承しなければ待ち続ける。
func TestAC_0014_20_29_StartNow(t *testing.T) {
	_, _, p := waiting(t)
	it, term, menu := p.item("skills", nil), p.status(), p.menu()
	waits := fmt.Sprint(it["waiting"])
	args := map[string]any{"name": "skills", "path": F1}
	ask := p.call("start-now", args)
	out, err := p.terminal("n\n", "start-now", "skills", F1)
	still := len(p.item("skills", nil)["waiting"].([]any)) == 1
	if err := p.Engine.RequestHold("新しい版への入れ替えを待っている"); err != nil {
		t.Fatal(err)
	}
	args["yes"] = true
	held := p.call("start-now", args)
	_, heldT := p.terminal("", "start-now", "skills", F1, "--yes")
	t.Logf("実際: 画面=%v %q、端末=%q、メニュー=%q", waits, it["notes"], term, menu)
	t.Logf("実際: 確かめ=%v %q、端末=%q（%v）、待ち続ける=%v、停止の間=%q／%v", ask["ask"], ask["error"], out, err, still, held["error"], heldT)
	check(t, strings.Contains(waits, "desk") && strings.Contains(term, "tomonari start-now skills "+F1) && strings.Contains(term, "desk") &&
		strings.Contains(menu, "skills") && strings.Contains(menu, "desk"), "待っていることが出ていません")
	check(t, ask["ask"] == "confirm" && strings.Contains(ask["error"].(string), "更新時刻の新しい方") && strings.Contains(ask["error"].(string), "送っている PC の側で") &&
		strings.Contains(out, ask["error"].(string)) && err == nil && still, "了承の取り方が違います")
	check(t, held["ok"] == false && heldT != nil && held["error"] == heldT.Error(), "停止の間の断り方が違います")
}

// AC-0014-24：選び待ちは、違うファイルと無くなっていたファイルに分かれ、それぞれを 1 回で選べる。
func TestAC_0014_24_TellScreen(t *testing.T) {
	w, a, p := joined(t, "a.md", "a", "b.md", "b", "c.md", "c")
	p.do("leave", nil)
	w.Settle()
	put(p.Device, F1, "a.md", "L の a", "b.md", "L の b")
	p.Remove(F1 + "/c.md")
	p.do("join", map[string]any{"name": "laptop"})
	rep := p.do("await", map[string]any{"names": []string{}}).(map[string]any)
	it := rep["items"].([]any)[0].(map[string]any)
	f := it["folder"].(map[string]any)
	var differs []string
	for _, d := range f["differs"].([]any) {
		differs = append(differs, d.(map[string]any)["path"].(string))
	}
	term, _ := p.terminal("", "pending", "skills")
	one := p.do("pending file", map[string]any{"name": "skills", "file": "a.md"}).(map[string]any)
	diff := one["locals"].([]any)[0].(map[string]any)["diff"].(string)
	p.do("choose", map[string]any{"name": "skills", "token": it["token"], "location": F1})
	it = p.do("pending", nil).(map[string]any)["items"].([]any)[0].(map[string]any)
	p.do("choose", map[string]any{"name": "skills", "token": it["token"], "missing": "restore"})
	took := p.until(2*time.Minute, "そろった", func() bool {
		return a.Has(F1+"/a.md", "L の a") && a.Has(F1+"/b.md", "L の b") && p.Has(F1+"/c.md", "c")
	})
	t.Logf("実際: 違う=%v、無い=%v、中身の違い=%q、端末=%q、そろうまで=%s", differs, texts(f["missing"]), diff, term, took)
	check(t, slices.Equal(differs, []string{"a.md", "b.md"}) && slices.Equal(texts(f["missing"]), []string{"c.md"}), "一覧が違います")
	check(t, strings.Contains(diff, "L の a") && strings.Contains(term, "a.md") && strings.Contains(term, "c.md"), "中身か端末の一覧が違います")
}

// AC-0015-13：ドライブの様子は、端末と画面に同じ文で出る。トレイには止めているものだけ。アイコンは変わらない。
func TestAC_0015_13_Shown(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	roots := map[string]string{"lost": "/mnt/l", "gone": "/mnt/g", "blind": "/mnt/b"}
	for name, root := range roots {
		p.FS.Drives[root], p.FS.NoDrive[root] = root, name != "lost"
		put(p.Device, root, "a.md", "a")
		p.AddFolder(name, root)
	}
	w.Step(time.Minute)
	icon := p.parts.icon
	p.FS.Drives["/mnt/l"] = "home"
	p.Remove("/mnt/g/a.md")
	w.Step(time.Minute)
	term, menu := p.status(), p.menu()
	for name, root := range roots {
		it := p.item(name, nil)
		notes := append(texts(it["notes"]), texts(it["traits"])...)
		t.Logf("実際: %s：画面=%q、メニューに出る=%v", name, notes, strings.Contains(menu, name+"："))
		check(t, len(notes) == 1 && strings.Contains(notes[0], root) && strings.Contains(term, "フォルダー "+name+":\n  "+notes[0]), "%s が、端末と画面で違います", name)
		t.Logf("実際: %s：止めている=%v", name, it["stopped"])
		check(t, it["stopped"] == (name != "blind"), "%s を止めているかの値が違います", name)
		check(t, strings.Contains(menu, name+"：") == (name != "blind"), "%s のメニューの出方が違います：%s", name, menu)
	}
	t.Logf("実際: アイコン=%s→%s", icon, p.parts.icon)
	check(t, icon == p.parts.icon, "アイコンが変わりました")
}

// AC-0015-14：見分けられない置き場所を指定すると、注意が出る。
func TestAC_0015_14_Warn(t *testing.T) {
	w := world()
	p := withTray(t, w, w.AddDevice("desk", pass))
	for _, r := range []string{EXT, F1, F2} {
		p.FS.Mkdir(r)
	}
	p.FS.NoDrive[EXT] = true
	p.do("item add", map[string]any{"name": "skills", "kind": "folder"})
	term, err := p.terminal("", "item", "set-location", "skills", EXT)
	plain, err2 := p.terminal("", "item", "set-location", "skills", F1)
	if _, err := p.List.UnsetLocation("skills", EXT); err != nil {
		t.Fatal(err)
	}
	blind := p.do("item set-location", map[string]any{"name": "skills", "path": EXT}).(map[string]any)
	known := p.do("item set-location", map[string]any{"name": "skills", "path": F2}).(map[string]any)
	t.Logf("実際: 端末=%q（%v）、見分けられる端末=%q（%v）、画面=%v、見分けられる画面=%v", term, err, plain, err2, blind["warnings"], known["warnings"])
	const want = "ほかの置き場所では消えません"
	check(t, err == nil && err2 == nil && strings.Contains(term, want) && !strings.Contains(plain, want) &&
		strings.Contains(fmt.Sprint(blind["warnings"]), want) && known["warnings"] == nil, "注意の出方が違います")
}

// AC-0016-12：画面の口で、版の一覧・まとめて戻す前の数・まとめて戻す・断る理由が、端末と同じ。
func TestAC_0016_12_Screen(t *testing.T) {
	w, a, p := joined(t, "a.md", "a", "b.md", "b", "x/c.md", "c", "old.md", "o", "k.md", "k")
	a.Remove(F1 + "/old.md")
	w.Step(time.Minute)
	old := p.do("versions", map[string]any{"name": "skills", "file": "old.md"}).([]any)[0].(map[string]any)["id"].(string)
	w.Step(30*24*time.Hour + time.Hour)
	for _, f := range []string{"a.md", "b.md", "x/c.md"} {
		a.Remove(F1 + "/" + f)
	}
	p.until(time.Minute, "消えた", func() bool { return p.Missing(F1+"/a.md") && p.Missing(F1+"/b.md") && p.Missing(F1+"/x/c.md") })
	w.Settle()
	vs := p.do("versions", map[string]any{"name": "skills"}).([]any)
	list, _ := p.terminal("", "versions", "skills")
	id := ""
	for _, v := range vs {
		m := v.(map[string]any)
		id = m["id"].(string)
		check(t, strings.Contains(list, id) && strings.Contains(list, m["path"].(string)) && m["by"] == "desk", "版 %v が端末と違います", m)
	}
	args := map[string]any{"name": "skills", "version": id, "together": true}
	ask := p.call("restore", args)
	term, _ := p.terminal("n\n", "restore", "skills", "--version", id, "--together")
	args["yes"] = true
	n := p.do("restore", args).(map[string]any)["files"]
	took := p.until(3*time.Minute, "戻った", func() bool { return a.Has(F1+"/a.md", "a") && a.Has(F1+"/b.md", "b") && a.Has(F1+"/x/c.md", "c") })
	late := p.call("restore", map[string]any{"name": "skills", "version": old})
	_, err := p.terminal("", "restore", "skills", "--version", old)
	t.Logf("実際: 版=%d、確かめ=%q、端末=%q、戻した数=%v（%s）、過ぎた版=%q（端末=%v）", len(vs), ask["error"], term, n, took, late["error"], err)
	check(t, len(vs) == 3 && ask["ask"] == "confirm" && strings.Contains(term, ask["error"].(string)) && strings.Contains(term, "3 個") && n == float64(3), "数が違います")
	check(t, err != nil && late["error"] == err.Error(), "断る理由が違います")
}

// lookAt は、端末の状態・画面の状態の文・トレイのメニューです。
func (p *trayPC) lookAt() (term, screen, menu string) {
	st := p.do("status", nil).(map[string]any)
	out := &bytes.Buffer{} // 状態のコマンドは、一覧の様子に続けて同期の様子を出す（cmd/tomonari と同じ）
	if err := (&sspres.CLI{Service: p.List, Out: out}).Status(); err != nil {
		p.t.Fatal(err)
	}
	return out.String() + p.status(), fmt.Sprint(st["problems"], p.item("skills", nil)["notes"]), p.menu()
}

// AC-0011-38：覚えを読めずに止まっていることと直し方が、端末にも画面にも出て、メニューに項目の名前が出る。
func TestAC_0011_38_MemoryView(t *testing.T) {
	w, _, p := joined(t, "a.md", "a")
	st := p.Engine.State().Clone()
	st.Folders["skills"] = &rdomain.FolderReplica{Item: "skills", Damaged: "覚えの中身が壊れています"}
	if err := p.Engine.Store.Save(st); err != nil {
		t.Fatal(err)
	}
	p = withTray(t, w, w.Restart(p.Device))
	w.Settle()
	term, screen, menu := p.lookAt()
	t.Logf("実際: 端末=%q、画面=%q、メニュー=%q", term, screen, menu)
	for _, want := range []string{"覚えを読めない", "すべて外して、もう一度指定"} {
		check(t, strings.Contains(term, want) && strings.Contains(screen, want), "%q が出ていません", want)
	}
	check(t, strings.Contains(menu, "skills"), "メニューに出ていません")
}

// AC-0012-46：読めない除外の記載の名前と直し方が、端末にも画面にも出て、メニューに止まっていることが出る。
func TestAC_0012_46_BadView(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		w, a, p := joined(t, "a.md", "a")
		if _, err := a.List.AddExcludes("skills", "*.key"); err != nil {
			t.Fatal(err)
		}
		p.until(time.Minute, "用意：除外が届いた", func() bool { return len(texts(p.item("skills", nil)["excludes"])) == 1 })
		w.Settle()
		var name, fix string
		if sealed {
			for k := range w.Cloud.Objects() {
				if at := strings.LastIndex(k, "/") + 1; strings.HasPrefix(k, "x/") {
					vault := rinfra.MemoryVault{Cloud: w.Cloud, Gate: &rinfra.NetGate{}, Clock: &rinfra.DeviceClock{Base: w.Clock}}
					if _, err := vault.Put(k[:at]+strings.Repeat("0", len(k)-at), []byte("復号できない"), rdomain.PutOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			}
			name, fix = "0000000000000000", "捨て"
		} else {
			file, err := w.BreakExclude(a)
			if err != nil {
				t.Fatal(err)
			}
			name, fix = file, "足し直すか"
		}
		w.Step(90 * time.Second)
		term, screen, menu := p.lookAt()
		t.Logf("実際: 復号できない=%v：記載=%s、端末=%q、画面=%q、メニュー=%q", sealed, name, term, screen, menu)
		check(t, name != "" && strings.Contains(term, name) && strings.Contains(screen, name), "記載の名前が出ていません")
		check(t, strings.Contains(term, fix) && strings.Contains(screen, fix), "直し方が出ていません")
		check(t, strings.Contains(menu, "skills") == sealed && (sealed || strings.Contains(menu, "誤り")), "メニューの出し方が違います")
	}
}

// REQ-0011-02：外してあるフォルダーの項目に置き場所を指定したときの案内は、そのとおりに打てば足し直せる。
func TestSetLocationOnRemovedFolder(t *testing.T) {
	_, _, p := joined(t, "a.md", "a")
	if _, err := p.List.Remove("skills"); err != nil {
		t.Fatal(err)
	}
	out, err := p.terminal("", "item", "set-location", "skills", "/home/u/other")
	_, again := p.terminal("", "item", "add", "--folder", "skills")
	t.Logf("実際: 案内=%q（%v）、そのとおりに打った結果=%v", out, err, again)
	check(t, err == nil && strings.Contains(out, "tomonari item add --folder skills") && again == nil, "案内どおりに足し直せません")
}
