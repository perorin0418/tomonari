package infrastructure_test

import (
	"fmt"
	"path"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0XFB3YT0-12-NO-WAIT（一覧の読み取りは、記載を書き直さず、通知せず、通知の覚えを変えない）
func TestAC_0XFB3YT0_12_ListWritesNothing(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.NewDevice("A")
	d.AddItem("a", "/h/a")
	loose, bad := rinfra.EntryPath("a"), rinfra.EntryPath("broken")
	written, _ := d.FS.Read(loose)
	d.Write(loose, string(written)+"\n\n")
	d.Write(bad, "???")
	before, _ := d.FS.Read(loose)
	notes := d.BadNotes.Count()
	items, problems, err := d.List.Peek()
	after, _ := d.FS.Read(loose)
	t.Logf("実際: 項目=%d、誤り=%d、誤りの有無=%v、書き直した=%v、通知=%d、err=%v", len(items), len(problems), d.List.PeekHasBadEntry(), string(before) != string(after), d.BadNotes.Count()-notes, err)
	if err != nil || len(items) != 2 || len(problems) != 1 || !d.List.PeekHasBadEntry() || string(before) != string(after) || d.BadNotes.Count() != notes {
		t.Fatal("読むだけで書き直したか、通知したか、一覧が違います")
	}
	_, _, _ = d.List.List()
	t.Logf("実際: ふつうの一覧の後の通知=%d（%s）", d.BadNotes.Count()-notes, fmt.Sprint(path.Base(bad)))
	if d.BadNotes.Count() != notes+1 {
		t.Fatal("通知の覚えが、読み取りで変わっています")
	}
}
