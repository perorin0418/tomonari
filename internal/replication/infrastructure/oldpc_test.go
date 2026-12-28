package infrastructure_test

import (
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// oldTombstone は、前の tomonari の版（v0.2.0 以前）の PC が置く形の消した印（と消す前の版）を、保管庫に直接置きます。
func oldTombstone(t *testing.T, w *rinfra.World, d *rinfra.Device, name string, at, deletedAt time.Time, before, maker string, backupAt time.Time) {
	t.Helper()
	if err := w.PutOldTombstone(d, name, at, deletedAt, before, maker, backupAt); err != nil {
		t.Fatal(err)
	}
}
