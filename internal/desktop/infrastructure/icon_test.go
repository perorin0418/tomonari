package infrastructure_test

import (
	"encoding/binary"
	"testing"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
	"github.com/perorin0418/tomonari/internal/desktop/infrastructure"
)

// アイコンは、色を見分けられなくても区別できるように、いちばん小さい大きさでも形が違うことを確かめる（REQ-0010-02）。
func TestIconsDifferByShape(t *testing.T) {
	const size = 16
	gray := map[domain.TrayIcon][]int{}
	for _, i := range domain.Icons() {
		img := infrastructure.Draw(i, size)
		for p := 0; p < size*size; p++ {
			c := img.NRGBAAt(p%size, p/size)
			switch { // 0＝透明、1＝地の色、2＝白い印
			case c.A < 0x80:
				gray[i] = append(gray[i], 0)
			case c.R > 0xC0 && c.G > 0xC0 && c.B > 0xC0:
				gray[i] = append(gray[i], 2)
			default:
				gray[i] = append(gray[i], 1)
			}
		}
	}
	for n, a := range domain.Icons() {
		for _, b := range domain.Icons()[n+1:] {
			diff := 0
			for p := range gray[a] {
				if gray[a][p] != gray[b][p] {
					diff++
				}
			}
			t.Logf("実際: %s と %s の違う点=%d/256", a, b, diff)
			if diff < 24 {
				t.Errorf("%s と %s の形が似すぎています", a, b)
			}
		}
	}
}

func TestICOLayout(t *testing.T) {
	b := infrastructure.ICO(domain.IconOK)
	n := int(binary.LittleEndian.Uint16(b[4:]))
	end := 6 + 16*n
	for i := 0; i < n; i++ {
		e := b[6+16*i:]
		size, length, at := int(e[0]), int(binary.LittleEndian.Uint32(e[8:])), int(binary.LittleEndian.Uint32(e[12:]))
		if at != end || length != len(infrastructure.IconImage(domain.IconOK, size)) {
			t.Fatalf("%d 枚目の場所か長さが違います", i)
		}
		end += length
	}
	if end != len(b) {
		t.Fatalf("長さ %d が、見出しの %d と合いません", len(b), end)
	}
}
