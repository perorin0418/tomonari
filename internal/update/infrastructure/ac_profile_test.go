package infrastructure_test

import (
	"strings"
	"testing"
	"time"

	rapp "github.com/perorin0418/tomonari/internal/replication/application"
	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// onProfile は、p の保管庫の設定を name にし、常駐を動かし直します（自動アップデートともつなぐ）。
func (p *pc) onProfile(name string) {
	set := rinfra.TestSettings()
	set.Profile = name
	_ = p.Settings.Save(set)
	p.boot()
	p.Vault = &rapp.VaultSetup{Engine: p.Engine, Opener: p.Settings}
	p.Engine.Reconnect = p.Vault.Connect
	if err := p.Vault.Attach(); err != nil {
		p.w.t.Fatal(err)
	}
}

// useProfile は、別の端末から、プロファイル名だけを変えます。
func (p *pc) useProfile(name string) error {
	set := rinfra.TestSettings()
	set.Profile = name
	return p.w.w.Terminal(p.Device).Vault.Setup(set, pass, "")
}

// AC-0006-38-PROFILE-RECOVER
func TestAC_0006_38_ProfileRecover(t *testing.T) {
	for _, mark := range []string{"v1.0.0", "v1.1.0"} { // 停止している間に、印が進んだときは解かない
		w := newWorld(t)
		w.setMark("v1.0.0")
		p := w.joined("desk", "v1.0.0")
		p.Write(L1, "v1")
		p.Settings.Profiles = map[string]*rinfra.FakeProfile{"good": {}, "bad": {Deny: func(key string) bool { return strings.HasPrefix(key, "u/") }}}
		p.onProfile("good")
		w.run(30 * time.Second)
		p.Offline()
		p.Write(L1, "v2")
		w.run(10 * time.Second)
		p.Online()
		p.onProfile("bad")
		w.run(20 * time.Second)
		held, queue, before, reason := p.Engine.Gate().Held, p.Engine.QueueLength(), w.configWrites(), p.status().Reason
		w.setMark(mark)
		err := p.useProfile("good")
		took, freed := w.until(10*time.Second, func() bool { return !p.Engine.Gate().Held && p.Engine.QueueLength() == 0 })
		sent := w.configWrites() - before
		t.Logf("実際: 停止している=%v「%s」、送り待ち=%d、設定の誤り=%v、保管庫の印=%s → 停止を解いた=%v（%s）、送った版=%d", held, reason, queue, err, mark, freed, took, sent)
		if same := mark == "v1.0.0"; !held || queue != 1 || err != nil || freed != same || (sent > 0) != same {
			t.Fatal("停止しないか、印と比べずに解いたか、直しても再開しません")
		}
	}
}

// AC-0006-44-LOCAL-COPY-CONTINUES（自動アップデートとつないだ常駐：保管庫を読めない別のアカウントでも、同じ PC の中は写す）
func TestAC_0006_44_LocalCopyWithUpdate(t *testing.T) {
	w := newWorld(t)
	w.setMark("v1.0.0")
	p := w.joined("desk", "v1.0.0")
	p.Write(L1, "v1")
	def := &rinfra.FakeProfile{OtherAccount: true, Deny: func(string) bool { return true }}
	p.Settings.Profiles = map[string]*rinfra.FakeProfile{"work": {}, "": def}
	p.onProfile("work")
	w.run(30 * time.Second)
	p.onProfile("")
	w.run(30 * time.Second)
	held, lines := p.Engine.Gate().Held, p.Engine.Health().OfflineText
	p.Write(L1, "v2")
	took, ok := w.until(5*time.Second, func() bool { return p.Has(L2, "v2") })
	t.Logf("実際: 停止している=%v、様子=%q、L2 に写るまで=%s（%v）、別のアカウントで書いた回数=%d、作ろうとした回数=%d", held, lines, took, ok, def.Used.Load(), def.Made.Load())
	if held || !ok || !strings.Contains(lines, "別の AWS アカウント") || def.Used.Load() != 0 || def.Made.Load() != 0 {
		t.Fatal("同じ PC の中の写しが止まったか、別のアカウントで書きました")
	}
}

// AC-0006-43-ACCOUNT-UNKNOWN（自動アップデートとつないだ常駐：全体の突き合わせの後も、確かめられるまでトピックを作らない）
func TestAC_0006_43_NoTopicUntilKnown(t *testing.T) {
	w := newWorld(t)
	w.setMark("v1.0.0")
	p := w.joined("desk", "v1.0.0")
	p.Write(L1, "v1")
	def := &rinfra.FakeProfile{NoIdentity: true}
	p.Settings.Profiles = map[string]*rinfra.FakeProfile{"": def}
	p.onProfile("")
	w.run(90 * time.Second)
	made, offline := def.Made.Load(), p.Engine.Health().Offline
	ok := p.syncs()
	def.NoIdentity = false
	w.run(25 * time.Hour) // 次の全体の突き合わせ（24 時間ごと）
	later := def.Made.Load() > 0
	t.Logf("実際: つながっていない=%v、確かめられない間に作ろうとした回数=%d、変更が送られた=%v、確かめられた後に足した=%v", offline, made, ok, later)
	if made != 0 || offline || !ok || !later {
		t.Fatal("確かめる前に作ったか、同期が止まりました")
	}
}

// AC-0006-41・AC-0006-44（別のアカウントの常駐は、ネットが後からつながっても、途中で切れても、保管庫に触れずに同じ PC の中だけを写す）
func TestOtherAccountAcrossOutage(t *testing.T) {
	for _, lateNet := range []bool{true, false} {
		w := newWorld(t)
		w.setMark("v1.0.0")
		p := w.joined("desk", "v1.0.0")
		p.Write(L1, "v1")
		def := &rinfra.FakeProfile{OtherAccount: true}
		p.Settings.Profiles = map[string]*rinfra.FakeProfile{"work": {}, "": def}
		p.onProfile("work")
		w.run(30 * time.Second)
		if lateNet {
			p.Offline()
		}
		p.onProfile("")
		w.run(10 * time.Second)
		if !lateNet {
			p.Offline()
			w.run(10 * time.Second)
		}
		p.Online()
		held := 0
		for range 180 {
			w.run(500 * time.Millisecond)
			if p.Engine.Gate().Held {
				held++
			}
		}
		text := p.Engine.Health().OfflineText
		p.Write(L1, "v2")
		_, ok := w.until(5*time.Second, func() bool { return p.Has(L2, "v2") })
		t.Logf("実際: ネットが後からつながる=%v → 様子=%q、停止していた見回り=%d、書いた回数=%d、作ろうとした回数=%d、L2 に写った=%v", lateNet, text, held, def.Used.Load(), def.Made.Load(), ok)
		if !strings.Contains(text, "別の AWS アカウント") || held != 0 || def.Used.Load() != 0 || def.Made.Load() != 0 || !ok {
			t.Fatal("別のアカウントの認証情報で同期したか、同じ PC の中の写しが止まりました")
		}
	}
}
