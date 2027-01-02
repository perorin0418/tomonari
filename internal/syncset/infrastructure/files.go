// Package infrastructure は、同期の一覧（syncset）の記載・置き場所・通知の覚えを、
// この PC の中のファイルとして読み書きします。保管庫や暗号には触れません。
package infrastructure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/syncset/application"
	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// EntryDir は、項目の記載のファイルを置くフォルダーです。写しがこのフォルダーを同期します。
type EntryDir struct{ Dir string }

// List は、フォルダーの記載のファイルを読みます。
func (e EntryDir) List() (map[string][]byte, error) {
	out := map[string][]byte{}
	ents, err := os.ReadDir(e.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, de := range ents {
		if strings.Contains(de.Name(), "~") { // ~ は書きかけの一時ファイルの印（記載のファイル名には出ない）
			continue
		}
		b, err := os.ReadFile(filepath.Join(e.Dir, de.Name())) // フォルダーなど、ファイルでないものも読めない
		if err != nil {
			out[de.Name()] = nil // 読めない記載は、その記載だけを誤りとして扱い、ほかの項目は続ける（E2E-0012）
			continue
		}
		if b == nil {
			b = []byte{}
		}
		out[de.Name()] = b
	}
	return out, nil
}

// Write は、記載のファイルを書きます（いったん別名で書いて置き換えます）。
func (e EntryDir) Write(fileName string, data []byte) error {
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(e.Dir, fileName), data, 0o600)
}

// Rewrite は、更新時刻を変えずに記載のファイルを書き直します。
func (e EntryDir) Rewrite(fileName string, data []byte) error {
	p := filepath.Join(e.Dir, fileName)
	fi, err := os.Stat(p)
	if err != nil {
		return err
	}
	return writeAtomicAt(p, data, 0o600, fi.ModTime())
}

// CanRewrite は、記載のフォルダーに書けるか（権限・読み取り専用・空き容量）を、何も書かずに確かめます。
func (e EntryDir) CanRewrite(string) error { return writable(e.Dir) }

// LocationFile は、この PC の置き場所の組を JSON のファイルに持ちます。フォルダーの置き場所は、前の版の tomonari が
// 読めるように、別のファイルに分けます（spec/detail/model-syncset.md）。
type LocationFile struct {
	Path    string
	Folders string // フォルダーの置き場所のファイル
}

// Load は、置き場所の組を読みます。
func (l LocationFile) Load() (*domain.DeviceLocations, error) {
	d := domain.NewDeviceLocations()
	if err := loadLocations(d, l.Path, domain.FileItem); err != nil {
		return nil, err
	}
	if l.Folders != "" {
		if err := loadLocations(d, l.Folders, domain.FolderItem); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func loadLocations(d *domain.DeviceLocations, path string, kind domain.ItemKind) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var raw map[string][]string
	if err := json.Unmarshal(b, &raw); err != nil {
		return fmt.Errorf("この PC の置き場所を覚えるファイル %s が壊れていて読めないので、同期を止めています。別の場所へ移してから、置き場所を指定し直してください（%w）", path, err)
	}
	names := make([]string, 0, len(raw))
	for n := range raw {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, p := range raw[n] {
			d.Restore(domain.ItemName(n), domain.Location(p), kind)
		}
	}
	return nil
}

// Save は、置き場所の組を書きます。
func (l LocationFile) Save(d *domain.DeviceLocations) error {
	if err := saveLocations(d, l.Path, domain.FileItem); err != nil || l.Folders == "" {
		return err
	}
	return saveLocations(d, l.Folders, domain.FolderItem)
}

func saveLocations(d *domain.DeviceLocations, path string, kind domain.ItemKind) error {
	raw := map[string][]string{}
	for _, n := range d.Names() {
		for _, loc := range d.OfKind(n, kind) {
			raw[string(n)] = append(raw[string(n)], string(loc))
		}
	}
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err == nil && string(old) == string(b) || errors.Is(err, fs.ErrNotExist) && len(raw) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeAtomic(path, b, 0o600)
}

// ExcludeDirs は、除外の記載を、項目の記載のファイル名ごとのフォルダーに置きます。
func ExcludeDirs(dir string) func(itemFile string) application.EntryStore {
	return func(itemFile string) application.EntryStore { return EntryDir{Dir: filepath.Join(dir, itemFile)} }
}

// KindFile は、最後に正しく読めた記載の種類を覚えるファイルです。
type KindFile struct{ Path string }

// Kinds は覚えを読みます。
func (k KindFile) Kinds() (map[string]string, error) { return NotifiedFile(k).Notified() }

// SetKinds は覚えを書きます。
func (k KindFile) SetKinds(m map[string]string) error { return NotifiedFile(k).SetNotified(m) }

// IsFile は、フォルダーでないものがもうあるかです。
func IsFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// NotifiedFile は、記載の誤りについて通知したかを覚えるファイルです。
type NotifiedFile struct{ Path string }

// Notified は覚えを読みます。
func (n NotifiedFile) Notified() (map[string]string, error) {
	out := map[string]string{}
	b, err := os.ReadFile(n.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]string{}, nil // 壊れた覚え：もう一度知らせるだけで、同期は止めない
	}
	return out, nil
}

// SetNotified は覚えを書きます。
func (n NotifiedFile) SetNotified(m map[string]string) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(n.Path), 0o700); err != nil {
		return err
	}
	return writeAtomic(n.Path, b, 0o600)
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	return writeAtomicAt(path, data, mode, time.Time{})
}

// writeAtomicAt は、別名で書いてから置き換えます。mod が空でなければ、更新時刻をそれにします。
func writeAtomicAt(path string, data []byte, mode os.FileMode, mod time.Time) error {
	tmp := filepath.Join(filepath.Dir(path), "~"+filepath.Base(path)+"~")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync() // 電源が落ちても、空のファイルに置き換わらないように
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if !mod.IsZero() {
		if err := os.Chtimes(tmp, mod, mod); err != nil {
			return err
		}
	}
	return os.Rename(tmp, path)
}

// RealPath は、置き場所を実体のパスに直します（シンボリックリンクを辿る）。
// まだ無いファイルは、あるところまでの親フォルダーを辿ります。届いた後に同じファイルになる置き場所を見つけるためです（INV-0006）。
func RealPath(p string) string {
	rest := ""
	for dir := p; ; {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.ToSlash(filepath.Join(r, rest))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p
		}
		rest, dir = filepath.Join(filepath.Base(dir), rest), parent
	}
}
