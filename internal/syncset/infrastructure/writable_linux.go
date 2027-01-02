//go:build linux

package infrastructure

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// writable は、dir に新しいファイルを書けるかを、何も書かずに確かめます。
func writable(dir string) error {
	if err := unix.Access(dir, unix.W_OK); err != nil {
		return fmt.Errorf("%s に書けません：%w", dir, err)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return nil // 空き容量を調べられないときは、書けないとは決めない
	}
	if st.Blocks > 0 && st.Bavail == 0 || st.Files > 0 && st.Ffree == 0 {
		return fmt.Errorf("%s の空き容量がありません", dir)
	}
	return nil
}
