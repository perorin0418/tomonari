package infrastructure_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
	"github.com/perorin0418/tomonari/internal/syncset/infrastructure"
)

// 画面の操作は、同じプロセスの中で同時に届く。置き場所の指定は、どれも失われない。
func TestConcurrentSetLocation(t *testing.T) {
	dir := t.TempDir()
	s := &application.Service{Entries: infrastructure.EntryDir{Dir: filepath.Join(dir, "items")}, Locations: infrastructure.LocationFile{Path: filepath.Join(dir, "locations")},
		Notifier: &rinfra.CountingNotifier{}, Memory: &infrastructure.MemoryNotified{}, Platform: domain.Linux, Lock: rinfra.FileLock(filepath.Join(dir, "lock"))}
	if _, err := s.Add("a"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if _, err := s.SetLocation("a", fmt.Sprintf("/home/u/%d", i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	items, _, err := s.List()
	t.Logf("実際: 誤り=%v、項目=%+v", err, items)
	if err != nil || len(items) != 1 || len(items[0].Locations) != 8 {
		t.Fatal("同時に指定した置き場所が失われました")
	}
}

// 置き場所のファイルが壊れたら、どのファイルをどう直すかを示し、記載の誤りとして知らせる（どの項目も写せないため）。
func TestBrokenLocationFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locations")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &application.Service{Entries: infrastructure.EntryDir{Dir: filepath.Join(dir, "items")}, Locations: infrastructure.LocationFile{Path: path}, Platform: domain.Linux}
	_, _, err := s.List()
	_, add := s.Add("new")
	files, _ := s.Entries.List()
	t.Logf("実際: 誤り=%v、印=%v、足そうとした結果=%v、書かれた記載=%d 個", err, s.HasBadEntry(), add, len(files))
	if add == nil || len(files) != 0 {
		t.Fatal("失敗と見せながら、全 PC の一覧に足しました")
	}
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "指定し直して") || !s.HasBadEntry() {
		t.Fatal("壊れたファイルと直し方が分かりません")
	}
}

// AC-0011-42・AC-0009-38（外したことを写しに伝えられなかったら、次に置き場所を指定する前に伝え直す）
func TestUnsetToldAgain(t *testing.T) {
	dir := t.TempDir()
	var told []string
	fail := true
	s := &application.Service{Entries: infrastructure.EntryDir{Dir: filepath.Join(dir, "items")}, Locations: infrastructure.LocationFile{Path: filepath.Join(dir, "locations"), Folders: filepath.Join(dir, "folders")}, Platform: domain.Linux}
	for _, op := range []func() error{func() error { _, err := s.AddItem("a", domain.FolderItem); return err }, func() error { _, err := s.SetLocation("a", "/x"); return err }} {
		if err := op(); err != nil {
			t.Fatal(err)
		}
	}
	s.OnUnset = func(ev domain.SyncItemChanged) error {
		if fail {
			return errors.New("状態を書けません")
		}
		items, _, _ := s.Reload()
		told = append(told, fmt.Sprintf("%s:%d", ev.ItemName, len(items[0].Locations)))
		return nil
	}
	_, unset := s.UnsetLocation("a", "/x")
	_, refused := s.SetLocation("a", "/x")
	items, _, _ := s.Reload()
	none := len(items[0].Locations) == 0
	fail = false
	_, again := s.SetLocation("a", "/x")
	t.Logf("実際: 外す=%v、伝わらないうちの指定=%v（置き場所は無いまま=%v）、伝わる指定=%v、伝えたときの置き場所の数=%v", unset, refused, none, again, told)
	if unset != nil || refused == nil || !none || again != nil || len(told) != 1 || told[0] != "a:0" {
		t.Fatal("外したことが伝わる前に、置き場所を指定できました")
	}
}
