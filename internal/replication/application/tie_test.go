package application

import (
	"testing"
	"time"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// AC-0008-03-SAME-SECOND（補助：同じ秒の版どうしは、作った PC の名前、置き場所の順に文字の並びで後の方を選ぶ。INV-0101）
func TestAC_0008_03_SameSecondTieBreak(t *testing.T) {
	at := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	v := func(maker, hash string) *domain.Version {
		return &domain.Version{Exists: true, Hash: hash, At: at, Maker: maker}
	}
	for i := 0; i < 20; i++ { // map の並びに左右されないこと
		rf := &domain.ReplicaFile{Places: map[string]*domain.Place{
			"/a/1": {Base: v("desk", "x")}, "/a/2": {Base: v("laptop", "y")}, "/a/3": {Base: v("desk", "z")},
		}}
		if floor, _ := floorOf(rf); floor.Hash != "y" {
			t.Fatalf("実際: そろった版=%q（PC の名前の後の方 laptop の y を選んでいません）", floor.Hash)
		}
		rf.Places["/a/2"].Base = v("desk", "y")
		if floor, _ := floorOf(rf); floor.Hash != "z" {
			t.Fatalf("実際: そろった版=%q（同じ PC なら置き場所の後の方 /a/3 の z を選んでいません）", floor.Hash)
		}
	}
	c := func(maker, loc string) domain.Candidate {
		return domain.Candidate{Version: domain.Version{Exists: true, At: at, Maker: maker}, Loc: loc}
	}
	t.Logf("実際: laptop>desk=%v、/b>/a=%v、新しい秒が勝つ=%v", laterChange(c("laptop", "/a"), c("desk", "/b")), laterChange(c("desk", "/b"), c("desk", "/a")),
		laterChange(domain.Candidate{Version: domain.Version{At: at.Add(time.Second)}}, c("zzz", "/z")))
	if !laterChange(c("laptop", "/a"), c("desk", "/b")) || !laterChange(c("desk", "/b"), c("desk", "/a")) || laterChange(c("desk", "/a"), c("desk", "/b")) {
		t.Fatal("同じ秒の書き換えの選び方が INV-0101 と違います")
	}
}
