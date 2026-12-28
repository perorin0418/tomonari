package infrastructure

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"

	"github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// OSFS は、この PC の本物のファイルです。Home は、tomonari の状態のフォルダーです（同じファイルシステムにある置き場所を見分けるため）。
type OSFS struct{ Home string }

func (f OSFS) native(p string) string { return filepath.FromSlash(p) }

// Stat はファイルの様子を返します。
func (f OSFS) Stat(p string) (domain.LocalFile, error) {
	fi, err := os.Stat(f.native(p))
	if errors.Is(err, fs.ErrNotExist) {
		return domain.LocalFile{}, nil
	}
	if err != nil {
		return domain.LocalFile{}, err
	}
	if fi.IsDir() {
		return domain.LocalFile{}, errors.New(p + " はフォルダーです。置き場所にはファイルを指定してください")
	}
	return domain.LocalFile{Exists: true, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// Read は中身を読みます。
func (f OSFS) Read(p string) ([]byte, error) { return os.ReadFile(f.native(p)) }

// WriteAt は、いったん別名で書いてから置き換えます（書きかけをほかに見せない）。元の権限は保ち、更新時刻を mod にします。
func (f OSFS) WriteAt(p string, b []byte, mod time.Time) error {
	n := f.native(p)
	if !filepath.IsAbs(n) {
		return errors.New(p + " は、この PC の絶対パスではありません")
	}
	if err := os.MkdirAll(filepath.Dir(n), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(n); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(n), "~"+filepath.Base(n)+".tomonari~")
	err := os.WriteFile(tmp, b, mode)
	if err == nil && !mod.IsZero() {
		err = os.Chtimes(tmp, mod, mod)
	}
	if err == nil {
		err = os.Rename(tmp, n)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// Remove はファイルを消します。無ければ何もしません。
func (f OSFS) Remove(p string) error {
	err := os.Remove(f.native(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// List は、フォルダーの直下のファイル名を返します。
func (f OSFS) List(dir string) ([]string, error) {
	ents, err := os.ReadDir(f.native(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && !strings.Contains(e.Name(), "~") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// StateFile は、写しの状態を、利用者だけが読める JSON のファイルに覚えます。
// 常駐とコマンドの両方が使うので、ほかのプロセスが書き換えたかを、ファイルの更新時刻と大きさで見分けます。
type StateFile struct {
	Path string
	mu   sync.Mutex
	seen fileStamp
	last [32]byte // 最後に読み書きした中身の指紋
}

type fileStamp struct {
	mod  time.Time
	size int64
	ok   bool
}

func stampOf(p string) fileStamp {
	fi, err := os.Stat(p)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{mod: fi.ModTime(), size: fi.Size(), ok: true}
}

// Changed は、前に読み書きした後に、ほかのプロセスが書き換えたかを返します。
func (s *StateFile) Changed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return stampOf(s.Path) != s.seen
}

// Load は状態を読みます。
func (s *StateFile) Load() (*application.State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		s.seen = fileStamp{}
		return application.NewState(), nil
	}
	if err != nil {
		return nil, err
	}
	st := application.NewState()
	if err := json.Unmarshal(b, st); err != nil {
		return nil, err
	}
	s.seen, s.last = stampOf(s.Path), sha256.Sum256(b)
	s.loadFolders(st)
	if len(st.Legacy) > 0 && st.LegacySavedAt.IsZero() {
		st.LegacySavedAt = s.seen.mod // 前の版では、このときまでファイルがあったとみなす（INV-0126）
	}
	return st.Clone(), nil
}

// Save は状態を書きます。
func (s *StateFile) Save(st *application.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.saveFolders(st); err != nil {
		return err
	}
	light, err := s.lighten(st)
	if err != nil {
		return err
	}
	b, err := json.Marshal(light)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	if sum == s.last && s.seen != (fileStamp{}) && stampOf(s.Path) == s.seen {
		return nil // 何も変わっていない：見回りのたびに書かない（INV-0126）
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		return err
	}
	s.seen, s.last = stampOf(s.Path), sum
	s.sweep(st)
	return nil
}

// FileLock は、PC の中のロックのファイルです（常駐とコマンドが同時に状態を書き換えないため）。
func FileLock(path string) func() (func(), error) {
	l := flock.New(path)
	var mu sync.Mutex // flock は、同じ値がもう取っていると待たずに成功を返すので、同じプロセスの中（画面の操作どうし）はこちらで待つ
	return func() (func(), error) {
		mu.Lock()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			mu.Unlock()
			return nil, err
		}
		if err := l.Lock(); err != nil {
			mu.Unlock()
			return nil, err
		}
		return func() { _ = l.Unlock(); mu.Unlock() }, nil
	}
}
