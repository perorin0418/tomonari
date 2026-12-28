//go:build !linux

package infrastructure

import "github.com/perorin0418/tomonari/internal/replication/domain"

// MountOf は、Linux 以外ではマウントを見分けません（INV-0150。Windows はフォルダーを作れなければ書けないとする）。
func (f OSFS) MountOf(string) (domain.MountRecord, bool, error) {
	return domain.MountRecord{}, false, nil
}
