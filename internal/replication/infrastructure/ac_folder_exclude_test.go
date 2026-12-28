package infrastructure_test

import (
	"bytes"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// spy は、保管庫へ送るために暗号化した中身を覚えます。保管庫の中身は暗号化されているので、平文を探しても確かめられないためです。
type spy struct {
	domain.Cipher
	log *[][]byte
}

func (s spy) Seal(b []byte) ([]byte, error) {
	*s.log = append(*s.log, bytes.Clone(b))
	return s.Cipher.Seal(b)
}

// watchSends は、これから PC が暗号化する中身を覚え、ファイルの中身 content を送ろうとした回数を返す関数を返します。
func watchSends(ds ...*rinfra.Device) func(content string) int {
	log := &[][]byte{}
	for _, d := range ds {
		d.Engine.Cipher = spy{d.Engine.Cipher, log}
	}
	return func(content string) (n int) {
		for _, b := range *log {
			if bytes.Contains(b, []byte(`"`+base64.StdEncoding.EncodeToString([]byte(content))+`"`)) {
				n++
			}
		}
		return n
	}
}

func exclude(t *testing.T, d *rinfra.Device, ps ...string) {
	t.Helper()
	if _, err := d.List.AddExcludes("skills", ps...); err != nil {
		t.Fatal("除外を足せません：", err)
	}
}

func unexclude(t *testing.T, d *rinfra.Device, ps ...string) {
	t.Helper()
	if _, err := d.List.RemoveExcludes("skills", ps...); err != nil {
		t.Fatal("除外を外せません：", err)
	}
}

func excludesOf(t *testing.T, d *rinfra.Device) []string {
	t.Helper()
	items, _, err := d.List.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Name == "skills" {
			out := []string{}
			for _, p := range it.Excludes {
				out = append(out, string(p))
			}
			return out
		}
	}
	return nil
}

func has(t *testing.T, d *rinfra.Device, p string) bool {
	t.Helper()
	return slices.Contains(excludesOf(t, d), p)
}

// excludedPair は、除外 ps のある skills を同期している 2 台です。
func excludedPair(t *testing.T, ps []string, files ...string) (*rinfra.World, *rinfra.Device, *rinfra.Device) {
	t.Helper()
	w, a, b := folderPair(t, files...)
	exclude(t, a, ps...)
	if _, ok := w.Until(time.Minute, func() bool { return len(excludesOf(t, b)) == len(ps) }); !ok {
		t.Fatal("用意：除外が届きません")
	}
	w.Settle()
	return w, a, b
}

// memberPuts は、保管庫へ送った・保管庫から消した中のファイルの数です。
func memberPuts(w *rinfra.World) (n int) {
	for _, op := range w.Cloud.Ops {
		if strings.HasPrefix(op, "put:m/") {
			n++
		}
	}
	return n
}

// AC-0012-08：除外を付けて足すと、除外が先に送られ、当たるファイルは一度も送られない。
func TestAC_0012_08_WithItem(t *testing.T) {
	w := rinfra.NewWorld()
	a, b := w.AddDevice("PC-A", pass), w.AddDevice("PC-B", pass)
	sent := watchSends(a, b)
	put(a, F1, "a.md", "a", "secret.key", "A の鍵")
	put(b, F2, "secret.key", "B の鍵")
	from := len(w.Cloud.Ops)
	a.AddFolderWith("skills", []string{"*.key"}, F1)
	shareFolder(t, w, b, F2)
	took, ok := w.Until(time.Minute, func() bool { return b.Has(F2+"/a.md", "a") })
	w.Settle()
	order := ""
	for _, op := range w.Cloud.Ops[from:] {
		if k, isPut := strings.CutPrefix(op, "put:"); isPut && !strings.Contains(order, k[:1]) {
			order += k[:1]
		}
	}
	t.Logf("実際: 送った順（初めて出た種類）=%q、届くまで=%s（%v）、鍵を送ろうとした回数=%d/%d、a.md=%d、手元=%q/%q", order, took, ok, sent("A の鍵"), sent("B の鍵"), sent("a"), mustRead(a, F1+"/secret.key"), mustRead(b, F2+"/secret.key"))
	if !ok || strings.Index(order, "x") < 0 || strings.Index(order, "x") > strings.Index(order, "i") || sent("A の鍵")+sent("B の鍵") != 0 || sent("a") == 0 {
		t.Fatal("順か、送ったものが違います")
	}
	if !a.Has(F1+"/secret.key", "A の鍵") || !b.Has(F2+"/secret.key", "B の鍵") {
		t.Fatal("手元が変わりました")
	}
}

// AC-0012-11：切れている間に足された除外に当たる書き換えは、つないでも送られない。
func TestAC_0012_11_OfflineEdit(t *testing.T) {
	w, a, b := folderPair(t, "secret.key", "鍵", "a.md", "a")
	sent := watchSends(b)
	b.Offline()
	b.Write(F1+"/secret.key", "B の鍵")
	b.Write(F1+"/a.md", "a2")
	w.Settle()
	exclude(t, a, "*.key")
	w.Settle()
	b.Online()
	_, ok := w.Until(time.Minute, func() bool { return a.Has(F1+"/a.md", "a2") && has(t, b, "*.key") })
	w.Step(time.Minute)
	t.Logf("実際: そろった=%v、鍵を送ろうとした回数=%d、a.md=%d、手元=%q", ok, sent("B の鍵"), sent("a2"), mustRead(b, F1+"/secret.key"))
	if !ok || sent("B の鍵") != 0 || sent("a2") == 0 || !b.Has(F1+"/secret.key", "B の鍵") {
		t.Fatal("除外を読む前に送ったか、手元が変わりました")
	}
}

// AC-0012-12：動かし直して除外を読めない間は、送らず、取り込まず、消さない。
func TestAC_0012_12_Restart(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a", "b.md", "b", "c.md", "c")
	b.Offline()
	b.Write(F1+"/a.md", "a2")
	w.Settle()
	b.Stopped = true
	a.Write(F1+"/b.md", "b2")
	a.Remove(F1 + "/c.md")
	w.Settle()
	b.Online()
	b = w.Restart(b)
	b.Stopped = false
	fail := true
	failExcludes(b, func() bool { return fail })
	puts, objects := memberPuts(w), memberState(w)
	w.Step(2 * time.Minute)
	w.Step(time.Minute)
	kept := same(b, F1, "a.md", "a2", "b.md", "b", "c.md", "c")
	quiet := memberPuts(w) == puts && memberState(w) == objects
	fail = false
	_, ok := w.Until(2*time.Minute, func() bool { return a.Has(F1+"/a.md", "a2") && b.Has(F1+"/b.md", "b2") && b.Missing(F1+"/c.md") })
	t.Logf("実際: 失敗の間：手元が同じ=%v、保管庫が同じ=%v（%s）、読めた後にそろった=%v", kept, quiet, objects, ok)
	if !kept || !quiet || !ok {
		t.Fatal("除外を読む前に写しました")
	}
}

// AC-0012-13：つながらない間に足した除外も、同じ PC の中の写しにすぐ当てはまる。
func TestAC_0012_13_SamePC(t *testing.T) {
	w, a, _ := folderPair(t, "k.md", "k")
	a.FS.Mkdir(F2)
	if err := a.SetLocation("skills", F2); err != nil {
		t.Fatal(err)
	}
	w.Until(time.Minute, func() bool { return a.Has(F2+"/k.md", "k") })
	w.Settle()
	a.Offline()
	w.Settle()
	exclude(t, a, "*.key")
	put(a, F1, "a.md", "a", "b.key", "鍵")
	took, ok := w.Until(5*time.Second, func() bool { return a.Has(F2+"/a.md", "a") })
	w.Settle()
	t.Logf("実際: a.md が写るまで=%s（%v）、b.key が無い=%v", took, ok, a.Missing(F2+"/b.key"))
	if !ok || !a.Missing(F2+"/b.key") {
		t.Fatal("写し方が違います")
	}
}

// AC-0012-14：除外を一度も読み終えていなければ、同じ PC の中にも写さない。
func TestAC_0012_14_NeverRead(t *testing.T) {
	w, _, _ := folderPair(t, "k.md", "k")
	c := w.AddDevice("PC-C", pass)
	c.Tolerant = true
	c.Trouble.GetErr = func(k string) error {
		if strings.HasPrefix(k, "x/") {
			return errors.New("一時的な誤り")
		}
		return nil
	}
	w.Until(time.Minute, func() bool { return c.ItemState("skills") != "" })
	c.Offline()
	w.Settle()
	put(c, F1, "a.md", "a")
	c.FS.Mkdir(F2)
	for _, l := range []string{F1, F2} {
		if err := c.SetLocation("skills", l); err != nil {
			t.Fatal(err)
		}
	}
	w.Step(time.Minute)
	files, _ := c.FS.List(F2)
	t.Logf("実際: L2 の中身=%v、状態=%q", files, lines(c))
	if len(files) != 0 || !strings.Contains(lines(c), "まだ読み終えていない") {
		t.Fatal("写したか、状態に出ていません")
	}
}

// AC-0012-16：同じ指定を片方で外し、もう片方で後から足し直したら、後の方になる。
func TestAC_0012_16_SamePattern(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.log"}, "k.md", "k")
	a.Offline()
	b.Offline()
	goTo(w, 10, 0)
	unexclude(t, a, "*.log")
	w.Settle()
	goTo(w, 10, 1)
	unexclude(t, b, "*.log")
	w.Settle()
	exclude(t, b, "*.log")
	w.Settle()
	split := has(t, a, "*.log") != has(t, b, "*.log")
	a.Online()
	b.Online()
	took, ok := w.Until(time.Minute, func() bool { return has(t, a, "*.log") && has(t, b, "*.log") })
	w.Step(time.Minute)
	t.Logf("実際: つなぐ前は違う=%v、そろうまで=%s（%v）、除外=%v/%v", split, took, ok, excludesOf(t, a), excludesOf(t, b))
	if !split || !ok || !has(t, a, "*.log") || !has(t, b, "*.log") {
		t.Fatal("新しい方になっていません")
	}
}

// AC-0012-17：中のファイルの書き換えは、除外を元に戻さない。
func TestAC_0012_17_EditKeeps(t *testing.T) {
	w, a, b := folderPair(t, "a.md", "a")
	b.Offline()
	exclude(t, a, "*.log")
	w.Step(time.Minute)
	b.Write(F1+"/a.md", "B の a")
	w.Settle()
	b.Online()
	took, ok := w.Until(time.Minute, func() bool { return has(t, a, "*.log") && has(t, b, "*.log") && a.Has(F1+"/a.md", "B の a") })
	t.Logf("実際: そろうまで=%s（%v）、除外=%v/%v、a.md=%q", took, ok, excludesOf(t, a), excludesOf(t, b), mustRead(b, F1+"/a.md"))
	if !ok || !b.Has(F1+"/a.md", "B の a") {
		t.Fatal("除外が戻ったか、書き換えが届いていません")
	}
}

// AC-0012-18：除外を足すと、当たるものが保管庫からすべて消え、手元は変わらない。
func TestAC_0012_18_Purge(t *testing.T) {
	w, a, b := folderPair(t, "a.log", "初め", "b.log", "b", "k.md", "k")
	clash(w, a, b, "a.log")
	a.Remove(F1 + "/b.log")
	w.Until(time.Minute, func() bool { return b.Missing(F1 + "/b.log") })
	w.Settle()
	vs := len(folderVersions(t, a, "a.log")) + len(folderVersions(t, a, "b.log"))
	before := folderObjects(w)
	exclude(t, a, "*.log")
	// 残るのは k.md の版と、配ったことのある印だけ
	took, ok := w.Until(2*time.Minute, func() bool {
		o := folderObjects(w)
		return o["m"] == 1 && len(folderVersions(t, a, "")) == 0 && sum(o) < sum(before)
	})
	w.Step(time.Minute)
	t.Logf("実際: 戻せた版=%d、前=%v、消えるまで=%s（%v）、後=%v、a.log=%q/%q", vs, before, took, ok, folderObjects(w), mustRead(a, F1+"/a.log"), mustRead(b, F1+"/a.log"))
	if vs != 2 || !ok || !a.Has(F1+"/a.log", "勝ち") || !b.Has(F1+"/a.log", "勝ち") {
		t.Fatal("残っているか、手元が変わりました")
	}
	left := folderObjects(w)
	c := rinfra.NewWorld() // 初めから k.md だけのフォルダーと同じ数になっている
	d := c.AddDevice("PC-A", pass)
	put(d, F1, "k.md", "k")
	d.AddFolder("skills", F1)
	c.Step(time.Minute)
	if want := folderObjects(c); sum(left) != sum(want) {
		t.Fatalf("保管庫に残っています：%v（k.md だけなら %v）", left, want)
	}
}

func sum(m map[string]int) (n int) {
	for _, v := range m {
		n += v
	}
	return n
}

// AC-0012-19：行き違いで置かれた版は、24 時間ごとの突き合わせで消える。
func TestAC_0012_19_PurgeLate(t *testing.T) {
	w, a, b := folderPair(t, "a.log", "a", "k.md", "k")
	old := w.Cloud.Objects()
	exclude(t, a, "*.log")
	w.Step(2 * time.Minute)
	gone := ""
	for k := range old {
		if _, still := w.Cloud.Objects()[k]; strings.HasPrefix(k, "m/") && !still {
			gone = k
		}
	}
	if gone == "" {
		t.Fatal("用意：消えていません")
	}
	if _, err := a.Engine.Vault.Put(gone, old[gone].Data, domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	there := folderObjects(w)["m"]
	w.Step(25 * time.Hour)
	w.Settle()
	_, still := w.Cloud.Objects()[gone]
	t.Logf("実際: 置いた後=%d 個、24 時間後に残っている=%v、a.log=%q/%q", there, still, mustRead(a, F1+"/a.log"), mustRead(b, F1+"/a.log"))
	if there != 2 || still || !a.Has(F1+"/a.log", "a") || !b.Has(F1+"/a.log", "a") {
		t.Fatal("残っているか、手元が変わりました")
	}
}

// AC-0012-20：除外に当たるファイルの書き換えと削除は、届かない。
func TestAC_0012_20_PurgeEdit(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.log"}, "a.log", "a", "k.md", "k")
	sent := watchSends(a, b)
	n := memberPuts(w)
	a.Write(F1+"/a.log", "a2")
	b.Remove(F1 + "/a.log")
	w.Step(time.Minute)
	t.Logf("実際: PC A=%q、PC B に無い=%v、送ろうとした回数=%d、保管庫への書き込み=%d", mustRead(a, F1+"/a.log"), b.Missing(F1+"/a.log"), sent("a2"), memberPuts(w)-n)
	if !a.Has(F1+"/a.log", "a2") || !b.Missing(F1+"/a.log") || sent("a2") != 0 || memberPuts(w) != n {
		t.Fatal("届きました")
	}
}

// AC-0012-24：除外を外すと、選ばせずに新しい方になり、負けた中身を戻せる。
func TestAC_0012_24_Unexclude(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.log"}, "a.log", "a", "k.md", "k")
	goTo(w, 10, 0)
	a.Write(F1+"/a.log", "A の a")
	goTo(w, 10, 5)
	b.Write(F1+"/a.log", "B の a")
	w.Settle()
	unexclude(t, a, "*.log")
	took, ok := w.Until(2*time.Minute, func() bool { return a.Has(F1+"/a.log", "B の a") && b.Has(F1+"/a.log", "B の a") })
	w.Settle()
	vs := folderVersions(t, a, "a.log")
	back := false
	if len(vs) == 1 {
		if err := a.Engine.RestoreMember("skills", vs[0].ID); err != nil {
			t.Fatal(err)
		}
		_, back = w.Until(time.Minute, func() bool { return b.Has(F1+"/a.log", "A の a") })
	}
	t.Logf("実際: そろうまで=%s（%v）、選び待ち=%v/%v、版=%d 件、戻せた=%v", took, ok, a.IsPending("skills"), b.IsPending("skills"), len(vs), back)
	if !ok || a.IsPending("skills") || b.IsPending("skills") || !back {
		t.Fatal("合わせ方が違います")
	}
}

// AC-0012-25：除外の間に消したファイルは、外しても、ほかの PC から消えずに戻ってくる。
func TestAC_0012_25_UnexcludeGone(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.log"}, "a.log", "a", "k.md", "k")
	b.Remove(F1 + "/a.log")
	w.Settle()
	unexclude(t, a, "*.log")
	took, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.log", "a") })
	w.Step(time.Minute)
	t.Logf("実際: 戻るまで=%s（%v）、PC A=%q", took, ok, mustRead(a, F1+"/a.log"))
	if !ok || !a.Has(F1+"/a.log", "a") || !b.Has(F1+"/a.log", "a") {
		t.Fatal("消えたか、写っていません")
	}
}

// AC-0012-30：手元の除外の記載が無くなっても、壊れても、書き戻して、当たるファイルを送らない。
func TestAC_0012_30_LocalLost(t *testing.T) {
	for name, hurt := range map[string]func(d *rinfra.Device, p string){
		"消した":  func(d *rinfra.Device, p string) { d.Remove(p) },
		"壊した":  func(d *rinfra.Device, p string) { d.Write(p, "こわれた") },
		"空にした": func(d *rinfra.Device, p string) { d.Write(p, "") },
	} {
		t.Run(name, func(t *testing.T) {
			w, a, b := excludedPair(t, []string{"*.key"}, "k.md", "k")
			sent := watchSends(a, b)
			a.Write(F1+"/secret.key", "鍵")
			w.Settle()
			dirs, _ := a.FS.List(rinfra.EntryDir)
			dir := rinfra.ExcludeDir + "/" + dirs[0]
			files, _ := a.FS.List(dir)
			was := mustRead(a, dir+"/"+files[0])
			hurt(a, dir+"/"+files[0])
			w.Step(time.Minute)
			t.Logf("実際: %s：書き戻った=%v、鍵を送ろうとした回数=%d、PC B の除外=%v", name, a.Has(dir+"/"+files[0], was), sent("鍵"), excludesOf(t, b))
			if len(files) != 1 || !a.Has(dir+"/"+files[0], was) || sent("鍵") != 0 || !has(t, a, "*.key") || !has(t, b, "*.key") {
				t.Fatal("書き戻っていないか、送りました")
			}
		})
	}
}

// excludeObject は、保管庫の除外の記載の名前です（1 つだけのとき）。
func excludeObject(t *testing.T, w *rinfra.World) string {
	t.Helper()
	for k := range w.Cloud.Objects() {
		if strings.HasPrefix(k, "x/") {
			return k
		}
	}
	t.Fatal("保管庫に除外の記載がありません")
	return ""
}

func overwrite(t *testing.T, w *rinfra.World, k, data string) {
	t.Helper()
	if _, err := (rinfra.MemoryVault{Cloud: w.Cloud, Gate: &rinfra.NetGate{}, Clock: &rinfra.DeviceClock{Base: w.Clock}}).Put(k, []byte(data), domain.PutOptions{}); err != nil {
		t.Fatal(err)
	}
}

// AC-0012-36：復号できない記載は、正しい記載を持つ PC が書き直して、同期を続ける。
func TestAC_0012_36_UndecryptableFix(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a", "secret.key", "鍵")
	sent := watchSends(a, b)
	k := excludeObject(t, w)
	overwrite(t, w, k, "復号できない")
	a.Write(F1+"/a.md", "a2")
	a.Write(F1+"/secret.key", "新しい鍵")
	took, ok := w.Until(2*time.Minute, func() bool { return b.Has(F1+"/a.md", "a2") })
	_, err := a.Engine.Cipher.Open(w.Cloud.Objects()[k].Data)
	t.Logf("実際: 届くまで=%s（%v）、記載を復号できる=%v、除外=%v/%v、鍵を送ろうとした回数=%d", took, ok, err == nil, excludesOf(t, a), excludesOf(t, b), sent("新しい鍵"))
	if !ok || err != nil || !has(t, a, "*.key") || !has(t, b, "*.key") || sent("新しい鍵") != 0 {
		t.Fatal("直っていません")
	}
}

// AC-0012-37：直せない記載は、止めて 1 回だけ知らせ、捨てると再開する（了承の確かめは画面と端末のテスト）。
func TestAC_0012_37_UndecryptableDiscard(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a")
	k := excludeObject(t, w)
	stranger := k[:strings.LastIndex(k, "/")+1] + strings.Repeat("0", len(k)-strings.LastIndex(k, "/")-1)
	overwrite(t, w, stranger, "復号できない")
	w.Settle()
	a.Write(F1+"/a.md", "a2")
	w.Step(90 * time.Second)
	w.Step(90 * time.Second)
	v := a.Folder("skills")
	stopped := b.Has(F1+"/a.md", "a")
	told := []int{len(a.Events.Folders), len(b.Events.Folders)}
	if len(v.Sealed) != 1 {
		t.Fatalf("状態に出ていません：%+v", v)
	}
	text := lines(a)
	if err := a.Engine.DiscardSealed("skills", v.Sealed[0]); err != nil {
		t.Fatal(err)
	}
	took, ok := w.Until(time.Minute, func() bool { return b.Has(F1+"/a.md", "a2") })
	_, still := w.Cloud.Objects()[stranger]
	t.Logf("実際: 止まっている=%v、状態=%q、通知=%v 回、捨てた後に再開するまで=%s（%v）、残っている=%v", stopped, text, told, took, ok, still)
	if !stopped || told[0] != 1 || told[1] != 1 || !ok || still {
		t.Fatal("扱いが違います")
	}
}

// AC-0012-38：外した印の記載しか無い PC は直さず、正しい記載を持つ PC を待つ。
func TestAC_0012_38_UndecryptableStale(t *testing.T) {
	w, a, b := excludedPair(t, []string{"*.key"}, "a.md", "a", "secret.key", "鍵")
	unexclude(t, a, "*.key")
	if took, ok := w.Until(time.Minute, func() bool { return !has(t, b, "*.key") }); !ok {
		t.Fatalf("用意：外したことが %s たっても届きません（A=%v B=%v）", took, excludesOf(t, a), excludesOf(t, b))
	}
	w.Step(time.Minute)
	b.Offline()
	exclude(t, a, "*.key")
	w.Step(time.Minute)
	a.Stopped = true
	sent := watchSends(a, b)
	overwrite(t, w, excludeObject(t, w), "復号できない")
	b.Online()
	w.Step(time.Minute)
	b.Write(F1+"/secret.key", "B の鍵")
	b.Write(F1+"/a.md", "B の a")
	w.Step(2 * time.Minute)
	w.Step(time.Minute)
	stopped, n := len(b.Folder("skills").Sealed) == 1, sent("B の a")
	if s := lines(b); !strings.Contains(s, "＝*.key") || !strings.Contains(s, "discard-exclude") {
		t.Fatalf("どの指定の記載かと、捨て方が出ていません：%s", s)
	}
	a = w.Restart(a)
	a.Stopped = false
	took, ok := w.Until(time.Minute, func() bool { return a.Has(F1+"/a.md", "B の a") && has(t, b, "*.key") })
	w.Step(time.Minute)
	t.Logf("実際: 止まっている=%v、その間に送ろうとした回数=%d、再開して届くまで=%s（%v）、鍵を送ろうとした回数=%d、B の手元=%q", stopped, n, took, ok, sent("B の鍵"), mustRead(b, F1+"/secret.key"))
	if !stopped || n != 0 || !ok || sent("B の鍵") != 0 || !b.Has(F1+"/secret.key", "B の鍵") {
		t.Fatal("止まり方か、直り方が違います")
	}
}
