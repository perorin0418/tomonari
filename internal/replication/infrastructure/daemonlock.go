package infrastructure

import (
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"

	"github.com/perorin0418/tomonari/internal/replication/application"
)

// DaemonLock は、常駐が動いているかを、ファイルのロックで見分けます。
type DaemonLock struct{ Path string }

// Hold は、常駐が動いている間ロックを取り続けます。前の常駐が終わるところなら、しばらく待ちます。
func (l DaemonLock) Hold(wait time.Duration) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o700); err != nil {
		return nil, err
	}
	f := flock.New(l.Path)
	for end := time.Now().Add(wait); ; time.Sleep(200 * time.Millisecond) {
		ok, err := f.TryLock()
		if err != nil {
			return nil, err
		}
		if ok {
			return func() { _ = f.Unlock() }, nil
		}
		if time.Now().After(end) {
			return nil, application.ErrDaemonRunning
		}
	}
}

// Alive は、常駐が動いているかを返します。
func (l DaemonLock) Alive() bool {
	if _, err := os.Stat(l.Path); err != nil {
		return false
	}
	f := flock.New(l.Path)
	ok, err := f.TryRLock()
	if ok {
		_ = f.Unlock()
	}
	return err == nil && !ok
}
