package presentation_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

const skills = "/home/u/.claude/skills"

// folderPair は、フォルダーの項目 skills（中は 5 つ）を同期している 2 台です。
func folderPair(t *testing.T) (w *rinfra.World, a, b *rinfra.Device) {
	t.Helper()
	w = rinfra.NewWorld()
	a, b = w.AddDevice("desk", "P1"), w.AddDevice("laptop", "P1")
	for _, n := range []string{"a.md", "b.md", "c.md", "d.md", "k.md"} {
		a.Write(skills+"/"+n, n)
	}
	a.AddFolder("skills", skills)
	w.Until(time.Minute, func() bool { return b.ItemState("skills") != "" })
	b.FS.Mkdir(skills)
	if err := b.SetLocation("skills", skills); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.Until(2*time.Minute, func() bool { return b.Has(skills+"/k.md", "k.md") && b.Has(skills+"/a.md", "a.md") }); !ok {
		t.Fatal("用意：そろいません")
	}
	w.Settle()
	return w, a, b
}

func vaultState(w *rinfra.World) string {
	return fmt.Sprint(len(w.Cloud.Objects()), "/", w.Cloud.Writes)
}

// AC-0014-23：違うファイルと無くなっていたファイルを分けて示し、1 回ずつ尋ねる。答えを読めなければ、選ぶコマンドを示す。
func TestAC_0014_23_Tell(t *testing.T) {
	for _, input := range []string{"s\nr\n", ""} {
		w, a, b := folderPair(t)
		if err := b.Engine.Leave(true); err != nil {
			t.Fatal(err)
		}
		w.Step(time.Minute)
		b.Write(skills+"/a.md", "laptop の a")
		b.Write(skills+"/b.md", "laptop の b")
		b.Remove(skills + "/c.md")
		if err := b.Join(); err != nil {
			t.Fatal(err)
		}
		c, out := terminal(w, b, input)
		start := w.Clock.Now()
		err := c.Compare()
		waited := w.Clock.Now().Sub(start)
		s := out.String()
		_, ok := w.Until(2*time.Minute, func() bool { return b.Has(skills+"/a.md", "a.md") && b.Has(skills+"/c.md", "c.md") })
		t.Logf("実際: 入力=%q：誤り=%v、待った長さ=%s、選んだとおりになった=%v、表示=\n%s", input, err, waited, ok, s)
		differs, missing := strings.Index(s, "中身の違うファイル 2 個"), strings.Index(s, "無くなっていたファイル 1 個")
		if err != nil || waited > 30*time.Second || differs < 0 || missing < differs || strings.Index(s, "    c.md") < missing {
			t.Fatal("分けて示していません")
		}
		if input != "" {
			if !ok || strings.Count(s, "どれを使いますか") != 1 || strings.Count(s, "この PC に戻しますか") != 1 {
				t.Fatal("1 回ずつ尋ねていないか、選んだとおりになっていません")
			}
			continue
		}
		if ok || strings.Contains(s, "どれを使いますか") || !strings.Contains(s, "tomonari choose") || !strings.Contains(s, "--missing") || !a.Has(skills+"/a.md", "a.md") {
			t.Fatal("選ぶコマンドを示していないか、変わりました")
		}
	}
}

// deletedThree は、PC A で 3 つをまとめて消した場と、そのうち 1 つの版です。
func deletedThree(t *testing.T) (*rinfra.World, *rinfra.Device, string) {
	t.Helper()
	w, a, b := folderPair(t)
	for _, n := range []string{"a.md", "b.md", "c.md"} {
		a.Remove(skills + "/" + n)
	}
	w.Until(time.Minute, func() bool { return b.Missing(skills+"/a.md") && b.Missing(skills+"/c.md") })
	w.Settle()
	vs, err := b.Engine.VersionsIn(domain.ItemName("skills"), "")
	if err != nil || len(vs) != 3 {
		t.Fatalf("用意：版が違います：%v %v", vs, err)
	}
	return w, b, vs[0].ID
}

// AC-0016-03：版を選ばなければ、一覧を見て選ぶよう示して断る。
func TestAC_0016_03_NoVersion(t *testing.T) {
	w, b, _ := deletedThree(t)
	c, out := terminal(w, b, "y\n")
	before := vaultState(w)
	err := c.RestoreFolder("skills", "", false, false)
	t.Logf("実際: 誤り=%v、表示=%q、保管庫が同じ=%v", err, out, vaultState(w) == before)
	if err == nil || !strings.Contains(err.Error(), "tomonari versions skills") || vaultState(w) != before || !b.Missing(skills+"/a.md") {
		t.Fatal("断られないか、変わりました")
	}
}

// AC-0016-06：まとめて戻す前に数を示し、了承しない・答えを読めないなら、何も変えない。
func TestAC_0016_06_Decline(t *testing.T) {
	w, b, id := deletedThree(t)
	before := vaultState(w)
	for _, input := range []string{"n\n", ""} {
		c, out := terminal(w, b, input)
		err := c.RestoreFolder("skills", id, true, false)
		t.Logf("実際: 入力=%q：誤り=%v、表示=%q、保管庫が同じ=%v", input, err, out, vaultState(w) == before)
		if (err != nil) != (input == "") || !strings.Contains(out.String(), "3 個") || vaultState(w) != before || !b.Missing(skills+"/a.md") {
			t.Fatal("数を示さないか、変わりました")
		}
		if input == "" && !strings.Contains(err.Error(), "--yes") {
			t.Fatal("了承を省く指定を案内していません")
		}
	}
}
