package infrastructure

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// mountContaining は、mountinfo の中身から、フォルダー dir を含むマウントを求めます。マウント先のパスが、dir の先頭に
// 区切りの単位で一致するもののうち、いちばん長いものです。同じマウント先が重なっていれば、後に載っている行を使います。
// \040 などの書き換えは戻して比べます（spec/detail/model-replication.md）。
func mountContaining(info, dir string) (domain.MountRecord, bool) {
	var best domain.MountRecord
	found := false
	for _, line := range strings.Split(info, "\n") {
		fields := strings.Fields(line)
		sep := -1
		for i, f := range fields {
			if f == "-" {
				sep = i
				break
			}
		}
		if len(fields) < 5 || sep < 0 || sep+1 >= len(fields) {
			continue
		}
		point := unescapeMount(fields[4])
		if !under(dir, point) {
			continue
		}
		if !found || len(point) >= len(best.Point) {
			best, found = domain.MountRecord{Point: point, Type: fields[sep+1]}, true
		}
	}
	return best, found
}

// under は、dir が point の下（同じを含む）かを、区切りの単位で返します。
func under(dir, point string) bool {
	if point == "/" || dir == point {
		return true
	}
	return strings.HasPrefix(dir, strings.TrimSuffix(point, "/")+"/")
}

// unescapeMount は、mountinfo の \ と 3 桁の 8 進数の書き換えを戻します。
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// mountOfPath は、置き場所 p の設定ファイルのフォルダー（無ければ、いちばん近くにある上のフォルダー）を、シンボリックリンクを
// たどった実体のパスに直してから、mountinfo の中身（info が読む）と比べてマウントを求めます（INV-0150）。
func mountOfPath(p string, info func() ([]byte, error)) (domain.MountRecord, bool, error) {
	d := filepath.Dir(filepath.Clean(p))
	for {
		fi, err := os.Stat(d)
		if err == nil && fi.IsDir() {
			break
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.MountRecord{}, false, err // 読めない（権限・入出力の誤りなど）
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	real, err := filepath.EvalSymlinks(d) // リンクの先のマウントで比べる
	if err != nil {
		return domain.MountRecord{}, false, err
	}
	b, err := info()
	if err != nil {
		return domain.MountRecord{}, false, err
	}
	m, ok := mountContaining(string(b), filepath.ToSlash(real))
	if !ok {
		return domain.MountRecord{}, false, errors.New("置き場所を含むマウントが見つかりません")
	}
	return m, true, nil
}
