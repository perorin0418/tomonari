package infrastructure

import (
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// tempMark は、写しが書くときの一時ファイルの名前の終わりです。中のファイルに数えません（POL-0160-MEMBER-PATH）。
const tempMark = ".tomonari~"

func isTemp(name string) bool {
	return strings.HasPrefix(name, "~") && strings.HasSuffix(name, tempMark)
}

// tempName は、書くときの一時ファイルの名前です。長い名前のファイルも書けるように、長さを決めておきます。
func tempName(base string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(base))
	return fmt.Sprintf("~%016x%s", h.Sum64(), tempMark)
}

// tempAge は、残った一時ファイルを片付けるまでの長さです。
const tempAge = 10 * time.Minute

func (f OSFS) rootOf(root string) (string, error) {
	n := f.native(root)
	if real, err := filepath.EvalSymlinks(n); err == nil {
		return real, nil // 置き場所のフォルダーそのものがリンクなら、辿った先を使う
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return n, nil
}

// Walk は、リンクを辿らずに並べます。
func (f OSFS) Walk(root string, skip func(string) bool) (domain.Tree, error) {
	var t domain.Tree
	base, err := f.rootOf(root)
	if err != nil {
		return t, err
	}
	fi, err := os.Stat(base)
	if errors.Is(err, fs.ErrNotExist) && !unreachable(err) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	if !fi.IsDir() {
		return t, errors.New(root + " はフォルダーではありません")
	}
	t.Exists = true
	t.CaseFold, t.ExecBits = traitsOf(base)
	dev := deviceOf(fi)
	var walk func(rel string) error
	walk = func(rel string) error {
		ents, err := os.ReadDir(filepath.Join(base, filepath.FromSlash(rel)))
		if err != nil {
			if rel == "" {
				return err
			}
			if errors.Is(err, fs.ErrNotExist) && !unreachable(err) {
				return nil // 並べている間に消えた
			}
			t.Entries = append(t.Entries, domain.TreeEntry{Path: rel, Type: domain.TreeDenied})
			return nil
		}
		if rel != "" {
			t.Entries = append(t.Entries, domain.TreeEntry{Path: rel, Type: domain.TreeDir})
		}
		for _, d := range ents {
			p := d.Name()
			if rel != "" {
				p = rel + "/" + p
			}
			info, err := d.Info()
			if errors.Is(err, fs.ErrNotExist) {
				continue // 並べている間に消えた
			}
			if err != nil {
				t.Entries = append(t.Entries, domain.TreeEntry{Path: p, Type: domain.TreeDenied})
				continue
			}
			switch {
			case isTemp(d.Name()):
				if time.Since(info.ModTime()) > tempAge && info.Mode().IsRegular() {
					_ = os.Remove(filepath.Join(base, filepath.FromSlash(p)))
				}
			case info.Mode()&fs.ModeSymlink != 0 || isReparse(info):
				t.Entries = append(t.Entries, domain.TreeEntry{Path: p, Type: domain.TreeLink})
			case info.IsDir():
				if deviceOf(info) != dev {
					t.Entries = append(t.Entries, domain.TreeEntry{Path: p, Type: domain.TreeMount})
				} else if skip != nil && skip(p) {
					t.Entries = append(t.Entries, domain.TreeEntry{Path: p, Type: domain.TreeDir})
				} else if err := walk(p); err != nil {
					return err
				}
			case info.Mode().IsRegular():
				t.Entries = append(t.Entries, entryOf(p, info))
			default:
				t.Entries = append(t.Entries, domain.TreeEntry{Path: p, Type: domain.TreeOther})
			}
		}
		return nil
	}
	return t, walk("")
}

func entryOf(p string, info fs.FileInfo) domain.TreeEntry {
	return domain.TreeEntry{Path: p, Type: domain.TreeFile, Size: info.Size(), ModTime: info.ModTime(), Changed: changedAt(info), Exec: info.Mode()&0o100 != 0}
}

// inside は、置き場所のフォルダーの中の、本物のパスです。途中の段がリンクなら ErrInTheWay です。
func (f OSFS) inside(root, p string) (string, error) {
	if !domain.SafeMemberPath(p) || !filepath.IsLocal(filepath.FromSlash(p)) {
		return "", domain.ErrInTheWay
	}
	cur, err := f.rootOf(root)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(cur) {
		return "", errors.New(root + " は、この PC の絶対パスではありません")
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		cur = filepath.Join(cur, s)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.Join(append([]string{cur}, segs[i+1:]...)...), nil
		}
		if err != nil {
			if i < len(segs)-1 {
				return "", domain.ErrInTheWay // 途中の段がファイル
			}
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 || isReparse(fi) || i < len(segs)-1 && !fi.IsDir() {
			return "", domain.ErrInTheWay
		}
	}
	return cur, nil
}

// spelling は、フォルダーの中の、名前の実際の綴りです。
func spelling(full string) string {
	name := filepath.Base(full)
	ents, err := os.ReadDir(filepath.Dir(full))
	if err != nil {
		return name
	}
	other := name
	for _, d := range ents {
		if d.Name() == name {
			return name
		}
		if strings.EqualFold(d.Name(), name) {
			other = d.Name()
		}
	}
	return other
}

// StatIn は、今の様子です。
func (f OSFS) StatIn(root, p string) (domain.TreeEntry, bool, error) {
	full, err := f.inside(root, p)
	if err != nil {
		return domain.TreeEntry{}, false, err
	}
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.TreeEntry{}, false, nil
	}
	if err != nil {
		return domain.TreeEntry{}, false, err
	}
	if !fi.Mode().IsRegular() {
		return domain.TreeEntry{}, false, domain.ErrInTheWay
	}
	actual := p
	if fold, _ := traitsOf(filepath.Dir(full)); fold {
		segs := strings.Split(p, "/")
		segs[len(segs)-1] = spelling(full)
		actual = strings.Join(segs, "/")
	}
	return entryOf(actual, fi), true, nil
}

// ReadIn は、中身を読みます。
func (f OSFS) ReadIn(root, p string) ([]byte, error) {
	full, err := f.inside(root, p)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(full)
	if err != nil && isBusy(err) {
		return nil, domain.ErrBusy
	}
	return b, err
}

// WriteIn は、いったん別名で書いてから置き換えます。
func (f OSFS) WriteIn(root, p string, b []byte, mod time.Time, exec *bool) error {
	full, err := f.inside(root, p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if full, err = f.inside(root, p); err != nil { // フォルダーを作った後に、途中の段を確かめ直す
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Lstat(full); err == nil {
		if fi.IsDir() || spelling(full) != filepath.Base(full) {
			return domain.ErrInTheWay
		}
		mode = fi.Mode().Perm()
	}
	if exec != nil {
		mode = withExec(mode, *exec)
	}
	tmp := filepath.Join(filepath.Dir(full), tempName(filepath.Base(full)))
	err = os.WriteFile(tmp, b, mode)
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err == nil && !mod.IsZero() {
		err = os.Chtimes(tmp, mod, mod)
	}
	if err == nil {
		err = os.Rename(tmp, full)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// withExec は、読める人にだけ実行権を付けるか、すべて外します（POL-0159-EXEC-BIT）。
func withExec(mode os.FileMode, on bool) os.FileMode {
	if !on {
		return mode &^ 0o111
	}
	return mode | mode&0o444>>2
}

// RemoveIn は、同じ綴りのファイルを消します。
func (f OSFS) RemoveIn(root, p string) error {
	full, err := f.inside(root, p)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) || err == nil && spelling(full) != filepath.Base(full) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return domain.ErrInTheWay
	}
	return os.Remove(full)
}

// SetExec は、実行権を付け外しします。
func (f OSFS) SetExec(root, p string, on bool) error {
	full, err := f.inside(root, p)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(full)
	if err != nil {
		return err
	}
	return os.Chmod(full, withExec(fi.Mode().Perm(), on))
}

// RemoveEmptyDir は、空のフォルダーを消します。中に何かあれば、何もしません。
func (f OSFS) RemoveEmptyDir(root, p string) error {
	full, err := f.inside(root, p)
	if err != nil {
		return err
	}
	if ents, err := os.ReadDir(full); err != nil || len(ents) > 0 {
		return nil
	}
	return os.Remove(full)
}

// ValidName は、この PC の OS で使える名前かです。
func (OSFS) ValidName(p string) bool { return validOSPath(p) }

// realNearest は、p か、残っているいちばん近い親の、リンクを辿った先です。フォルダーのある・無いで、違うファイルシステムを見ないようにします（POL-0151）。
func realNearest(p string) string {
	for range 255 {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return real
		} else if !errors.Is(err, fs.ErrNotExist) {
			return p
		}
		if to, err := os.Readlink(p); err == nil { // 辿った先が無いリンク
			if !filepath.IsAbs(to) {
				to = filepath.Join(filepath.Dir(p), to)
			}
			p = to
			continue
		}
		if filepath.Dir(p) == p {
			break
		}
		p = filepath.Dir(p)
	}
	return nearest(p)
}

// nearest は、p か、残っているいちばん近い親です。
func nearest(p string) string {
	for {
		if _, err := os.Stat(p); err == nil || !errors.Is(err, fs.ErrNotExist) || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}

var windowsDevices = []string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"}

// validWindowsPath は、Windows で使える名前かです。
func validWindowsPath(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if strings.ContainsAny(s, `<>:"\|?*`) || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 }) || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
			return false
		}
		stem, _, _ := strings.Cut(strings.ToUpper(s), ".")
		stem = strings.TrimRight(stem, " ")
		if slices.Contains(windowsDevices, stem) {
			return false
		}
		if r := []rune(stem); len(r) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && strings.ContainsRune("123456789¹²³", r[3]) {
			return false
		}
	}
	return true
}
