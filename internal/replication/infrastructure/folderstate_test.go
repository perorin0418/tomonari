package infrastructure_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// onDisk は、PC A の状態を本物のファイルに覚えさせた場です。
func onDisk(t *testing.T) (*rinfra.World, *rinfra.Device, *rinfra.Device, string) {
	t.Helper()
	w, a, b := folderPair(t, three...)
	dir := t.TempDir()
	store := &rinfra.StateFile{Path: filepath.Join(dir, "state.json")}
	st := a.Engine.State().Clone()
	st.FolderIDs = map[domain.ItemName]string{} // まだどのファイルにも書いていない
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	a.Engine.Store = &rinfra.StateFile{Path: store.Path}
	w.Restart(a)
	w.Settle()
	return w, a, b, dir
}

// INV-0101（常駐が止まっても失わない）：フォルダーの写しと中身は、別のファイルから読み直しても続きから同期する。
func TestFolderStateSurvivesRestart(t *testing.T) {
	w, a, b, dir := onDisk(t)
	b.Offline()
	a.FS.RemoveAll(F1 + "/b.md")
	put(a, F1, "a.md", "A2")
	a.Offline()
	w.Step(90 * time.Second)
	files, _ := filepath.Glob(filepath.Join(dir, "folders", "*"))
	a.Engine.Store = &rinfra.StateFile{Path: filepath.Join(dir, "state.json")}
	w.Restart(a)
	a.Online()
	b.Online()
	took, ok := w.Until(5*time.Minute, func() bool { return same(b, F1, "a.md", "A2", "x/c.md", "c") })
	t.Logf("実際: 別のファイル=%d 個、起動し直した後に届いた=%v（%v）、選び待ち=%v", len(files), ok, took, a.Folder("skills").Pending)
	check(t, len(files) > 0 && ok && !a.Folder("skills").Pending, "続きから同期していません")
}

// 覚えのファイルが壊れていたら、その項目だけを止めて理由を示し、手元も、ほかの PC も変えない。
func TestFolderStateBroken(t *testing.T) {
	w, a, b, dir := onDisk(t)
	files, _ := filepath.Glob(filepath.Join(dir, "folders", "*.json"))
	check(t, len(files) == 1, "覚えのファイルの数が違います")
	if err := os.WriteFile(files[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.Engine.Store = &rinfra.StateFile{Path: filepath.Join(dir, "state.json")}
	w.Restart(a)
	a.FS.RemoveAll(F1 + "/b.md")
	w.Step(90 * time.Second)
	w.Step(90 * time.Second)
	left, _ := os.ReadFile(files[0])
	said := lines(a)
	t.Logf("実際: 状態=%q、PC B はそのまま=%v、壊れたファイル=%q", said, same(b, F1, three...), left)
	check(t, strings.Contains(said, "同期を止めています") && same(b, F1, three...) && string(left) == "{", "壊れた覚えの扱いが違います")
}

// 途中で書けなかったフォルダーの写しは、次に書けるときに書き直す。
func TestFolderStateRetriesAfterFailedSave(t *testing.T) {
	_, a, _ := folderPair(t, three...)
	dir := t.TempDir()
	path, folders := filepath.Join(dir, "state.json"), filepath.Join(dir, "folders")
	store := &rinfra.StateFile{Path: path}
	st := a.Engine.State()
	st.FolderIDs = map[domain.ItemName]string{}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(folders, folders+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(folders, nil, 0o600); err != nil { // フォルダーを作れない
		t.Fatal(err)
	}
	st.Folders["skills"].Left = 7
	sum := sha256.Sum256([]byte("new"))
	st.Folders["skills"].Members["a.md"].Contents = map[string][]byte{hex.EncodeToString(sum[:]): []byte("new")} // 中身を書くところで失敗する
	st.Touch("skills")
	failed := store.Save(st)
	if err := os.Remove(folders); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(folders+".away", folders); err != nil {
		t.Fatal(err)
	}
	again := store.Save(st)
	got, err := (&rinfra.StateFile{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("実際: 1 回目=%v、2 回目=%v、読み直した残り=%d", failed, again, got.Folders["skills"].Left)
	check(t, failed != nil && again == nil && got.Folders["skills"].Left == 7, "書けなかった写しが残りません")
}
