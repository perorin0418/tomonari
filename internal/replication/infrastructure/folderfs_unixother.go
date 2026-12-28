//go:build !windows && !linux

package infrastructure

import (
	"io/fs"
	"time"
)

func changedAt(fs.FileInfo) time.Time { return time.Time{} }
