package infrastructure_test

import (
	"github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// restart は、PC の中に覚えた状態だけを引き継いで、常駐を動かし直します。
func restart(d *rinfra.Device) *application.Engine {
	old := d.Engine
	e := &application.Engine{
		Vault: old.Vault, Notices: old.Notices, Cipher: old.Cipher, FS: old.FS, Clock: old.Clock,
		Store: old.Store, Events: old.Events, Items: old.Items, EntryDir: old.EntryDir, Autostart: old.Autostart,
	}
	return e
}
