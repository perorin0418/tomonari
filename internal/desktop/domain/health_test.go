package domain_test

import (
	"strings"
	"testing"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
)

// AC-0010-07-PRIORITY
func TestAC_0010_07_Priority(t *testing.T) {
	// 決まった順（POL-0301）。ここに書き写した順と、作りの順を照らす。
	order := []struct {
		icon domain.TrayIcon
		set  func(*domain.SyncHealth)
		text string
	}{
		{"removed", func(h *domain.SyncHealth) { h.Removed = true }, "ほかの PC から外されました"},
		{"pending-choice", func(h *domain.SyncHealth) { h.PendingChoice = true }, "選ぶのを待っている"},
		{"offline", func(h *domain.SyncHealth) { h.Offline, h.OfflineText = true, "ネットの理由" }, "つながっていません：ネットの理由"},
		{"update-held", func(h *domain.SyncHealth) { h.UpdateHeld, h.HeldReason = true, "停止の理由" }, "同期を止めています：停止の理由"},
		{"leave-pending", func(h *domain.SyncHealth) { h.LeavePending = true }, "やめたことを、まだ保管庫に書けていません"},
		{"bad-entry", func(h *domain.SyncHealth) { h.BadEntry = true }, "形の誤り"},
		{"not-joined", func(h *domain.SyncHealth) { h.NotJoined = true }, "同期に加わっていません"},
		{"ok", func(h *domain.SyncHealth) { h.Running = true }, "います"},
	}
	count := map[domain.TrayIcon]int{}
	for bits := 0; bits < 256; bits++ {
		var h domain.SyncHealth
		want := domain.TrayIcon("ok")
		for i := len(order) - 1; i >= 0; i-- {
			if bits&(1<<i) != 0 {
				order[i].set(&h)
				want = order[i].icon
			}
		}
		menu := strings.Join(h.Lines(), "\n")
		count[h.Icon()]++
		if h.Icon() != want {
			t.Fatalf("組 %08b のアイコンが %s です（正しくは %s）", bits, h.Icon(), want)
		}
		for i, o := range order {
			if on := bits&(1<<i) != 0; o.icon != "ok" && on != strings.Contains(menu, o.text) {
				t.Fatalf("組 %08b のメニューに %q が出る=%v：%q", bits, o.text, !on, menu)
			}
		}
		running := strings.Contains(menu, "同期しています") || strings.Contains(menu, "常駐は動いています")
		if running != h.Running {
			t.Fatalf("組 %08b のメニューの動いている印が違います：%q", bits, menu)
		}
		if (bits == 0) != (menu == "始めています") {
			t.Fatalf("組 %08b の文が違います：%q", bits, menu)
		}
	}
	t.Logf("実際: 256 通りのアイコンの数=%v、印が無い組=%s %q", count, domain.SyncHealth{}.Icon(), domain.SyncHealth{}.Lines())
}

func TestPassphraseHidden(t *testing.T) {
	p := domain.Passphrase("himitsu")
	b, _ := p.MarshalText()
	if strings.Contains(p.String()+p.GoString()+string(b), "himitsu") {
		t.Fatal("合言葉が文字になります")
	}
}
