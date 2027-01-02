package infrastructure

import (
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// Executable は、起動したときの実行ファイルと、起動したときの場所に今あるものが同じかを答えます（INV-0XFAMEAB）。
type Executable struct {
	path    string
	started [sha256.Size]byte
	ok      bool // 起動したときに読めた

	mu   sync.Mutex
	seen os.FileInfo // いちばん新しく読んだファイル（同じファイルで、大きさも更新時刻も同じなら、読み直さない）
	now  [sha256.Size]byte
}

// NewExecutable は、起動したときに呼びます。started は動いている実行ファイルを読める場所（Linux では /proc/self/exe）、
// path は起動に使った場所です。path がシンボリックリンクなら、差し先を付け替えたことにも気づきます。
func NewExecutable(started, path string) *Executable {
	e := &Executable{path: path}
	e.started, _, e.ok = digestFile(started)
	e.now, e.seen, _ = digestFile(path)
	return e
}

// LaunchPath は、起動に使った場所を返します。arg0 はコマンド行の先頭です。arg0 から見つけたファイルが、動いている
// 実行ファイル（started）でなければ、fallback を返します。
func LaunchPath(arg0, started, fallback string) string {
	p, err := exec.LookPath(arg0)
	if err != nil {
		return fallback
	}
	if p, err = filepath.Abs(p); err != nil {
		return fallback
	}
	a, errA := os.Stat(p)
	b, errB := os.Stat(started)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return fallback
	}
	return p
}

// Same は、今の場所のファイルが、起動したときと同じ中身かを返します。読めなければ同じではありません。
func (e *Executable) Same() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.ok {
		return false
	}
	fi, err := os.Stat(e.path)
	if err != nil {
		return false
	}
	if !os.SameFile(fi, e.seen) || fi.Size() != e.seen.Size() || !fi.ModTime().Equal(e.seen.ModTime()) {
		sum, seen, ok := digestFile(e.path)
		if !ok {
			return false
		}
		e.now, e.seen = sum, seen
	}
	return e.now == e.started
}

func digestFile(path string) (sum [sha256.Size]byte, fi os.FileInfo, ok bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return sum, nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return sum, nil, false
	}
	return sha256.Sum256(b), fi, true
}
