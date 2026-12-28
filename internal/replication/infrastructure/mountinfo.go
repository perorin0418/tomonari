package infrastructure

import (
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
