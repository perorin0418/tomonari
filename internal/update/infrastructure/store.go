package infrastructure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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
