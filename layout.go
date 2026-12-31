package main

// Dàn chữ bằng GDI. GDI cho biết bề rộng cộng dồn của cả đoạn trong một lời gọi, nên ngắt dòng chỉ là phép cộng.

import (
	"unsafe"
)

// seg là một mẩu chữ cùng kiểu trên một dòng, toạ độ tính từ góc trên trái của khối.
type seg struct {
	x, y, w  int32 // y là đỉnh ô chữ
	top, h   int32 // dòng chứa nó
	from, to int32
	link     int32
	font     *font
	st       style
}

type layout struct {
	width int32 // dàn cho bề rộng này; 0 là chưa dàn, h khi đó chỉ là ước lượng
	h     int32 // chiều cao, gồm cả khoảng cách phía trên
	gap   int32
	segs  []seg
	cols  []int32 // bảng: mép trái từng cột rồi mép phải bảng
	rows  []int32 // bảng: mép dưới từng hàng
	iw    int32   // ảnh: cỡ hiển thị
	ih    int32
}

type fontKey struct {
	px           int32
	weight       int32
	italic, mono bool
	emoji        bool
}

type font struct {
	handle    uintptr
	h, ascent int32
}

// ruler giữ DC đo chữ, các font đã tạo và tỉ lệ hiện tại.
type ruler struct {
	dc    uintptr
	scale float64 // điểm ảnh trên một dp, gồm cả DPI và mức phóng
	fonts map[fontKey]*font
	gen   int    // tăng mỗi lần xoá hết font
	face  string // font chữ đều nét
	adv   []int32
	fnt   []*font
	dx    []int32
}

func newRuler() *ruler {
	return &ruler{dc: gdi("CreateCompatibleDC", 0), scale: 1, fonts: map[fontKey]*font{}}
}

func (r *ruler) px(dp float64) int32 { return int32(dp*r.scale + 0.5) }

func (r *ruler) setScale(s float64) {
	r.scale = s
	r.gen++
	gdi("SelectObject", r.dc, gdi("GetStockObject", 13 /*SYSTEM_FONT*/))
	for _, f := range r.fonts {
		gdi("DeleteObject", f.handle)
	}
	clear(r.fonts)
}

func (r *ruler) font(k fontKey) *font {
	f := r.fonts[k]
	if f != nil {
		return f
	}
	face, quality := "Segoe UI", uintptr(5) /*CLEARTYPE*/
	if k.mono {
		if r.face == "" {
			r.face = "Cascadia Mono"
			if !r.installed(r.face) {
				r.face = "Consolas"
			}
		}
		face = r.face
	} else if k.emoji {
		face, quality = "Segoe UI Emoji", 4 /*ANTIALIASED: nhiều lớp màu chồng nhau mà viền có màu thì lem*/
	}
	it := uintptr(0)
	if k.italic {
		it = 1
	}
	f = &font{handle: gdi("CreateFontW", uintptr(-k.px), 0, 0, 0, uintptr(k.weight), it, 0, 0, 1, 0, 0, quality, 0, uintptr(wstr(face)))}
	gdi("SelectObject", r.dc, f.handle)
	var tm [15]int32 // TEXTMETRICW
	gdi("GetTextMetricsW", r.dc, uintptr(unsafe.Pointer(&tm)))
	f.h, f.ascent = tm[0], tm[1]
	r.fonts[k] = f
	return f
}

// installed cho biết máy có font này không: không có thì GDI lặng lẽ thay bằng font khác.
func (r *ruler) installed(face string) bool {
	h := gdi("CreateFontW", 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, uintptr(wstr(face)))
	old := gdi("SelectObject", r.dc, h)
	var got [32]uint16
	n := gdi("GetTextFaceW", r.dc, 32, uintptr(unsafe.Pointer(&got)))
	gdi("SelectObject", r.dc, old)
	gdi("DeleteObject", h)
	want := []rune(face)
	if int(n) != len(want)+1 {
		return false
	}
	for i, c := range want {
		if rune(got[i]) != c {
			return false
		}
	}
	return true
}

var headingSize = [...]float64{0, 28, 23, 19, 17, 16, 16}

const (
	bodySize = 16.0
	codeSize = 14.0
)

// spanFont chọn font cho một span của khối.
func (r *ruler) spanFont(k *block, st style) *font {
	size, w := bodySize, int32(400)
	if k.kind == heading {
		size = headingSize[k.level]
	}
	if st&strong != 0 && k.kind != heading { // tiêu đề phân cấp bằng cỡ và màu, không cần đậm
		w = 600
	}
	if st&mono != 0 {
		size *= codeSize / bodySize
	}
	return r.font(fontKey{r.px(size), w, st&italic != 0 && st&emoji == 0, st&mono != 0 && st&emoji == 0, st&emoji != 0})
}

// measure ghi vào r.adv vị trí mép phải cộng dồn của từng ký tự trong [from, to), và font của nó vào r.fnt.
func (r *ruler) measure(k *block, from, to int32) {
	r.adv, r.fnt = r.adv[:0], r.fnt[:0]
	at, base := int32(0), int32(0)
	for _, s := range k.spans {
		a, b := max(at, from), min(s.end, to)
		at = s.end
		if a >= b {
			if at >= to {
				break
			}
			continue
		}
		f := r.spanFont(k, s.st)
		if s.st&emoji != 0 {
			w := r.emojiWidth(f, k.text[a:b])
			for range b - a {
				r.adv, r.fnt = append(r.adv, base+w), append(r.fnt, f)
			}
			base += w
			continue
		}
		gdi("SelectObject", r.dc, f.handle)
		for a < b {
			e := min(b, a+4000)
			if e < b && low(k.text[e]) {
				e--
			}
			n := int(e - a)
			if cap(r.dx) < n {
				r.dx = make([]int32, n+n/2)
			}
			dx := r.dx[:n]
			var size [2]int32
			if gdi("GetTextExtentExPointW", r.dc, uintptr(unsafe.Pointer(&k.text[a])), uintptr(n), 0, 0, uintptr(unsafe.Pointer(&dx[0])), uintptr(unsafe.Pointer(&size))) == 0 {
				clear(dx)
			}
			for _, d := range dx {
				r.adv, r.fnt = append(r.adv, base+d), append(r.fnt, f)
			}
			base += dx[n-1]
			a = e
		}
	}
}

func low(c uint16) bool { return c&0xFC00 == 0xDC00 }

// joins: ký tự dính vào ký tự đứng trước, không được ngắt hay đặt con trỏ ở giữa.
func joins(c uint16) bool {
	return low(c) || c >= 0x300 && c <= 0x36F || c == 0x200D || c >= 0xFE00 && c <= 0xFE0F || c == 0x20E3
}

func wide(c uint16) bool {
	return c >= 0x2E80 && c <= 0x9FFF || c >= 0xAC00 && c <= 0xD7AF || c >= 0xFF00 && c <= 0xFF60
}

// flow dàn chữ [from, to) của khối vào cột rộng width có góc trên trái ở (x, y), trả chiều cao đã dùng.
func (r *ruler) flow(l *layout, k *block, from, to, x, y, width int32, align uint8, leading float64) int32 {
	base := r.spanFont(k, 0)
	if k.kind == code {
		base = r.spanFont(k, mono)
	}
	lineH := int32(float64(base.h)*leading + 0.5)
	if from >= to {
		return lineH
	}
	r.measure(k, from, to)
	adv, t := r.adv, k.text[from:to]
	n := int32(len(t))
	pos := func(i int32) int32 { // mép trái của ký tự i
		if i == 0 {
			return 0
		}
		return adv[i-1]
	}
	top := y
	si := 0
	for start := int32(0); start < n; {
		end, next, brk := n, n, int32(-1)
		for i := start; i < n; i++ {
			c := t[i]
			if c == '\n' {
				end, next = i, i+1
				break
			}
			if i > start && (t[i-1] == ' ' && c != ' ' || t[i-1] == '-' && c != '-' && c != ' ' || wide(c) || wide(t[i-1])) && !joins(c) {
				brk = i
			}
			if c != ' ' && adv[i]-pos(start) > width && i > start {
				if brk <= start { // một từ dài hơn cả dòng: ngắt giữa từ
					for brk = i; brk > start && (joins(t[brk]) || pos(brk) == adv[brk]); brk-- {
					}
					if brk <= start {
						continue
					}
				}
				end, next = brk, brk
				break
			}
		}
		for end > start && t[end-1] == ' ' && k.kind != code {
			end--
		}
		lx := x
		if d := width - (pos(end) - pos(start)); d > 0 && end > start && align > 0 {
			lx += d / int32(3-align)
		}
		ascent := base.ascent
		first := len(l.segs)
		for i := start; i < end; {
			for k.spans[si].end <= from+i {
				si++
			}
			s := &k.spans[si]
			e := min(end, s.end-from)
			f := r.fnt[i]
			ascent = max(ascent, f.ascent)
			l.segs = append(l.segs, seg{x: lx + pos(i) - pos(start), w: pos(e) - pos(i), top: top, h: lineH, from: from + i, to: from + e, link: s.link, font: f, st: s.st})
			i = e
		}
		for i := first; i < len(l.segs); i++ {
			g := &l.segs[i]
			g.y = top + (lineH-base.h)/2 + base.ascent - g.font.ascent
		}
		top += lineH
		start = next
	}
	if t[n-1] == '\n' && k.kind == code {
		top += lineH
	}
	return top - y
}

// gap là khoảng cách phía trên khối i, tính bằng dp.
func (d *doc) gap(i int) float64 {
	k := &d.blocks[i]
	if i == 0 {
		return 32 // lề trên của trang
	}
	p := &d.blocks[i-1]
	switch {
	case k.kind == heading && p.kind == heading:
		return 14
	case k.kind == heading && k.level <= 2:
		return 34
	case k.kind == heading:
		return 26
	case p.kind == heading:
		return 10
	case k.tight && p.tight:
		return 4
	case k.kind == para && p.kind == para && (k.marker != "" || k.x > 0) && p.x > 0:
		return 8
	case k.kind == rule || p.kind == rule:
		return 22
	}
	return 13
}

const (
	proseLeading = 1.22 // nhân với chiều cao ô chữ của font, vốn đã rộng hơn cỡ chữ khoảng một phần ba
	codeLeading  = 1.0  // khít để khung vẽ bằng ký tự liền nét
	codePad      = 14
	cellPadX     = 12
	cellPadY     = 7
)

// estimate đoán chiều cao khối chưa dàn, để thanh cuộn có số mà dùng.
func (r *ruler) estimate(d *doc, i int, width int32) int32 {
	k := &d.blocks[i]
	gap := r.px(d.gap(i))
	switch k.kind {
	case rule:
		return gap + 1
	case picture:
		return gap + r.px(200)
	case code, table:
		n := int32(1)
		for _, c := range k.text {
			if c == '\n' {
				n++
			}
		}
		if k.kind == code {
			return gap + n*r.px(17) + 2*r.px(codePad)
		}
		return gap + n*r.px(40)
	}
	size := bodySize
	if k.kind == heading {
		size = headingSize[k.level]
	}
	perLine := max(1, float64(width-r.px(float64(k.x)))/(size*0.5*r.scale))
	return gap + int32(float64(len(k.text))/perLine+1)*r.px(size*1.62)
}

// lay dàn khối i cho cột rộng width.
func (r *ruler) lay(d *doc, i int, width int32) {
	k := &d.blocks[i]
	x := r.px(float64(k.x))
	gap := r.px(d.gap(i))
	l := layout{width: width, gap: gap, segs: k.lay.segs[:0]}
	w := max(width-x, r.px(80))
	n := int32(len(k.text))
	switch k.kind {
	case rule:
		l.h = gap + 1
	case code:
		p := r.px(codePad)
		l.h = gap + 2*p + r.flow(&l, k, 0, n, x+p, gap+p, w-2*p, 0, codeLeading)
	case table:
		r.layTable(&l, k, x, gap, w)
	case picture:
		iw, ih := pictureSize(k.img)
		if iw == 0 { // không đọc được: hiện chữ thay thế
			l.h = gap + r.flow(&l, k, 0, n, x, gap, w, 0, proseLeading)
			break
		}
		s := min(r.scale, float64(w)/float64(iw))
		l.iw, l.ih = max(1, int32(float64(iw)*s)), max(1, int32(float64(ih)*s))
		l.h = gap + l.ih
	default:
		l.h = gap + r.flow(&l, k, 0, n, x, gap, w, 0, proseLeading)
	}
	k.lay = l
}

func (r *ruler) layTable(l *layout, k *block, x, y, width int32) {
	cols := len(k.align)
	padX, padY := r.px(cellPadX), r.px(cellPadY)
	least, want := make([]int32, cols), make([]int32, cols)
	at := int32(0)
	for i, e := range k.ends {
		r.measure(k, at, e)
		c := i % cols
		if n := len(r.adv); n > 0 {
			want[c] = max(want[c], r.adv[n-1])
			from := int32(0)
			for j := range n {
				if k.text[int(at)+j] == ' ' || j == n-1 {
					least[c] = max(least[c], r.adv[j]-from)
					from = r.adv[j]
				}
			}
		}
		at = e + 1
	}
	room := width - int32(cols)*2*padX
	w := fit(least, want, max(room, int32(cols)*r.px(16)))
	l.cols = append(l.cols, x)
	for _, v := range w {
		l.cols = append(l.cols, l.cols[len(l.cols)-1]+v+2*padX)
	}
	at = 0
	for i := 0; i < len(k.ends); i += cols {
		h := int32(0)
		for c := range cols {
			e := k.ends[i+c]
			h = max(h, r.flow(l, k, at, e, l.cols[c]+padX, y+padY, w[c], k.align[c], proseLeading))
			at = e + 1
		}
		y += h + 2*padY
		l.rows = append(l.rows, y)
	}
	l.h = y
}

// fit chia room cho các cột: đủ chỗ thì cột nào cũng được bề rộng nó muốn, thiếu thì cột nhiều chữ nhường trước, nhưng không cột
// nào hẹp hơn từ dài nhất của nó trừ khi hết cách.
func fit(least, want []int32, room int32) []int32 {
	var sl, sw int32
	for i := range want {
		want[i] = max(want[i], 1)
		least[i] = max(least[i], 1)
		sl, sw = sl+least[i], sw+want[i]
	}
	if sw <= room {
		return want
	}
	out := make([]int32, len(want))
	for i := range out {
		if sl >= room {
			out[i] = max(1, int32(int64(least[i])*int64(room)/int64(sl)))
		} else {
			out[i] = least[i] + int32(int64(want[i]-least[i])*int64(room-sl)/int64(sw-sl))
		}
	}
	return out
}
