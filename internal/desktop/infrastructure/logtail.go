package infrastructure

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
)

// tailLimit は、ログの末尾として読む大きさの上限です。
const tailLimit = 4 << 20

// Tail は、path の末尾の lines 行までを返します。ファイルが無ければ空です。
func Tail(path string, lines int) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	from := max(fi.Size()-tailLimit, 0)
	b, err := io.ReadAll(io.NewSectionReader(f, from, fi.Size()-from))
	if err != nil {
		return "", err
	}
	if from > 0 { // 途中から読んだ最初の行は、欠けている
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	end := len(bytes.TrimSuffix(b, []byte("\n")))
	for i, n := end-1, 0; i >= 0; i-- {
		if b[i] == '\n' {
			if n++; n == lines {
				return string(b[i+1:]), nil
			}
		}
	}
	return string(b), nil
}
