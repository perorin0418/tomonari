package infrastructure

import (
	"path"
	"strings"

	"github.com/perorin0418/tomonari/internal/syncset/domain"
)

// FileOps は、記載のフォルダーを読み書きする最小の口です（試験では、写しと同じファイルの場を渡す）。
type FileOps interface {
	List(dir string) ([]string, error)
	Read(p string) ([]byte, error)
	Write(p string, b []byte) error
	Rewrite(p string, b []byte) error // 更新時刻を変えずに書く
}

// DirStore は、FileOps の上の、項目の記載のフォルダーです。
type DirStore struct {
	FS  FileOps
	Dir string
}

// List は記載のファイルを読みます。
func (d DirStore) List() (map[string][]byte, error) {
	names, err := d.FS.List(d.Dir)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for _, n := range names {
		if strings.Contains(n, "~") {
			continue
		}
		b, err := d.FS.Read(path.Join(d.Dir, n))
		if err != nil {
			out[n] = nil // 読めない記載は、その記載だけを誤りとして扱う
			continue
		}
		if b == nil {
			b = []byte{}
		}
		out[n] = b
	}
	return out, nil
}

// Write は記載のファイルを書きます。
func (d DirStore) Write(fileName string, data []byte) error {
	return d.FS.Write(path.Join(d.Dir, fileName), data)
}

// Rewrite は、更新時刻を変えずに記載のファイルを書き直します。
func (d DirStore) Rewrite(fileName string, data []byte) error {
	return d.FS.Rewrite(path.Join(d.Dir, fileName), data)
}

// MemoryLocations は、試験のための置き場所の組です。
type MemoryLocations struct{ d *domain.DeviceLocations }

// Load は置き場所の組を返します。
func (m *MemoryLocations) Load() (*domain.DeviceLocations, error) {
	out := domain.NewDeviceLocations()
	if m.d != nil {
		for n, locs := range m.d.All() {
			for _, l := range locs {
				out.Restore(n, l)
			}
		}
	}
	return out, nil
}

// Save は置き場所の組を覚えます。
func (m *MemoryLocations) Save(d *domain.DeviceLocations) error { m.d = d; return nil }

// MemoryNotified は、試験のための通知の覚えです。
type MemoryNotified struct{ m map[string]string }

// Notified は覚えを返します。
func (n *MemoryNotified) Notified() (map[string]string, error) {
	out := map[string]string{}
	for k, v := range n.m {
		out[k] = v
	}
	return out, nil
}

// SetNotified は覚えを書きます。
func (n *MemoryNotified) SetNotified(m map[string]string) error { n.m = m; return nil }
