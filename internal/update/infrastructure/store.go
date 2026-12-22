package infrastructure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"

	"github.com/perorin0418/tomonari/internal/update/application"
)

// MemoryFile は、自動アップデートの覚えを JSON のファイルに置きます。常駐だけが書き、状態を見るコマンドが読みます。
type MemoryFile struct{ Path string }

// Load は覚えを読みます。壊れていたら、空の覚えで続けます（確かめ直せば元に戻るため）。
func (f MemoryFile) Load() (application.Memory, error) {
	var m application.Memory
	b, err := os.ReadFile(f.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		fmt.Fprintf(os.Stderr, "tomonari: 自動アップデートの覚え %s が壊れていたので、空の覚えで続けます：%v\n", f.Path, err)
		return application.Memory{}, nil
	}
	return m, nil
}

// Save は、別名で書いてから置き換えます。
func (f MemoryFile) Save(m application.Memory) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	tmp := f.Path + ".tmp"
	if err := writeSynced(tmp, b); err != nil {
		return err
	}
	return os.Rename(tmp, f.Path)
}

// writeSynced は、ディスクに書き終えるまで待ちます（電源が切れても、失敗した版の覚えを失わないため）。
func writeSynced(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}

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
			return nil, errors.New("常駐はもう動いています")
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
