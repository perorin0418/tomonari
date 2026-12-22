package infrastructure_test

import (
	"fmt"
	"path/filepath"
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
