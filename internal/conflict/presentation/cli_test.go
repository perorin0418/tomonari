package presentation

import (
	"bytes"
	"errors"
	"testing"

	"github.com/perorin0418/tomonari/internal/conflict/application"
	"github.com/perorin0418/tomonari/internal/conflict/domain"
)

type host struct {
	c   domain.Conflict
	got domain.Resolution
	err error
}

func (h *host) Conflicts() ([]domain.Conflict, error) { return []domain.Conflict{h.c}, nil }
func (h *host) Resolve(r domain.Resolution) error     { h.got = r; return h.err }

// AC-0003-10-STALE-CHOICE（見た後に置き場所の中身が入れ替わっても、番号は見たときの版を指す）
func TestAC_0003_10_PickAsSeen(t *testing.T) {
	v := func(id string) domain.FileVersion { return domain.FileVersion{ID: id, Exists: true} }
	// 見たときは L1=A・L2=B・保管庫=A。その後 L1 が B になった。
	h := &host{c: domain.Conflict{ID: "a|config-file|x", Item: "a", Versions: []domain.FileVersion{v("B"), v("B"), v("A")}}}
	var out bytes.Buffer
	c := CLI{Service: &application.Service{Host: h, Store: &application.MemoryReviews{}}, Out: &out}
	err := c.Resolve("a", "A,B,A", "1", "", false)
	t.Logf("実際: 誤り=%v、選んだ版=%s", err, h.got.VersionID)
	if err != nil || h.got.VersionID != "A" {
		t.Fatal("見たものと違う版を選びました")
	}
}

// AC-0007-14-HOLD-REFUSE（停止で断ったときは、版が変わったかのように見せ直さない）
func TestAC_0007_14_ResolveRefusedOutput(t *testing.T) {
	h := &host{c: domain.Conflict{ID: "a|config-file|x", Item: "a", Versions: []domain.FileVersion{{ID: "A", Exists: true}}}, err: errors.New("新しい版への入れ替えを待っている")}
	var out bytes.Buffer
	c := CLI{Service: &application.Service{Host: h, Store: &application.MemoryReviews{}}, Out: &out}
	err := c.Resolve("a", "A", "1", "", false)
	t.Logf("実際: 誤り=%v、出力=%q", err, out.String())
	if err == nil || out.Len() != 0 {
		t.Fatal("断った理由だけを示していません")
	}
}
