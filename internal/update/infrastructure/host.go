// Package infrastructure は、自動アップデート（update）の外の部品（写しの口・GitHub・実行ファイル・PC の中の覚え・通知）です。
package infrastructure

import (
	"errors"
	"fmt"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	"github.com/perorin0418/tomonari/internal/update/application"
	"github.com/perorin0418/tomonari/internal/update/domain"
)

// EngineHost は、写しの公開の口（REL-0006）を、自動アップデートの Host としてつなぎます。
type EngineHost struct{ Engine *rapp.Engine }

// Joined は、この PC が同期に加わっているかです。
func (h EngineHost) Joined() bool { return h.Engine.Joined() }

// RequestHold は、入れ替え待ちの停止を頼みます。
func (h EngineHost) RequestHold(reason string) error { return h.Engine.RequestHold(reason) }

// RequestRelease は、停止を解くよう頼みます。
func (h EngineHost) RequestRelease(number uint64) error { return h.Engine.RequestRelease(number) }

// WriteMark は、印が base のままなら書きます。
func (h EngineHost) WriteMark(data []byte, base application.Mark) (application.Mark, bool, error) {
	ref, _ := base.Ref.(rapp.VersionMark)
	now, written, err := h.Engine.WriteMark(data, ref)
	if errors.Is(err, rapp.ErrOffline) {
		return base, false, fmt.Errorf("%w：%v", domain.ErrNoVault, err)
	}
	if err != nil {
		return base, false, err
	}
	return toMark(now), written, nil
}

func toMark(m rapp.VersionMark) application.Mark {
	return application.Mark{Known: m.Known, Present: m.Present, Data: m.Data, Ref: m}
}

// Connect は、写しの RequiredVersionChanged を Updater に届け、写しが停止して動き出すようにします。
func Connect(e *rapp.Engine, u *application.Updater) {
	e.HoldForUpdate = true
	e.OnMark = func(ev rapp.RequiredVersionChanged) {
		m := toMark(ev.Mark)
		m.ReadFailed = ev.ReadFailed
		u.OnMark(application.MarkEvent{Mark: m, Recheck: ev.Reason != rapp.MarkChanged, HoldNumber: ev.HoldNumber})
	}
}
