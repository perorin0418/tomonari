package infrastructure

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// CreateNew は、同じ名前のファイルが無いときだけ置きます（INV-0150）。フォルダーが無ければ作ります。
// 同じフォルダーに別名（~名前.tomonari~）で書き、更新時刻を合わせてから、上書きしない形で本当の名前を付けます
// （Linux などはハードリンク、Windows は上書きしない名前の付け替え。spec/detail/model-replication.md）。
func (f OSFS) CreateNew(p string, b []byte, mod time.Time) error {
	n := f.native(p)
	if !filepath.IsAbs(n) {
		return errors.New(p + " は、この PC の絶対パスではありません")
	}
	if err := os.MkdirAll(filepath.Dir(n), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(n), "~"+filepath.Base(n)+".tomonari~")
	err := os.WriteFile(tmp, b, 0o644)
	if err == nil && !mod.IsZero() {
		err = os.Chtimes(tmp, mod, mod)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	excl, err := nameIfAbsent(tmp, n)
	_ = os.Remove(tmp) // 名前を付けた後も、付けられなかったときも、別名は消す
	switch {
	case errors.Is(err, fs.ErrExist):
		return domain.ErrExists // ほかのプログラムが先に置いた
	case excl:
		return createExclusive(n, b, mod)
	}
	return err
}

// createExclusive は、無いときだけ作る形で開いて書きます。途中で失敗したら、開いたファイルと、名前の今のファイルが
// 同じとき（ファイルの識別が同じとき）だけ消します（ほかのプログラムが置き換えたファイルを消さない）。
func createExclusive(n string, b []byte, mod time.Time) error {
	fh, err := os.OpenFile(n, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return domain.ErrExists
	}
	if err != nil {
		return err
	}
	mine, serr := fh.Stat()
	_, err = fh.Write(b)
	if cerr := fh.Close(); err == nil {
		err = cerr
	}
	if err == nil && !mod.IsZero() {
		err = os.Chtimes(n, mod, mod)
	}
	if err != nil && serr == nil {
		if now, e := os.Stat(n); e == nil && os.SameFile(mine, now) {
			_ = os.Remove(n)
		}
	}
	return err
}
