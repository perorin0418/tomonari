package infrastructure_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

func TestDaemonLock(t *testing.T) {
	dir := t.TempDir()
	l := rinfra.DaemonLock{Path: filepath.Join(dir, "daemon.lock")}
	if l.Alive() {
		t.Fatal("動いていない常駐が動いていると出ました")
	}
	release, err := l.Hold(0)
	if err != nil || !l.Alive() {
		t.Fatal("動いている常駐が見えません", err)
	}
	if _, err := l.Hold(0); !errors.Is(err, application.ErrDaemonRunning) {
		t.Fatal("2 つ目の常駐を始められました")
	}
	release()
	if l.Alive() {
		t.Fatal("終わった常駐が動いていると出ました")
	}
}

// 常駐がもう動いているのと、ロックのファイルを作れないのは、別の誤り
func TestDaemonLockCannotOpen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := rinfra.DaemonLock{Path: filepath.Join(file, "daemon.lock")}.Hold(0)
	t.Logf("実際: %v", err)
	if err == nil || errors.Is(err, application.ErrDaemonRunning) {
		t.Fatal("動いている常駐と見分けられません")
	}
}

// 同じプロセスの中の 2 つの操作（画面の操作どうし）も、1 つずつ進む
func TestFileLockInProcess(t *testing.T) {
	lock := rinfra.FileLock(filepath.Join(t.TempDir(), "lock"))
	var wg sync.WaitGroup
	inside, most, mu := 0, 0, sync.Mutex{}
	for range 8 {
		wg.Go(func() {
			unlock, err := lock()
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			inside++
			most = max(most, inside)
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			mu.Lock()
			inside--
			mu.Unlock()
			unlock()
		})
	}
	wg.Wait()
	t.Logf("実際: 同時に入った数=%d", most)
	if most != 1 {
		t.Fatal("ロックが効いていません")
	}
}
