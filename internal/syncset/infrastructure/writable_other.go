//go:build !linux

package infrastructure

// writable は、Linux の外では確かめません（書かずに読むのは、Linux の gui-serve だけ）。
func writable(string) error { return nil }
