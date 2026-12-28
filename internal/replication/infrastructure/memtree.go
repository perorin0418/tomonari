package infrastructure

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// memTree は、MemoryFS のうち、フォルダーの項目の試験で使う様子です。パスはどれも絶対パスです。
type memTree struct {
	dirs    map[string]bool             // 作ってある、空かもしれないフォルダー
	Links   map[string]string           // リンク → 先（先には入らない）
	Denied  map[string]bool             // 読めない権限のファイルかフォルダー
	Busy    map[string]bool             // ほかのソフトが使っているファイル
	Mounts  map[string]bool             // 別のファイルシステムのサブフォルダー
	Drives  map[string]string           // 置き場所 → ドライブの識別（無ければ "home"）
	NoDrive map[string]bool             // 識別を取れない置き場所
	Fold    bool                        // 大文字と小文字を区別しない
	NoExec  bool                        // 実行権を付け外しできない
	Windows bool                        // Windows の名前の決まり
	WalkErr map[string]error            // 並べている途中の誤り
	OnDrive func(root string, call int) // 識別を取るときに呼ぶ（call は、その置き場所で何回目か）
	OnRead  func(full string)           // 写しが中のファイルを読む前に呼ぶ
	driveN  map[string]int
	Writes  map[string]int // 写しが WriteIn で書いた回数
}

func newMemTree() memTree {
	return memTree{dirs: map[string]bool{}, Links: map[string]string{}, Denied: map[string]bool{}, Busy: map[string]bool{},
		Mounts: map[string]bool{}, Drives: map[string]string{}, NoDrive: map[string]bool{}, WalkErr: map[string]error{},
		driveN: map[string]int{}, Writes: map[string]int{}}
}

// Mkdir は、利用者がフォルダーを作ったことを表します。
func (f *MemoryFS) Mkdir(p string) { f.mu.Lock(); f.dirs[p] = true; f.mu.Unlock() }

// Snapshot は、今あるファイルと中身です。
func (f *MemoryFS) Snapshot() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for p, m := range f.files {
		out[p] = string(m.data)
	}
	return out
}

// HasDir は、フォルダーがあるか（作ってあるか、中に何かあるか）を返します。
func (f *MemoryFS) HasDir(p string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.isDir(p) }

func (f *MemoryFS) isDir(p string) bool {
	if f.dirs[p] {
		return true
	}
	for q := range f.files {
		if strings.HasPrefix(q, p+"/") {
			return true
		}
	}
	for q := range f.Links {
		if strings.HasPrefix(q, p+"/") {
			return true
		}
	}
	for q := range f.dirs {
		if strings.HasPrefix(q, p+"/") {
			return true
		}
	}
	return false
}

// RemoveAll は、利用者がフォルダーを丸ごと消したことを表します。
func (f *MemoryFS) RemoveAll(p string) { f.move(p, "") }

// RenameAll は、利用者がファイルかフォルダーの名前を変えたことを表します（更新時刻は変わらない）。
func (f *MemoryFS) RenameAll(from, to string) { f.move(from, to) }

func (f *MemoryFS) move(from, to string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	in := func(q string) (string, bool) {
		if q == from || strings.HasPrefix(q, from+"/") {
			return to + q[len(from):], true
		}
		return "", false
	}
	files, dirs, links := map[string]memFile{}, map[string]bool{}, map[string]string{}
	for q, m := range f.files {
		if n, ok := in(q); !ok {
			files[q] = m
		} else if to != "" {
			files[n] = m
		}
	}
	for q := range f.dirs {
		if n, ok := in(q); !ok {
			dirs[q] = true
		} else if to != "" {
			dirs[n] = true
		}
	}
	for q, t := range f.Links {
		if n, ok := in(q); !ok {
			links[q] = t
		} else if to != "" {
			links[n] = t
		}
	}
	f.files, f.dirs, f.Links = files, dirs, links
}

// Chmod は、利用者が実行権を変えたことを表します。
func (f *MemoryFS) Chmod(p string, exec bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.files[p]; ok {
		m.exec = exec
		f.files[p] = m
	}
}

// IsExec は、実行権があるかを返します。
func (f *MemoryFS) IsExec(p string) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.files[p].exec }

// Walk は、リンクを辿らずに並べます。
func (f *MemoryFS) Walk(root string, skip func(string) bool) (domain.Tree, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := domain.Tree{CaseFold: f.Fold, ExecBits: !f.NoExec}
	if f.Denied[root] {
		return t, fmt.Errorf("%s を読めません（権限がありません）", root)
	}
	if err := f.WalkErr[root]; err != nil {
		return t, err
	}
	if !f.isDir(root) {
		if _, file := f.files[root]; file {
			return t, fmt.Errorf("%s はフォルダーではありません", root)
		}
		return t, nil
	}
	t.Exists = true
	seen := map[string]bool{}
	// add は、p までの段を上から見て、入れるところまで並べます。
	add := func(p string, last domain.TreeEntry) {
		rel := strings.TrimPrefix(p, root+"/")
		segs := strings.Split(rel, "/")
		for i := range segs {
			q := strings.Join(segs[:i+1], "/")
			full := root + "/" + q
			e := domain.TreeEntry{Path: q, Type: domain.TreeDir}
			if i == len(segs)-1 {
				e = last
				e.Path = q
			}
			switch {
			case f.Links[full] != "":
				e = domain.TreeEntry{Path: q, Type: domain.TreeLink}
			case f.Mounts[full]:
				e = domain.TreeEntry{Path: q, Type: domain.TreeMount}
			case f.Denied[full]:
				e = domain.TreeEntry{Path: q, Type: domain.TreeDenied}
			}
			if !seen[q] {
				seen[q] = true
				t.Entries = append(t.Entries, e)
			}
			if e.Type != domain.TreeDir || skip != nil && skip(q) {
				return
			}
		}
	}
	for p, m := range f.files {
		if strings.HasPrefix(p, root+"/") {
			add(p, domain.TreeEntry{Type: domain.TreeFile, Size: int64(len(m.data)), ModTime: m.mod, Exec: m.exec && !f.NoExec})
		}
	}
	for p := range f.dirs {
		if strings.HasPrefix(p, root+"/") {
			add(p, domain.TreeEntry{Type: domain.TreeDir})
		}
	}
	for p := range f.Links {
		if strings.HasPrefix(p, root+"/") {
			add(p, domain.TreeEntry{Type: domain.TreeLink})
		}
	}
	return t, nil
}

func (f *MemoryFS) throughLink(root, p string) bool {
	for q := path.Dir(p); strings.HasPrefix(q, root+"/"); q = path.Dir(q) {
		if f.Links[q] != "" || f.Mounts[q] {
			return true
		}
	}
	return f.Links[p] != ""
}

// actual は、p にあるファイルの、実際の綴りです。
func (f *MemoryFS) actual(p string) (string, bool) {
	if _, ok := f.files[p]; ok {
		return p, true
	}
	if f.Fold {
		for q := range f.files {
			if strings.EqualFold(p, q) {
				return q, true
			}
		}
	}
	return "", false
}

// StatIn は、今の様子です。
func (f *MemoryFS) StatIn(root, p string) (domain.TreeEntry, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	full := root + "/" + p
	if f.throughLink(root, full) {
		return domain.TreeEntry{}, false, domain.ErrInTheWay
	}
	q, ok := f.actual(full)
	if !ok {
		return domain.TreeEntry{}, false, nil
	}
	m := f.files[q]
	return domain.TreeEntry{Path: strings.TrimPrefix(q, root+"/"), Size: int64(len(m.data)), ModTime: m.mod, Exec: m.exec && !f.NoExec}, true, nil
}

// ReadIn は、中身を読みます。
func (f *MemoryFS) ReadIn(root, p string) ([]byte, error) {
	if f.OnRead != nil {
		f.OnRead(root + "/" + p)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	full := root + "/" + p
	m, ok := f.files[full]
	switch {
	case f.throughLink(root, full):
		return nil, domain.ErrInTheWay
	case f.Busy[full]:
		return nil, domain.ErrBusy
	case f.FailRead[full] || f.Denied[full]:
		return nil, errors.New("権限がありません")
	case !ok:
		return nil, fmt.Errorf("%s がありません：%w", full, fs.ErrNotExist)
	}
	return append([]byte(nil), m.data...), nil
}

// WriteIn は、中身を置きます。
func (f *MemoryFS) WriteIn(root, p string, b []byte, mod time.Time, exec *bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	full := root + "/" + p
	if f.throughLink(root, full) || f.isDir(full) {
		return domain.ErrInTheWay
	}
	for q := path.Dir(full); strings.HasPrefix(q, root+"/"); q = path.Dir(q) {
		if _, file := f.files[q]; file {
			return domain.ErrInTheWay
		}
	}
	if q, ok := f.actual(full); ok && q != full {
		return domain.ErrInTheWay
	}
	if f.FailWrite[full] {
		return errors.New("書けません（権限がありません）")
	}
	if mod.IsZero() {
		mod = f.Clock.Now()
	}
	on := f.files[full].exec
	if exec != nil {
		on = *exec
	}
	f.files[full] = memFile{data: append([]byte(nil), b...), mod: mod, exec: on && !f.NoExec}
	f.dirs[root] = true
	for q := path.Dir(full); strings.HasPrefix(q, root+"/"); q = path.Dir(q) {
		f.dirs[q] = true
	}
	f.Writes[full]++
	return nil
}

// RemoveIn は、同じ綴りのファイルを消します。
func (f *MemoryFS) RemoveIn(root, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	full := root + "/" + p
	if f.throughLink(root, full) {
		return domain.ErrInTheWay
	}
	if _, ok := f.files[full]; ok {
		for q := path.Dir(full); strings.HasPrefix(q, root); q = path.Dir(q) {
			f.dirs[q] = true
		}
	}
	delete(f.files, full)
	return nil
}

// SetExec は、実行権を付け外しします。
func (f *MemoryFS) SetExec(root, p string, on bool) error { f.Chmod(root+"/"+p, on); return nil }

// RemoveEmptyDir は、空のフォルダーを消します。
func (f *MemoryFS) RemoveEmptyDir(root, p string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	full := root + "/" + p
	delete(f.dirs, full)
	if f.isDir(full) {
		f.dirs[full] = true
	}
	return nil
}

// Drive は、差し替えた識別です。
func (f *MemoryFS) Drive(root string) (string, bool) {
	f.mu.Lock()
	f.driveN[root]++
	n, hook := f.driveN[root], f.OnDrive
	f.mu.Unlock()
	if hook != nil {
		hook(root, n)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.NoDrive[root] {
		return "", false
	}
	if id := f.Drives[root]; id != "" {
		return id, true
	}
	return "home", true
}

// ValidName は、この PC の OS で使える名前かです。
func (f *MemoryFS) ValidName(p string) bool { return !f.Windows || validWindowsPath(p) }
