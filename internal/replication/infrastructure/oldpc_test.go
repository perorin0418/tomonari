package infrastructure_test

import (
	"testing"
	"time"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// skipPartB は、消す操作（FEAT-0011）を使う受入基準の試験を飛ばします。CHG-0001 のパート B で、消す操作を使う形に書き直します
// （置き場所でファイルを消しても、もう消したとはみなさないため）。
func skipPartB(t *testing.T) {
	t.Helper()
	t.Skip("消す操作（FEAT-0011）を使う受入基準：CHG-0001 のパート B で、消す操作を使う形に書き直す")
}

// oldTombstone は、前の tomonari の版（v0.2.0 以前）の PC が置く形の消した印（と消す前の版）を、保管庫に直接置きます。
func oldTombstone(t *testing.T, w *rinfra.World, d *rinfra.Device, name string, at, deletedAt time.Time, before, maker string, backupAt time.Time) {
	t.Helper()
	if err := w.PutOldTombstone(d, name, at, deletedAt, before, maker, backupAt); err != nil {
		t.Fatal(err)
	}
}
