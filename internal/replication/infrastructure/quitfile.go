package infrastructure

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// QuitFile は、終了の頼みを PC の中の小さなファイルに残します。
type QuitFile struct{ Path string }

// Load は頼みを読みます。ファイルが無ければ、頼みはありません。
func (q QuitFile) Load() (domain.QuitRequest, error) {
	var r domain.QuitRequest
	_, err := loadSmall(q.Path, &r)
	return r, err
}

// Save は頼みを残します。
func (q QuitFile) Save(r domain.QuitRequest) error { return saveSmall(q.Path, r) }

// Remove は頼みを消します。
func (q QuitFile) Remove() error { return removeSmall(q.Path) }

// LinkFile は、常駐が気づいたつながりの様子を残すファイルです。
type LinkFile struct{ Path string }

// Load は様子を読みます。
func (l LinkFile) Load() (application.Link, bool, error) {
	var v application.Link
	ok, err := loadSmall(l.Path, &v)
	return v, ok, err
}

// Save は様子を残します。
func (l LinkFile) Save(v application.Link) error { return saveSmall(l.Path, v) }

// Remove は様子を消します。
func (l LinkFile) Remove() error { return removeSmall(l.Path) }

func loadSmall(path string, v any) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func saveSmall(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func removeSmall(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
