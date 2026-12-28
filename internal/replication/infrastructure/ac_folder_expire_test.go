package infrastructure_test

import (
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
)

// tagged は、期限切れのタグごとの、保管庫にあるものの数です（"" はタグの無いもの）。
func tagged(objects map[string]map[string]string) map[string]int {
	n := map[string]int{}
	for _, tags := range objects {
		n[tags[application.ExpireTagKey]]++
	}
	return n
}

// REQ-0004-02（30 日は戻せる）：フォルダーの中のファイルでも、期限切れのタグは消した印と消す前の版だけに付き、
// 遅れて送った分は日数を減らす。同じ名前で作り直すと、消した印のタグは残らない。S3 が使っている中身を消さないため。
func TestFolderExpireTags(t *testing.T) {
	w, a, b := folderPair(t, three...)
	count := func() map[string]int {
		all := map[string]map[string]string{}
		for k, o := range w.Cloud.Objects() {
			all[k] = o.Tags
		}
		return tagged(all)
	}
	before := count()
	a.Offline()
	a.FS.RemoveAll(F1 + "/b.md")
	w.Settle()
	w.Step(10 * 24 * time.Hour)
	a.Online()
	w.Until(5*time.Minute, func() bool { return same(b, F1, "a.md", "a", "x/c.md", "c") })
	w.Settle()
	gone := count()
	put(a, F1, "b.md", "again")
	w.Until(5*time.Minute, func() bool { return same(b, F1, "a.md", "a", "b.md", "again", "x/c.md", "c") })
	w.Settle()
	back := count()
	t.Logf("実際: 初め=%v、10 日前に消した分を送った後=%v、作り直した後=%v、S3 の設定=%d 日", before, gone, back, w.Cloud.Rules["expire-in-20"])
	check(t, len(before) == 1 && before[""] > 0 && gone["expire-in-20"] == 2 && len(gone) == 2 && back["expire-in-20"] == 1 && len(back) == 2 && w.Cloud.Rules["expire-in-20"] == 20, "期限切れのタグが違います")
}
