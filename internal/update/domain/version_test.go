package domain_test

import (
	"errors"
	"testing"

	"github.com/perorin0418/tomonari/internal/update/domain"
)

func TestVersionOrder(t *testing.T) {
	// semver 2.0.0 の優先順位の例に、開発用の版と桁の多い数を足したもの（古い順）。
	order := []string{"dev", "v1.0.0-alpha", "v1.0.0-alpha.1", "v1.0.0-alpha.beta", "v1.0.0-beta", "v1.0.0-beta.2", "v1.0.0-beta.11", "v1.0.0-rc.1", "v1.0.0", "v1.0.1", "v1.9.0", "v1.10.0", "v2.0.0", "v99999999999999999999.0.0"}
	for i, a := range order {
		for j, b := range order {
			got := domain.ParseVersion(a).Compare(domain.ParseVersion(b))
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Errorf("%s と %s：%d（正しくは %d）", a, b, got, want)
			}
		}
	}
	if domain.ParseVersion("1.2.3+build.5").Compare(domain.ParseVersion("v1.2.3")) != 0 {
		t.Error("ビルドの付記で順が変わりました")
	}
	for _, s := range []string{"", "dev", "v1.2", "v1.2.3.4", "v01.2.3", "v1.2.3-", "v1.2.3-01", "v1.2.x", "abc1234"} {
		if !domain.ParseVersion(s).IsDev() {
			t.Errorf("%q を semver として読みました", s)
		}
	}
}

func TestParseRequiredVersion(t *testing.T) {
	for raw, want := range map[string]error{
		`{"format":1,"version":"v1.2.3"}`:      nil,
		`{"format":2,"version":{"min":"v1"}}`:  domain.ErrUnknownMarkFormat,
		`{"format":1,"version":7}`:             domain.ErrCorruptMark,
		`{"format":1,"version":"dev"}`:         domain.ErrCorruptMark,
		`{"format":1,"version":"v1.2.3-rc.1"}`: domain.ErrCorruptMark,
		`{"version":"v1.2.3"}`:                 domain.ErrCorruptMark,
		`[]`:                                   domain.ErrCorruptMark,
		``:                                     domain.ErrCorruptMark,
		`{"format":-1,"version":"v1.2.3"}`:     domain.ErrCorruptMark,
		`{"format":1,"version":"v1.2.3"} とその後`: domain.ErrCorruptMark,
	} {
		if _, err := domain.ParseRequiredVersion([]byte(raw)); !errors.Is(err, want) {
			t.Errorf("%s：%v（正しくは %v）", raw, err, want)
		}
	}
}

func TestRolloutTransitions(t *testing.T) {
	r := domain.NewRollout()
	if r.Replace() == nil || r.Reconfirm() == nil {
		t.Error("confirming から置き換え・確かめ直しに移れました")
	}
	_ = r.StartHeld(domain.CauseOlder)
	if r.StartRunning() == nil || r.Reconfirm() == nil || r.StartDisabled() == nil {
		t.Error("held から、起動し直さずに同期を始められました")
	}
	if !r.StopsSync() || r.Replace() != nil || !r.StopsSync() || r.ExitForRestart() != nil {
		t.Error("held からの置き換えが進みません")
	}
}

// REQ-0007-10・INV-0508・INV-0509（前に知らない形の印を読んで止まった版の、ほかの様子との優先順）
func TestJudgeSawUnknownFormat(t *testing.T) {
	v := domain.ParseVersion
	mark := func(s string) *domain.RequiredVersion { return &domain.RequiredVersion{Version: v(s)} }
	base := domain.Situation{Version: v("v1.1.0"), MarkKnown: true, SawUnknownFormat: true, Qualification: domain.Qualified}
	for name, c := range map[string]struct {
		edit func(*domain.Situation)
		want domain.Verdict
	}{
		"印と同じ":       {func(s *domain.Situation) { s.Required = mark("v1.1.0") }, domain.VerdictUnknownFormat},
		"印より新しい":     {func(s *domain.Situation) { s.Required = mark("v1.0.0") }, domain.VerdictUnknownFormat},
		"印が壊れている":    {func(s *domain.Situation) { s.MarkErr = domain.ErrCorruptMark }, domain.VerdictUnknownFormat},
		"印より古い":      {func(s *domain.Situation) { s.Required = mark("v1.2.0") }, domain.VerdictOlder},
		"印を読めていない":   {func(s *domain.Situation) { s.MarkKnown = false }, domain.VerdictNoMark},
		"入れ替えに失敗した版": {func(s *domain.Situation) { s.Failed = &domain.FailedVersion{Version: v("v1.2.0")} }, domain.VerdictFailed},
	} {
		s := base
		c.edit(&s)
		got := s.Judge()
		t.Logf("実際: %s → %s", name, got)
		if got != c.want {
			t.Errorf("%s：%s ではなく %s になりました", name, c.want, got)
		}
	}
}
