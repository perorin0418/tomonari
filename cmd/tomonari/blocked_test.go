package main

import (
	"errors"
	"testing"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-37-PROFILE-LOST（起動の入口：プロファイルが見つからなくても常駐は動き続け、ほかの理由とコマンドは今までどおり断る）
func TestDaemonRunsWithoutProfile(t *testing.T) {
	w := rinfra.NewWorld()
	d := w.AddDevice("desk", "P1")
	d.Settings.Profiles = map[string]*rinfra.FakeProfile{}
	_ = d.Settings.Save(rinfra.TestSettings())
	d.Engine.Cipher, d.Engine.Vault, d.Engine.Notices = nil, nil, nil
	lost, other := d.Vault.Attach(), errors.New("鍵を読めません")
	leave, badLeave := runsWithout("leave", lost, false), runsWithout("leave", other, false)
	daemon, join, broken := runsWithout("daemon", lost, false), runsWithout("join", lost, false), runsWithout("daemon", other, false)
	t.Logf("実際: leave を動かす=%v（ほかの誤りなら=%v）", leave, badLeave)
	t.Logf("実際: 誤り=%v、常駐を動かす=%v、join を動かす=%v、ほかの誤りで常駐を動かす=%v", lost, daemon, join, broken)
	if !rapp.IsBlocked(lost) || !daemon || join || broken || !leave || badLeave {
		t.Fatal("常駐を動かすかの決め方が違います")
	}
}
