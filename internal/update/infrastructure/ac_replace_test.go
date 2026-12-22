package infrastructure_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/update/domain"
)

// synced は、印が v で、版 v の PC A が同期している場を作ります。リリースにも v があります。
func synced(t *testing.T, v string) (*world, *pc) {
	w := newWorld(t)
	w.publish(v)
	w.setMark(v)
	a := w.joined("A", v).boot()
	w.run(5 * time.Second)
	if a.u.State() != domain.Running {
		t.Fatalf("準備：同期していません：%s %q", a.u.State(), a.status().Reason)
	}
	return w, a
}

// AC-0007-01-NEWER
func TestAC_0007_01_Newer(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0", "v1.2.0-rc.1", "v1.3.0")
	w.edit("v1.2.0-rc.1", func(r *domain.Release) { r.Prerelease = true })
	w.edit("v1.3.0", func(r *domain.Release) { r.Draft = true })
	w.run(30 * time.Minute)
	t.Logf("実際: 版=%s、起動し直した回数=%d、取ってきた=%v", a.version(), a.inst.Restarts, a.gh.Downloads)
	w.want(a.version() == "v1.1.0" && a.inst.Restarts == 1, "v1.1.0 で起動し直していません")
	w.want(slices.Equal(a.gh.Downloads, []string{"v1.1.0"}), "ほかの版を取ってきました")
}

// AC-0007-02-NOT-LATEST-API
func TestAC_0007_02_NotLatestAPI(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v2.0.0", "v1.9.1") // 一覧の先頭（いちばん新しいリリース）は v1.9.1
	w.run(30 * time.Minute)
	t.Logf("実際: 版=%s、取ってきた=%v", a.version(), a.gh.Downloads)
	w.want(a.version() == "v2.0.0", "v2.0.0 に入れ替わっていません")
}

// AC-0007-03-INTERVAL
func TestAC_0007_03_Interval(t *testing.T) {
	w := newWorld(t)
	w.publish("v1.0.0")
	w.setMark("v1.0.0")
	a := w.joined("A", "v1.0.0").boot()
	w.run(500 * time.Millisecond)
	counts := []int{a.gh.Lists}
	for _, d := range []time.Duration{29 * time.Minute, time.Minute, 30 * time.Minute} {
		w.run(d)
		counts = append(counts, a.gh.Lists)
	}
	t.Logf("実際: 見に行った回数（動き出し・29 分・30 分・60 分）=%v", counts)
	w.want(slices.Equal(counts, []int{1, 1, 2, 3}), "見に行く時刻が違います")
}

// AC-0007-04-DIGEST-OK
func TestAC_0007_04_DigestOK(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	w.run(30 * time.Minute)
	t.Logf("実際: 版=%s、.old=%q", a.version(), a.inst.old)
	w.want(a.version() == "v1.1.0" && string(a.inst.old) == string(bin("v1.0.0")), "置き換わっていないか、.old が残っていません")
}

func failsWith(t *testing.T, want error, arrange func(*world, *pc)) (*world, *pc) {
	t.Helper()
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0")
	arrange(w, a)
	w.run(30 * time.Minute)
	s := a.status()
	t.Logf("実際: 版=%s、置いてある実行ファイル=%q、状態=%s、理由=%q、通知=%v", a.version(), a.inst.exe, a.u.State(), s.Reason, a.notes.Bodies)
	w.want(string(a.inst.exe) == string(bin("v1.0.0")) && a.version() == "v1.0.0", "今の実行ファイルが置き換わりました")
	w.want(s.Reason == want.Error(), "理由が %q ではありません", want)
	w.want(a.notes.Count() == 1, "通知が 1 回ではありません")
	w.want(a.stopped(), "同期が止まっていません")
	return w, a
}

// AC-0007-05-DIGEST-MISMATCH
func TestAC_0007_05_DigestMismatch(t *testing.T) {
	_, a := failsWith(t, domain.ErrDigest, func(w *world, _ *pc) {
		b := bin("v1.1.0")
		b[0] ^= 1
		w.files["v1.1.0"] = b
	})
	if a.inst.staged != nil {
		t.Fatal("合わない実行ファイルを書きました")
	}
}

// AC-0007-06-DIGEST-MISSING
func TestAC_0007_06_DigestMissing(t *testing.T) {
	good := domain.DigestOf(bin("v1.1.0")).String()
	for name, d := range map[string]string{"無い": "", "md5": "md5:d41d8cd98f00b204e9800998ecf8427e", "接頭辞なし": good, "桁が違う": "sha256:" + good[:63]} {
		t.Run(name, func(t *testing.T) {
			failsWith(t, domain.ErrDigest, func(w *world, _ *pc) {
				w.edit("v1.1.0", func(r *domain.Release) { r.Assets[0].Digest = d })
			})
		})
	}
}

// AC-0007-07-TRIAL-FAIL（10 秒で打ち切ることは TestInstallerTrialTimeout で、本物のプロセスで確かめる）
func TestAC_0007_07_TrialFail(t *testing.T) {
	failsWith(t, domain.ErrTrial, func(_ *world, a *pc) { a.inst.TrialErr = errors.New("10 秒たっても版を答えません") })
}

// AC-0007-08-RESTART-FAIL
func TestAC_0007_08_RestartFail(t *testing.T) {
	_, a := failsWith(t, domain.ErrRestart, func(_ *world, a *pc) { a.inst.RestartErr = errors.New("自動起動の登録がありません") })
	t.Logf("実際: 戻した後の .old=%q", a.inst.old)
	if a.inst.old != nil {
		t.Fatal(".old が元の名前に戻っていません")
	}
}

// AC-0007-47-RENAME-FAIL
func TestAC_0007_47_RenameFail(t *testing.T) {
	failsWith(t, domain.ErrReplace, func(_ *world, a *pc) { a.inst.RenameErr = errors.New("名前を変えられません") })
}

// AC-0007-23-FAIL-HOLD
func TestAC_0007_23_FailHold(t *testing.T) {
	w, _ := failsWith(t, domain.ErrNoAsset, func(w *world, _ *pc) {
		w.edit("v1.1.0", func(r *domain.Release) { r.Assets[0].Name = "tomonari_windows_amd64.exe" })
	})
	t.Logf("実際: 印=%s", w.mark())
	w.want(w.mark() == "v1.0.0", "印が変わりました")
}

// AC-0007-24-FAIL-RETRY
func TestAC_0007_24_FailRetry(t *testing.T) {
	w, a := failsWith(t, domain.ErrNoAsset, func(w *world, _ *pc) {
		w.edit("v1.1.0", func(r *domain.Release) { r.Assets = nil })
	})
	lists := a.gh.Lists
	w.edit("v1.1.0", func(r *domain.Release) { r.Assets = release("v1.1.0").Assets })
	for i := 1; i <= 2; i++ {
		w.run(10*time.Minute - 10*time.Second)
		t.Logf("実際: %d 分後 版=%s、一覧を取り直した回数=%d、通知=%d", i*10, a.version(), a.gh.Lists-lists, a.notes.Count())
		w.want(a.version() == "v1.0.0" && a.gh.Lists == lists && a.notes.Count() == 1, "やり直しで一覧を取り直したか、入れ替えたか、通知しました")
	}
	w.run(10*time.Minute + 10*time.Second)
	t.Logf("実際: 30 分後 版=%s、通知=%d", a.version(), a.notes.Count())
	w.want(a.version() == "v1.1.0" && a.syncs(), "30 分の見回りで入れ替わって同期を再開していません")
}

// AC-0007-25-FAIL-NOTICE-ONCE
func TestAC_0007_25_FailNoticeOnce(t *testing.T) {
	w, a := failsWith(t, domain.ErrTrial, func(_ *world, a *pc) { a.inst.TrialErr = errors.New("動かない") })
	downloads := len(a.gh.Downloads)
	a.boot()
	w.run(40 * time.Minute)
	first, tried := a.notes.Count(), len(a.gh.Downloads)
	w.want(tried > downloads && a.status().Reason == domain.ErrTrial.Error(), "起動し直した後に、入れ替えをやり直していません")
	w.publish("v1.2.0")
	w.run(40 * time.Minute)
	t.Logf("実際: 起動し直して失敗した後の通知=%d、v1.2.0 に失敗した後の通知=%v", first, a.notes.Bodies)
	w.want(first == 1 && a.notes.Count() == 2, "通知の回数が違います")
}

// AC-0007-26-FAIL-DOWNLOAD
func TestAC_0007_26_FailDownload(t *testing.T) {
	w, a := failsWith(t, domain.ErrFetch, func(_ *world, a *pc) { a.gh.Cut = true })
	n := len(a.gh.Downloads)
	w.run(9*time.Minute + 30*time.Second)
	before := len(a.gh.Downloads)
	a.gh.Cut = false
	w.run(time.Minute)
	t.Logf("実際: 失敗のとき=%d 回、10 分たつ前=%d 回、10 分後の版=%s", n, before, a.version())
	w.want(before == n && a.version() == "v1.1.0", "10 分後にやり直していません")
}

func withdrawn(t *testing.T) (*world, *pc) {
	t.Helper()
	w, a := synced(t, "v1.0.0")
	w.publish("v1.1.0", "v1.2.0")
	a.inst.TrialErr = errors.New("動かない")
	w.run(30 * time.Minute)
	w.want(a.status().Reason == domain.ErrTrial.Error(), "準備：失敗していません")
	a.inst.TrialErr = nil
	w.edit("v1.2.0", func(r *domain.Release) { r.Draft = true })
	w.files["v1.2.0"] = nil // 下書きに戻したので、もう取ってこられない
	w.run(30 * time.Minute)
	return w, a
}

// AC-0007-27-WITHDRAWN
func TestAC_0007_27_Withdrawn(t *testing.T) {
	w, a := withdrawn(t)
	t.Logf("実際: 版=%s、取ってきた=%v、理由=%q", a.version(), a.gh.Downloads, a.status().Reason)
	w.want(a.version() == "v1.0.0" && !slices.Contains(a.gh.Downloads, "v1.1.0"), "v1.1.0 に入れ替えました")
	w.want(a.status().Reason == "失敗した版が取り下げられた" && a.stopped(), "止めたまま理由を示していません")
}

// AC-0007-28-WITHDRAWN-FIXED
func TestAC_0007_28_WithdrawnFixed(t *testing.T) {
	w, a := withdrawn(t)
	w.publish("v1.2.1")
	w.run(30 * time.Minute)
	t.Logf("実際: 版=%s、印=%s", a.version(), w.mark())
	w.want(a.version() == "v1.2.1" && a.syncs(), "v1.2.1 に入れ替えて同期を再開していません")
}

// AC-0007-29-WITHDRAWN-RESTART
func TestAC_0007_29_WithdrawnRestart(t *testing.T) {
	w, a := withdrawn(t)
	a.boot()
	w.want(a.stopped(), "起動し直したら同期を始めました")
	w.run(time.Hour)
	t.Logf("実際: 印=%s、1 時間後の状態=%s、理由=%q", w.mark(), a.u.State(), a.status().Reason)
	w.want(a.status().Reason == "失敗した版が取り下げられた" && a.stopped(), "理由を示し続けていません")
}

// AC-0007-44-RATE-LIMIT
func TestAC_0007_44_RateLimit(t *testing.T) {
	w, a := synced(t, "v1.0.0")
	a.gh.Limited = true
	lists := a.gh.Lists
	w.run(30 * time.Minute)
	n := a.gh.Lists - lists
	w.want(a.syncs(), "上限で断られて同期が止まりました")
	w.run(20 * time.Minute)
	mid := a.gh.Lists - lists
	w.run(10 * time.Minute)
	t.Logf("実際: 見に行った回数（断られたとき・その 20 分後・30 分後）=%d・%d・%d、通知=%d", n, mid, a.gh.Lists-lists, a.notes.Count())
	w.want(n == 1 && mid == 1 && a.gh.Lists-lists == 2 && a.notes.Count() == 0, "次の見回りまで待っていないか、通知しました")
}
