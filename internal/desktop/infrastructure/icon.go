// Package infrastructure は、デスクトップの操作（desktop）の外とのつなぎ目です。
// Windows のタスクトレイ・画面の窓・端末の窓を扱います。アイコンの絵は、ここで描きます。
package infrastructure

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"math"

	"github.com/perorin0418/tomonari/internal/desktop/domain"
)

// iconSizes は、アイコンのファイルに入れる大きさです（拡大率 100%・125%・150%・200%・300%）。
var iconSizes = []int{16, 20, 24, 32, 48}

// sample は、1 点を縦横いくつに分けて塗るかです（縁をなめらかにする）。
const sample = 8

type shape func(x, y float64) bool // 0〜1 の座標で、塗るところか

func box(x0, y0, x1, y1 float64) shape {
	return func(x, y float64) bool { return x >= x0 && x <= x1 && y >= y0 && y <= y1 }
}

func disc(cx, cy, r float64) shape {
	return func(x, y float64) bool { return math.Hypot(x-cx, y-cy) <= r }
}

func ring(cx, cy, r, w float64) shape {
	return func(x, y float64) bool { return math.Abs(math.Hypot(x-cx, y-cy)-r) <= w/2 }
}

// stroke は、両端の丸い線です。
func stroke(w float64, pts ...[2]float64) shape {
	return func(x, y float64) bool {
		for i := 1; i < len(pts); i++ {
			a, b := pts[i-1], pts[i]
			dx, dy := b[0]-a[0], b[1]-a[1]
			t := math.Max(0, math.Min(1, ((x-a[0])*dx+(y-a[1])*dy)/(dx*dx+dy*dy)))
			if math.Hypot(x-a[0]-t*dx, y-a[1]-t*dy) <= w/2 {
				return true
			}
		}
		return false
	}
}

func triangle(a, b, c [2]float64) shape {
	side := func(p, q [2]float64, x, y float64) float64 { return (q[0]-p[0])*(y-p[1]) - (q[1]-p[1])*(x-p[0]) }
	return func(x, y float64) bool {
		s, t, u := side(a, b, x, y), side(b, c, x, y), side(c, a, x, y)
		return s >= 0 && t >= 0 && u >= 0 || s <= 0 && t <= 0 && u <= 0
	}
}

func all(shapes ...shape) shape {
	return func(x, y float64) bool {
		for _, s := range shapes {
			if s(x, y) {
				return true
			}
		}
		return false
	}
}

func rounded(x, y float64) bool {
	const lo, hi, r = 0.02, 0.98, 0.24
	if x < lo || x > hi || y < lo || y > hi {
		return false
	}
	cx, cy := math.Max(lo+r, math.Min(hi-r, x)), math.Max(lo+r, math.Min(hi-r, y))
	return math.Hypot(x-cx, y-cy) <= r
}

type design struct {
	base, mark shape
	fill       color.NRGBA
}

// designOf は、アイコンの絵です。色の見分けが付きにくい人にも分かるように、外の形か印の形を、種類ごとに変えます（REQ-0010-02）。
func designOf(icon domain.TrayIcon) design {
	const w = 0.13
	switch icon {
	case domain.IconRemoved: // 赤い丸に ×
		return design{disc(0.5, 0.5, 0.48), stroke(w, [2]float64{0.32, 0.32}, [2]float64{0.68, 0.68}).or(stroke(w, [2]float64{0.68, 0.32}, [2]float64{0.32, 0.68})), color.NRGBA{0xC6, 0x28, 0x28, 0xFF}}
	case domain.IconPendingChoice: // 橙の四角に、右と左へ分かれる矢印
		return design{rounded, all(stroke(w, [2]float64{0.5, 0.82}, [2]float64{0.5, 0.56}, [2]float64{0.26, 0.3}), stroke(w, [2]float64{0.5, 0.56}, [2]float64{0.74, 0.3}),
			triangle([2]float64{0.13, 0.17}, [2]float64{0.42, 0.2}, [2]float64{0.17, 0.46}), triangle([2]float64{0.87, 0.17}, [2]float64{0.58, 0.2}, [2]float64{0.83, 0.46})), color.NRGBA{0xD8, 0x5A, 0x00, 0xFF}}
	case domain.IconOffline: // 灰色の輪に斜めの線
		return design{all(ring(0.5, 0.5, 0.4, 0.15), stroke(0.15, [2]float64{0.23, 0.77}, [2]float64{0.77, 0.23})), none, color.NRGBA{0x75, 0x7B, 0x82, 0xFF}}
	case domain.IconUpdateHeld: // 青い四角に、一時停止の 2 本の棒
		return design{rounded, all(box(0.28, 0.25, 0.43, 0.75), box(0.57, 0.25, 0.72, 0.75)), color.NRGBA{0x1E, 0x62, 0xC9, 0xFF}}
	case domain.IconLeavePending: // 紫の丸に 3 つの点
		return design{disc(0.5, 0.5, 0.48), all(disc(0.25, 0.5, 0.085), disc(0.5, 0.5, 0.085), disc(0.75, 0.5, 0.085)), color.NRGBA{0x7B, 0x3F, 0xB5, 0xFF}}
	case domain.IconBadEntry: // 黄色の三角に !
		return design{triangle([2]float64{0.5, 0.02}, [2]float64{0.99, 0.95}, [2]float64{0.01, 0.95}), all(box(0.44, 0.36, 0.56, 0.68), box(0.44, 0.75, 0.56, 0.87)), color.NRGBA{0xB9, 0x82, 0x00, 0xFF}}
	case domain.IconNotJoined: // 灰色の輪に +
		return design{all(ring(0.5, 0.5, 0.42, 0.11), stroke(w, [2]float64{0.5, 0.3}, [2]float64{0.5, 0.7}), stroke(w, [2]float64{0.3, 0.5}, [2]float64{0.7, 0.5})), none, color.NRGBA{0x75, 0x7B, 0x82, 0xFF}}
	}
	// 緑の四角に、行き来する 2 本の矢印
	return design{rounded, all(stroke(w, [2]float64{0.22, 0.36}, [2]float64{0.62, 0.36}), triangle([2]float64{0.58, 0.17}, [2]float64{0.58, 0.55}, [2]float64{0.85, 0.36}),
		stroke(w, [2]float64{0.78, 0.68}, [2]float64{0.38, 0.68}), triangle([2]float64{0.42, 0.49}, [2]float64{0.42, 0.87}, [2]float64{0.15, 0.68})), color.NRGBA{0x0B, 0x7A, 0x5B, 0xFF}}
}

func none(_, _ float64) bool { return false }

func (s shape) or(o shape) shape { return all(s, o) }

// Draw は、アイコンの絵を size×size で描きます。
func Draw(icon domain.TrayIcon, size int) *image.NRGBA {
	d := designOf(icon)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			base, mark := 0, 0
			for i := 0; i < sample*sample; i++ {
				x := (float64(px) + (float64(i%sample)+0.5)/sample) / float64(size)
				y := (float64(py) + (float64(i/sample)+0.5)/sample) / float64(size)
				if d.mark(x, y) {
					mark++
				} else if d.base(x, y) {
					base++
				}
			}
			if n := base + mark; n > 0 {
				mix := func(c uint8) uint8 { return uint8((int(c)*base + 0xFF*mark) / n) }
				img.SetNRGBA(px, py, color.NRGBA{mix(d.fill.R), mix(d.fill.G), mix(d.fill.B), uint8(n * 0xFF / (sample * sample))})
			}
		}
	}
	return img
}

// IconImage は、アイコンのファイルの中の 1 枚（見出しの付いた 32 ビットの絵と、抜き型）です。
func IconImage(icon domain.TrayIcon, size int) []byte {
	img := Draw(icon, size)
	var b bytes.Buffer
	mask := (size + 31) / 32 * 4
	for _, v := range []any{uint32(40), int32(size), int32(size * 2), uint16(1), uint16(32), uint32(0), uint32(size*size*4 + mask*size), int32(0), int32(0), uint32(0), uint32(0)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			c := img.NRGBAAt(x, y)
			b.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	b.Write(make([]byte, mask*size)) // 抜き型は使わない（透け具合は絵の側にある）
	return b.Bytes()
}

// ICO は、アイコンのファイルの中身です。
func ICO(icon domain.TrayIcon) []byte {
	var head, body bytes.Buffer
	_ = binary.Write(&head, binary.LittleEndian, []uint16{0, 1, uint16(len(iconSizes))})
	for _, size := range iconSizes {
		data := IconImage(icon, size)
		head.Write([]byte{byte(size), byte(size), 0, 0})
		_ = binary.Write(&head, binary.LittleEndian, []uint16{1, 32})
		_ = binary.Write(&head, binary.LittleEndian, []uint32{uint32(len(data)), uint32(6 + 16*len(iconSizes) + body.Len())})
		body.Write(data)
	}
	return append(head.Bytes(), body.Bytes()...)
}
