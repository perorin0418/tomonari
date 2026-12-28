package infrastructure_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

func folderVersions(t *testing.T, d *rinfra.Device, path string) []application.BackupView {
	t.Helper()
	vs, err := d.Engine.VersionsIn("skills", path)
	if err != nil {
		t.Fatal("版の一覧を見られません：", err)
	}
	return vs
}

// versionOf は、path の、いちばん新しい版の識別です。
func versionOf(t *testing.T, d *rinfra.Device, path string) string {
	t.Helper()
	vs := folderVersions(t, d, path)
	if len(vs) == 0 {
		t.Fatalf("%s の版がありません", path)
	}
	return vs[0].ID
}

// clash は、つながらない間に両方で書き換えて、PC B の中身が上書きされた版として残るようにします。
func clash(w *rinfra.World, a, b *rinfra.Device, path string) {
	a.Offline()
	b.Offline()
	w.Step(time.Minute)
	b.Write(F1+"/"+path, "負け")
	w.Step(time.Minute)
	a.Write(F1+"/"+path, "勝ち")
	w.Settle()
	a.Online()
	b.Online()
	w.Step(2 * time.Minute)
}

// erase は、d で tomonari item delete skills <paths> --yes と同じ消す操作をします（パスが無ければ中のすべて）。
func erase(t *testing.T, d *rinfra.Device, paths ...string) application.DeleteAnswer {
	t.Helper()
	ans := d.Engine.DeleteFile("skills", "", paths...)
	if ans.Refused || ans.Partial {
		t.Fatalf("消せません：%+v", ans)
	}
	return ans
}

// AC-0016-01：版の一覧は、パス・消した PC と一緒に新しい順に出る。
func TestAC_0016_01_Versions(t *testing.T) {
	w, a, b := folderPair(t, "x/a.md", "a", "b.md", "b", "c.md", "c", "k.md", "k")
	erase(t, a, "c.md")
	w.Step(29 * 24 * time.Hour)
	erase(t, b, "x/a.md")
	w.Step(24 * time.Hour)
	clash(w, a, b, "b.md")
	w.Step(24 * time.Hour)
	var got []string
	for _, v := range folderVersions(t, b, "") {
		got = append(got, fmt.Sprintf("%s:%s:%s:%s:%v", v.Path, v.Kind, v.Maker, v.By, v.Expires.Sub(v.At) == domain.Retention))
	}
	one := folderVersions(t, b, "x/a.md")
	t.Logf("実際: 一覧=%v、x/a.md だけ=%d 件", got, len(one))
	if len(got) != 2 || !strings.HasPrefix(got[0], "b.md:overwritten:PC-B::true") || !strings.HasPrefix(got[1], "x/a.md:deleted:PC-A:PC-B:true") || len(one) != 1 || one[0].Path != "x/a.md" {
		t.Fatal("一覧が違います")
	}
}

// AC-0016-02：1 つ選んで戻すと、中身も実行権も戻る。
func TestAC_0016_02_One(t *testing.T) {
	w, a, b := folderPair(t, "x/run.sh", "echo", "k.md", "k")
	a.FS.Chmod(F1+"/x/run.sh", true)
	w.Until(time.Minute, func() bool { return b.FS.IsExec(F1 + "/x/run.sh") })
	w.Settle()
	erase(t, a, "x/run.sh")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/x/run.sh") })
	w.Settle()
	if err := b.Engine.RestoreMember("skills", versionOf(t, b, "x/run.sh")); err != nil {
		t.Fatal("戻せません：", err)
	}
	took, ok := w.Until(time.Minute, func() bool {
		return a.Has(F1+"/x/run.sh", "echo") && b.Has(F1+"/x/run.sh", "echo") && a.FS.IsExec(F1+"/x/run.sh") && b.FS.IsExec(F1+"/x/run.sh")
	})
	w.Settle()
	t.Logf("実際: 戻るまで=%s、k.md=%v、残る版=%d", took, a.Has(F1+"/k.md", "k") && b.Has(F1+"/k.md", "k"), len(folderVersions(t, b, "x/run.sh")))
	if !ok || !a.Has(F1+"/k.md", "k") || len(folderVersions(t, b, "x/run.sh")) != 0 {
		t.Fatal("戻っていません")
	}
}

// AC-0016-04：まとめて消したものは、まとめて戻る。
func TestAC_0016_04_Together(t *testing.T) {
	files := []string{"z.md", "z"}
	var ten []string
	for i := range 10 {
		ten = append(ten, fmt.Sprintf("x/%d.md", i), fmt.Sprint("中身", i))
	}
	w, a, b := folderPair(t, append(files, ten...)...)
	erase(t, a, "z.md")
	w.Step(2 * time.Hour)
	erase(t, a)
	w.Until(3*time.Minute, func() bool { return b.Missing(F1+"/x/0.md") && b.Missing(F1+"/x/9.md") })
	w.Step(time.Minute)
	id := versionOf(t, b, "x/3.md")
	plan, err := b.Engine.PlanRestore("skills", id)
	if err != nil {
		t.Fatal(err)
	}
	n, err := b.Engine.RestoreTogether("skills", id)
	took, ok := w.Until(10*time.Minute, func() bool { return same(a, F1, ten...) && same(b, F1, ten...) })
	w.Settle()
	t.Logf("実際: 示した数=%d、戻した数=%d（%v）、そろうまで=%s、z.md は無い=%v", plan.Files, n, err, took, a.Missing(F1+"/z.md") && b.Missing(F1+"/z.md"))
	if plan.Files != 10 || n != 10 || err != nil || !ok || !a.Missing(F1+"/z.md") || !b.Missing(F1+"/z.md") {
		t.Fatal("まとめて戻っていません")
	}
}

// AC-0016-05：一緒に消したとみなすのは、同じ PC の、前後 1 分以内（ちょうどを含む）だけ。
func TestAC_0016_05_Window(t *testing.T) {
	names := []string{"a.md", "before2.md", "before1.md", "after1.md", "after2.md", "other.md"}
	var files []string
	for _, n := range names {
		files = append(files, n, "前の "+n)
	}
	w, a, b := wiped(t, append(files, "k.md", "k")...)
	at := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	want := map[string]struct {
		by  string
		off time.Duration
	}{"a.md": {"PC-A", 0}, "before2.md": {"PC-A", -61 * time.Second}, "before1.md": {"PC-A", -time.Minute},
		"after1.md": {"PC-A", time.Minute}, "after2.md": {"PC-A", 61 * time.Second}, "other.md": {"PC-B", 0}, "k.md": {"PC-A", -time.Hour}}
	set := 0
	for k, o := range w.Cloud.Objects() { // 秒の境目を確かめるため、保管庫の版の、消した PC と時刻を書き換える
		plain, err := b.Engine.Cipher.Open(o.Data)
		if err != nil {
			continue
		}
		var rec map[string]any
		if json.Unmarshal(plain, &rec) != nil || rec["w"] != string(domain.BeforeDelete) {
			continue
		}
		x := want[rec["q"].(string)]
		rec["by"], rec["et"], rec["d"] = x.by, at.Add(x.off), at.Add(x.off)
		data, _ := json.Marshal(rec)
		w.PutSealed(b, k, data)
		set++
	}
	n, err := b.Engine.RestoreTogether("skills", versionOf(t, b, "a.md"))
	w.Step(time.Minute)
	var back []string
	for _, p := range names {
		if a.Has(F1+"/"+p, "前の "+p) {
			back = append(back, p)
		}
	}
	t.Logf("実際: 時刻をそろえた版=%d、戻した数=%d（%v）、戻ったもの=%v", set, n, err, back)
	if set != 7 || n != 3 || strings.Join(back, ",") != "a.md,before1.md,after1.md" {
		t.Fatal("一緒に戻すものが違います")
	}
}

// AC-0016-07：同じパスの版が 2 つあれば、選んだ版を戻す。
func TestAC_0016_07_SamePath(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "1 回目", "b.md", "b", "k.md", "k")
	erase(t, a, "a.md")
	w.Step(10 * time.Second)
	first := versionOf(t, b, "a.md")
	a.Write(F1+"/a.md", "2 回目")
	w.Step(10 * time.Second)
	erase(t, a, "a.md", "b.md")
	w.Step(20 * time.Second)
	n, err := b.Engine.RestoreTogether("skills", first)
	w.Step(time.Minute)
	left := folderVersions(t, b, "a.md")
	t.Logf("実際: 戻した数=%d（%v）、a.md=%q、b.md=%q、残る a.md の版=%d", n, err, mustRead(a, F1+"/a.md"), mustRead(a, F1+"/b.md"), len(left))
	if n != 2 || err != nil || !same(a, F1, "a.md", "1 回目", "b.md", "b") || len(left) != 1 {
		t.Fatal("戻し方が違います")
	}
}

// wiped は、3 つのファイルをフォルダーごと消した場です。
func wiped(t *testing.T, files ...string) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := folderPair(t, files...)
	erase(t, a)
	w.Until(3*time.Minute, func() bool {
		for i := 0; i < len(files); i += 2 {
			if !b.Missing(F1 + "/" + files[i]) {
				return false
			}
		}
		return true
	})
	w.Step(time.Minute)
	return w, a, b
}

// AC-0016-08：いまの中身があっても戻し、置き換えた中身を残す。
func TestAC_0016_08_OverNow(t *testing.T) {
	w, a, b := wiped(t, three...)
	id := versionOf(t, b, "b.md")
	b.Write(F1+"/a.md", "作り直した")
	w.Step(time.Minute)
	n, err := a.Engine.RestoreTogether("skills", id)
	_, ok := w.Until(2*time.Minute, func() bool { return same(a, F1, three...) && same(b, F1, three...) })
	w.Settle()
	t.Logf("実際: 戻した数=%d（%v）、そろった=%v、a.md の版=%s", n, err, ok, memberVersions(a, "a.md"))
	if n != 3 || !ok || !strings.Contains(memberVersions(a, "a.md"), "overwritten:PC-B") {
		t.Fatal("戻し方が違います")
	}
}

// AC-0016-09：戻せない様子のときは、理由を示して断る。
func TestAC_0016_09_Refuse(t *testing.T) {
	try := func(name string, d *rinfra.Device, w *rinfra.World, id, want string) {
		t.Helper()
		before := memberState(w)
		one := d.Engine.RestoreMember("skills", id)
		_, all := d.Engine.RestoreTogether("skills", id)
		t.Logf("実際: %s：1 つ=%v、まとめて=%v", name, one, all)
		if one == nil || all == nil || !strings.Contains(one.Error(), want) || !strings.Contains(all.Error(), want) || before != memberState(w) || !d.Missing(F1+"/a.md") {
			t.Errorf("%s：断られないか、理由が違うか、変わりました", name)
		}
	}
	w, a, b := wiped(t, three...)
	id := versionOf(t, b, "a.md")
	if err := b.Engine.RequestHold("新しい版に入れ替えるため止めています"); err != nil {
		t.Fatal(err)
	}
	try("入れ替え待ちの停止", b, w, id, "入れ替える")
	_ = b.Engine.RequestRelease(1 << 40)

	key := ""
	if _, err := b.List.AddExcludes("skills", "*.key"); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "x/") {
			key = k
		}
	}
	b.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "x/") {
			return errors.New("一覧の誤り")
		}
		return nil
	}
	try("除外を読み終えていない", b, w, id, "いまは戻せません")
	b.Trouble.GetErr = nil
	if key == "" {
		t.Fatal("用意：除外の記載が保管庫にありません")
	}
	a.Stopped = true // どの PC の記載とも対応しない、復号できないもの
	if _, err := a.Engine.Vault.Put(key+"0", []byte("壊れた記載"), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	w.Step(3 * time.Minute)
	try("除外の記載が読めない", b, w, id, "除外の指定を読めない")

	w, _, b = wiped(t, three...)
	id = versionOf(t, b, "a.md")
	w.Step(31 * 24 * time.Hour)
	try("30 日を過ぎた", b, w, id, "30 日")

	w, a, b = wiped(t, three...)
	id = versionOf(t, b, "a.md")
	if _, err := a.List.Remove("skills"); err != nil {
		t.Fatal(err)
	}
	w.Step(time.Minute)
	try("外されている", b, w, id, "外されて")
}

// AC-0016-10：除外に当たるパスは戻さず、数を示す。
func TestAC_0016_10_Excluded(t *testing.T) {
	w, a, b := wiped(t, "a.md", "a", "b.log", "b", "c.md", "c")
	id := versionOf(t, b, "a.md")
	b.Stopped, a.Stopped = true, true
	if _, err := b.List.AddExcludes("skills", "*.log"); err != nil {
		t.Fatal(err)
	}
	_, _ = b.Engine.PlanRestore("skills", id) // 足したばかりの記載は、書き終えたかを 1 度見てから使う
	w.Step(5 * time.Second)
	plan, err := b.Engine.PlanRestore("skills", id)
	n, rerr := b.Engine.RestoreTogether("skills", id)
	b.Stopped, a.Stopped = false, false
	w.Step(time.Minute)
	t.Logf("実際: 示した文=%q（%v）、戻した数=%d（%v）、a.md=%v、b.log は無い=%v", plan.Text(), err, n, rerr, same(a, F1, "a.md", "a", "c.md", "c"), a.Missing(F1+"/b.log") && b.Missing(F1+"/b.log"))
	if plan.Files != 2 || plan.Excluded != 1 || n != 2 || !same(a, F1, "a.md", "a", "c.md", "c") || !a.Missing(F1+"/b.log") || !b.Missing(F1+"/b.log") {
		t.Fatal("戻し方が違います")
	}
}

// AC-0016-11：途中で止まったら残りを示し、同じ操作で続きから戻す。
func TestAC_0016_11_Resume(t *testing.T) {
	var ten []string
	for i := range 10 {
		ten = append(ten, fmt.Sprintf("%d.md", i), fmt.Sprint("中身", i))
	}
	w, a, b := wiped(t, ten...)
	b.Write(F1+"/0.md", "作り直し") // 同じパスの版を 2 つにする
	w.Step(time.Minute)
	erase(t, b, "0.md")
	w.Step(time.Minute)
	id := versionOf(t, b, "1.md")
	sent := 0
	b.Trouble.PutErr = func(k string) error {
		if strings.HasPrefix(k, "m/") {
			if sent++; sent > 4 {
				return domain.ErrOffline
			}
		}
		return nil
	}
	n1, err := b.Engine.RestoreTogether("skills", id)
	var stop application.ErrRestoreStopped
	errors.As(err, &stop)
	b.Trouble.PutErr = nil
	n2, err2 := b.Engine.RestoreTogether("skills", id)
	_, ok := w.Until(5*time.Minute, func() bool { return same(a, F1, ten...) && same(b, F1, ten...) })
	t.Logf("実際: 1 回目=%d 個（残り %d、%v）、2 回目=%d 個（%v）、そろった=%v", n1, stop.Left, err, n2, err2, ok)
	if n1 != 4 || stop.Left != 6 || n2 != 6 || err2 != nil || !ok {
		t.Fatal("続きから戻っていません")
	}
}

// AC-0016-13・03：上書きされた版はまとめて戻せない。版を選ばなければ断る。
func TestAC_0016_13_Overwritten(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	clash(w, a, b, "a.md")
	n, err := b.Engine.RestoreTogether("skills", versionOf(t, b, "a.md"))
	none := b.Engine.Restore("skills", "")
	w.Step(time.Minute)
	t.Logf("実際: 戻した数=%d、断った理由=%v、版を選ばない=%v、a.md=%q", n, err, none, mustRead(a, F1+"/a.md"))
	if n != 0 || !errors.Is(err, application.ErrTogetherErased) || none == nil || !strings.Contains(none.Error(), "選んで") || !a.Has(F1+"/a.md", "勝ち") {
		t.Fatal("断り方が違います")
	}
}
