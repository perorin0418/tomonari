package application

import (
	"testing"

	"github.com/perorin0418/tomonari/internal/replication/domain"
)

// oneMark は、最初の分の印だけがある保管庫です。並べている間に、ほかの PC が印を取り直すことがあります。
type oneMark struct {
	domain.Vault
	version, retaken string
	deleted          int
}

func (v *oneMark) Get(string) (domain.VaultObject, error) {
	if v.version == "" {
		return domain.VaultObject{}, domain.ErrNotFound
	}
	return domain.VaultObject{Version: v.version}, nil
}

func (v *oneMark) List(string) ([]string, error) {
	if v.retaken != "" {
		v.version = v.retaken
	}
	return nil, nil
}

func (v *oneMark) DeleteIf(string, string) error { return v.Delete("") }
func (v *oneMark) Delete(string) error           { v.deleted++; v.version = ""; return nil }

// POL-0105：最初の分の印は、始めに見たときから変わっていれば消さない。
func TestPurgeKeepsRetakenMark(t *testing.T) {
	same, other, none := &oneMark{version: "v1"}, &oneMark{version: "v1", retaken: "v2"}, &oneMark{}
	for _, v := range []*oneMark{same, other, none} {
		if left, err := purgeSome(v, []string{"m/x/"}, "i/x"); left || err != nil {
			t.Fatal(left, err)
		}
	}
	t.Logf("実際: 消した数：同じ印=%d、取り直された印=%d（残った版=%q）、印なし=%d", same.deleted, other.deleted, other.version, none.deleted)
	if same.deleted != 1 || other.deleted != 0 || other.version != "v2" || none.deleted != 0 {
		t.Fatal("印の消し方が違います")
	}
}
