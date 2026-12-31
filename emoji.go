package main

// Emoji màu bằng GDI. GDI chỉ vẽ được một màu, nhưng font emoji của Windows xếp mỗi hình từ nhiều lớp một màu (bảng COLR, CPAL),
// nên vẽ lần lượt từng lớp là ra hình màu, khỏi phải nạp Direct2D (thêm khoảng 15 MB và 60 ms).

import (
	"encoding/binary"
	"math/bits"
	"unicode/utf16"
	"unsafe"
)

type layer struct {
	glyph uint16
	color uint32 // COLORREF, hoặc textColor
}

const textColor = 0xFF000000

type emojiKey struct {
	f *font
	s string
}

type emojiShape struct {
	glyphs []uint16
	adv    []int32
	w      int32
}

var (
	shapes  = map[emojiKey]emojiShape{}
	layers  = map[uint16][]layer{}
	palette []uint32
	colr    struct {
		base, bases, layers uint32 // số hình gốc, chỗ bắt đầu hai bảng
	}
	colrRead bool
)

func fontTable(dc uintptr, tag string, off, n uint32) []byte {
	b := make([]byte, n)
	t := uintptr(tag[0]) | uintptr(tag[1])<<8 | uintptr(tag[2])<<16 | uintptr(tag[3])<<24
	if uint32(gdi("GetFontData", dc, t, uintptr(off), uintptr(unsafe.Pointer(&b[0])), uintptr(n))) != n {
		return nil
	}
	return b
}

// shape đổi một cụm emoji sang các hình trong font; Uniscribe lo việc ghép ZWJ, màu da và cờ.
func (r *ruler) shape(f *font, t []uint16) emojiShape {
	key := emojiKey{f, string(utf16.Decode(t))}
	if s, ok := shapes[key]; ok {
		return s
	}
	gdi("SelectObject", r.dc, f.handle)
	n := len(t)
	var items [16]struct {
		pos int32
		a   uint32
	}
	var count int32
	var s emojiShape
	call(usp10, "ScriptItemize", uintptr(unsafe.Pointer(&t[0])), uintptr(n), 15, 0, 0, uintptr(unsafe.Pointer(&items)), uintptr(unsafe.Pointer(&count)))
	glyphs, clust, vis := make([]uint16, 2*n+16), make([]uint16, n), make([]uint16, 2*n+16)
	var cache uintptr
	var got int32
	a := items[0].a
	if call(usp10, "ScriptShape", r.dc, uintptr(unsafe.Pointer(&cache)), uintptr(unsafe.Pointer(&t[0])), uintptr(n), uintptr(len(glyphs)),
		uintptr(unsafe.Pointer(&a)), uintptr(unsafe.Pointer(&glyphs[0])), uintptr(unsafe.Pointer(&clust[0])), uintptr(unsafe.Pointer(&vis[0])), uintptr(unsafe.Pointer(&got))) == 0 && got > 0 {
		s.glyphs, s.adv = glyphs[:got:got], make([]int32, got)
		offs, abc := make([][2]int32, got), [3]int32{}
		call(usp10, "ScriptPlace", r.dc, uintptr(unsafe.Pointer(&cache)), uintptr(unsafe.Pointer(&glyphs[0])), uintptr(got), uintptr(unsafe.Pointer(&vis[0])),
			uintptr(unsafe.Pointer(&a)), uintptr(unsafe.Pointer(&s.adv[0])), uintptr(unsafe.Pointer(&offs[0])), uintptr(unsafe.Pointer(&abc)))
		for _, w := range s.adv {
			s.w += w
		}
	}
	call(usp10, "ScriptFreeCache", uintptr(unsafe.Pointer(&cache)))
	if s.w == 0 {
		s.glyphs, s.w = nil, f.h
	}
	shapes[key] = s
	return s
}

func (r *ruler) emojiWidth(f *font, t []uint16) int32 { return r.shape(f, t).w }

func readColr(dc uintptr) {
	colrRead = true
	h := fontTable(dc, "COLR", 0, 14)
	p := fontTable(dc, "CPAL", 0, 14)
	if h == nil || p == nil {
		return
	}
	be := binary.BigEndian
	n := uint32(be.Uint16(p[2:]))
	c := fontTable(dc, "CPAL", be.Uint32(p[8:])+4*uint32(be.Uint16(p[12:])), 4*n)
	if c == nil {
		return
	}
	for i := 0; i < len(c); i += 4 { // B, G, R, A
		palette = append(palette, uint32(c[i+2])|uint32(c[i+1])<<8|uint32(c[i])<<16)
	}
	colr.base, colr.bases, colr.layers = uint32(be.Uint16(h[2:])), be.Uint32(h[4:]), be.Uint32(h[8:])
}

// layersOf tìm các lớp của một hình bằng cách dò nhị phân thẳng trong font, không nạp cả bảng.
func layersOf(dc uintptr, g uint16) []layer {
	if l, ok := layers[g]; ok {
		return l
	}
	if !colrRead {
		readColr(dc)
	}
	var out []layer
	be := binary.BigEndian
	lo, hi := uint32(0), colr.base
	for range bits.Len32(colr.base) + 1 {
		if lo >= hi {
			break
		}
		mid := (lo + hi) / 2
		rec := fontTable(dc, "COLR", colr.bases+6*mid, 6)
		if rec == nil {
			break
		}
		if got := be.Uint16(rec); got < g {
			lo = mid + 1
		} else if got > g {
			hi = mid
		} else {
			first, n := uint32(be.Uint16(rec[2:])), uint32(be.Uint16(rec[4:]))
			if l := fontTable(dc, "COLR", colr.layers+4*first, max(4*n, 4)); l != nil {
				for i := uint32(0); i < n; i++ {
					c := uint32(textColor)
					if p := be.Uint16(l[4*i+2:]); int(p) < len(palette) {
						c = palette[p]
					}
					out = append(out, layer{be.Uint16(l[4*i:]), c})
				}
			}
			break
		}
	}
	if out == nil {
		out = []layer{{g, textColor}}
	}
	layers[g] = out
	return out
}

// drawEmoji vẽ một cụm emoji, dc đang chọn sẵn font của nó.
func (r *ruler) drawEmoji(dc uintptr, f *font, t []uint16, x, y int32, fg uint32) {
	s := r.shape(f, t)
	for i, g := range s.glyphs {
		for _, l := range layersOf(dc, g) {
			c := l.color
			if c == textColor {
				c = fg
			}
			gdi("SetTextColor", dc, uintptr(c))
			gdi("ExtTextOutW", dc, uintptr(x), uintptr(y), 0x10 /*GLYPH_INDEX*/, 0, uintptr(unsafe.Pointer(&l.glyph)), 1, 0)
		}
		x += s.adv[i]
	}
}
