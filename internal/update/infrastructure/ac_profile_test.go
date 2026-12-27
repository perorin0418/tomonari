package infrastructure_test

import (
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-38-PROFILE-RECOVER
func TestAC_0006_38_ProfileRecover(t *testing.T) {
	w := newWorld(t)
	p := w.joined("desk", "v1.0.0")
	p.Write(L1, "v1")
	denied := &rinfra.FakeProfile{Deny: func(key string) bool { return strings.HasPrefix(key, "u/") }}
	good := &rinfra.FakeProfile{}
	p.Settings.Profiles = map[string]*rinfra.FakeProfile{"": good, "bad": denied, "good": good}
	set := rinfra.TestSettings()
	_ = p.Settings.Save(set)
	boot := func() {
		p.boot()
		p.Vault = &rapp.VaultSetup{Engine: p.Engine, Opener: p.Settings}
		p.Engine.Reconnect = p.Vault.Connect
	}
	boot()
	w.run(30 * time.Second)
	sent := good.Used.Load()
	p.off = true
	p.Write(L1, "v2") // 常駐が止まっている間の変更：送り待ち
	set.Profile = "bad"
	_ = p.Settings.Save(set)
	boot()
	w.run(30 * time.Second)
	held, wrote := p.Engine.Gate().Held, denied.Used.Load()
	set.Profile = "good"
	err := w.w.Terminal(p.Device).Vault.Setup(set, pass, "")
	took, ok := w.until(time.Minute, func() bool { return !p.Engine.Gate().Held && p.Engine.QueueLength() == 0 && good.Used.Load() > sent })
	t.Logf("実際: 停止している=%v（書いた回数=%d）、設定の誤り=%v、停止を解いて送るまで=%s（%v）", held, wrote, err, took, ok)
	if !held || wrote != 0 || err != nil || !ok {
		t.Fatal("停止しないか、プロファイルを直しても再開しません")
	}
}
