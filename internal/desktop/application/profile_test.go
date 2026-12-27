package application_test

import (
	"strings"
	"testing"

	rinfra "github.com/perorin0418/tomonari/internal/replication/infrastructure"
)

// AC-0006-34-PROFILE-BOTH-ENTRIES
func TestAC_0006_34_BothEntries(t *testing.T) {
	w := world()
	w.AddDevice("desk", pass)
	args := map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "profile": "work", "passphrase": pass}
	byTerm, byScreen := withTray(t, w, w.NewBlankDevice("term")), withTray(t, w, w.NewBlankDevice("screen"))
	if _, err := byTerm.terminal("", "setup", "--bucket", "tomonari-test", "--region", "ap-northeast-1", "--profile", "work"); err != nil {
		t.Fatal(err)
	}
	byScreen.do("setup", args)
	for _, p := range []*trayPC{byTerm, byScreen} {
		shown := p.do("status", nil).(map[string]any)["profile"]
		out, err := p.terminal("", "status")
		t.Logf("実際: %s：残った名前=%q、画面の状態=%v、端末の状態=%q（%v）", p.Name, p.Settings.Saved.Profile, shown, out, err)
		check(t, p.Settings.Saved.Profile == "work" && shown == "work" && strings.Contains(out, "AWS のプロファイル: work"), "%s に名前が残らないか、状態に出ません", p.Name)
	}
}

// AC-0006-39-PROFILE-KEEP（画面）
func TestAC_0006_39_Screen(t *testing.T) {
	w := world()
	d := w.AddDevice("desk", pass)
	set := rinfra.TestSettings()
	set.Profile = "work"
	_ = d.Settings.Save(set)
	p := withTray(t, w, d)
	p.do("setup", map[string]any{"bucket": "tomonari-test", "region": "ap-northeast-1", "profile": "", "passphrase": pass})
	t.Logf("実際: 欄を空にした後の名前=%q", p.Settings.Saved.Profile)
	check(t, p.Settings.Set && p.Settings.Saved.Profile == "", "欄を空にしても、指定が取り消されません")
}
