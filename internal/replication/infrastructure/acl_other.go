//go:build !windows

package infrastructure

import "os"

// restrictToOwner は、ファイルの権限を 0600（その利用者だけが読み書きできる）にします（AC-0005-07）。
func restrictToOwner(path string) error { return os.Chmod(path, 0o600) }
