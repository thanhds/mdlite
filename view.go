package main

// Cửa sổ đọc. Vị trí cuộn được neo vào một khối (top) cộng số điểm ảnh đã cuộn qua khối đó (off), nên khối ở xa dàn sau, dàn lại
// hay đổi chiều cao cũng không làm chữ đang đọc nhảy chỗ.

import (
	"cmp"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type colors struct{ bg, fg, bright, dim, link, panel, line, sel, hit, hitNow uint32 }

func rgb(v uint32) uint32 { return v>>16 | v&0xFF00 | v&0xFF<<16 }

var (
	darkColors = colors{rgb(0x15181C), rgb(0xCFD3DA), rgb(0xF2F4F7), rgb(0x858D99), rgb(0x7DB7FF), rgb(0x1F242A), rgb(0x343B44),
		rgb(0x2B4C73), rgb(0x54481C), rgb(0x8A6A12)}
	lightColors = colors{rgb(0xFFFFFF), rgb(0x2A2F36), rgb(0x0B0E12), rgb(0x68707C), rgb(0x0B62C4), rgb(0xF3F5F7), rgb(0xD9DEE4),
		rgb(0xBBD7FB), rgb(0xFFF0B0), rgb(0xFFCF4D)}
)

type pos struct {
	b int   // khối
	o int32 // vị trí trong chữ của khối
}

func comparePos(a, b pos) int { return cmp.Or(cmp.Compare(a.b, b.b), cmp.Compare(a.o, b.o)) }

type hit struct {
	b        int
	from, to int32
}

type stamp struct {
	mod  time.Time
	size int64
}

type view struct {
	hwnd, edit, editBrush uintptr
	r                     *ruler
	c                     colors
	*tab
	tabs     []*tab
	tabHover int // -1 là không trỏ vào tab nào
	lastID   uintptr

	w, h, x0, colW int32 // h không tính thanh tab
	strip          int32 // chiều cao thanh tab, 0 khi chỉ có một file
	side           int32 // bề rộng mục lục, 0 khi không hiện
	sideHover      int   // -1 là không trỏ vào mục nào
	tocOffByUser   bool  // người dùng đã tắt mục lục
	dpi, zoom      float64
	wheel          float64

	dragging bool
	pressed  int32 // link lúc nhấn chuột
	hover    int32

	barHidden   bool
	typist      uint32 // số luồng gõ, 0 là chưa có
	scrollTheme string
	tracking    bool // đã xin báo khi chuột rời cửa sổ
	wantFind    bool // người dùng đã bấm tìm nhưng ô chưa tạo xong
	choosing    bool // đang mở hộp chọn file
	chosen      chan string

	query []uint16
	hits  []hit
	now   int

	decoded chan pixels
	heavy   bool // vừa dùng nhiều bộ nhớ tạm, cần trả lại
}

const (
	timerIdle, timerWatch, timerSettle, timerDrag, timerOutline = 1, 2, 3, 4, 5
	bottomPad                                                   = 56
	columnMax                                                   = 820
	className                                                   = "mdlite"
	wmFindKey, wmFindReady, wmChosen, wmPicture, wmBoxReady     = wmApp, wmApp + 1, wmApp + 2, wmApp + 3, wmApp + 4
	wmMakeBox                                                   = wmApp + 10 // gửi cho luồng gõ, không cho cửa sổ
)

// ---- tài liệu ----

const maxFile = 64 << 20

func load(path string) (d doc, s stamp, err error) {
	d, s, _, err = loadRaw(path)
	return
}

func loadRaw(path string) (d doc, s stamp, raw []byte, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return
	}
	s = stamp{st.ModTime(), st.Size()}
	if st.IsDir() || st.Size() > maxFile {
		return d, s, nil, windows.ERROR_FILE_TOO_LARGE
	}
	if raw, err = os.ReadFile(path); err != nil {
		return
	}
	return parse(raw, filepath.Dir(path)), s, raw, nil
}

func message(s string) doc {
	b := builder{}
	b.links = []string{""}
	b.add(block{})
	b.write(s, dim, 0)
	return b.doc
}

// show đưa kết quả của load vào tab đang hiện. Đọc lại mà lỗi thì giữ nguyên bản cũ.
func (v *view) show(d doc, s stamp, err error) {
	same := v.doc.blocks != nil
	if err != nil {
		if same {
			return
		}
		d = message("Không mở được " + v.path + ": " + err.Error())
	}
	v.failed = err != nil
	old, top, off := v.doc.blocks, v.top, v.off
	v.doc, v.read, v.seen, v.hint = d, s, s, v.path == ""
	v.setOutline(d.outline())
	v.heavy = v.heavy || s.size > 256<<10
	v.a, v.b, v.hover, v.pressed, v.dragging = pos{}, pos{}, 0, 0, false
	clear(sizes)
	v.dropPics()
	v.top, v.off = 0, 0
	if same {
		v.top = follow(old, d.blocks, top)
	}
	v.rescale()
	if same {
		v.scrollBy(off)
	}
	v.setTitle()
	if v.query != nil {
		v.search(v.query, false)
	}
}

// follow tìm trong bản mới khối đang ở đầu màn hình: phần trước hoặc phần sau chỗ sửa thì giống hệt bản cũ.
func follow(old, new []block, top int) int {
	eq := func(a, b *block) bool { return a.kind == b.kind && slices.Equal(a.text, b.text) }
	n := min(len(old), len(new))
	i := 0
	for i < n && i < top && eq(&old[i], &new[i]) {
		i++
	}
	if i < top {
		j := len(old) - 1
		for d := len(new) - len(old); j >= top && j+d >= 0 && eq(&old[j], &new[j+d]); j-- {
		}
		if j < top {
			return top + len(new) - len(old)
		}
	}
	return max(0, min(top, len(new)-1))
}

func (v *view) setTitle() {
	t := marked(v.label(), v.dirty)
	if v.tabHover >= 0 && v.tabHover < len(v.tabs) {
		t = v.tabs[v.tabHover].path // trỏ vào tab nào thì hiện đường dẫn của nó
	} else if v.hover > 0 {
		t += "   " + v.doc.links[v.hover]
	}
	user("SetWindowTextW", v.hwnd, uintptr(wstr(t)))
}

func (v *view) reload() {
	s, err := fileStamp(v.path)
	if err != nil || v.dirty { // đang sửa dở thì để tới lúc lưu mới hỏi
		return
	}
	if s != v.read && s == v.seen { // đứng yên qua hai lần nhìn thì mới đọc, để không đọc phải file đang ghi dở
		v.refresh()
	}
	v.seen = s
}

// refresh đọc lại file của tab đang hiện, cả trang đọc lẫn ô soạn.
func (v *view) refresh() {
	d, s, raw, err := loadRaw(v.path)
	if err != nil {
		v.read = s
		return
	}
	line := int32(0)
	if v.editing {
		line = v.boxTop()
	}
	if v.box != 0 && !v.editing || v.box != 0 && v.fill(v.r, raw) != nil { // bản mới không sửa được nữa thì về trang đọc
		v.closeBox()
		user("SetFocus", v.hwnd)
	}
	v.show(d, s, nil)
	if v.editing {
		v.boxShow(line)
	}
}

// ---- dàn trang và cuộn ----

// rescale dàn lại từ đầu sau khi đổi tài liệu, DPI hay mức phóng.
func (v *view) rescale() {
	s := v.dpi / 96 * v.zoom
	if s != v.r.scale {
		clear(shapes)
		v.r.setScale(s)
	}
	v.fonts = v.r.gen
	v.measureWindow()
	for i := range v.doc.blocks {
		k := &v.doc.blocks[i]
		k.lay.width = 0
		if i != v.top || k.lay.h == 0 { // giữ chiều cao cũ của khối đang đọc dở để ensure quy đổi off cho đúng
			k.lay.h = v.r.estimate(&v.doc, i, v.colW)
		}
	}
	v.placeFind()
	v.scrollBy(0)
}

func (v *view) measureWindow() {
	v.showMode()
	v.w, v.h = clientSize(v.hwnd)
	if v.strip = 0; len(v.tabs) > 1 {
		v.strip = v.r.ui(v, stripHeight)
	}
	v.h -= v.strip
	v.side = v.sideFor()
	pad, room := v.r.px(28), v.w-v.side
	v.colW = max(min(room-2*pad, v.r.px(columnMax)), 1)
	v.x0 = v.side + max((room-v.colW)/2, pad)
	v.idle = 0
	user("SetTimer", v.hwnd, timerIdle, 15, 0)
}

func (v *view) ensure(i int) *layout {
	k := &v.doc.blocks[i]
	if k.lay.width != v.colW {
		old := k.lay.h
		v.r.lay(&v.doc, i, v.colW)
		if i == v.top && old > 0 && v.off > 0 {
			v.off = int32(int64(v.off) * int64(k.lay.h) / int64(old))
		}
	}
	return &k.lay
}

// scrollBy cuộn dy điểm ảnh (dương là xuống), dàn những khối sắp hiện và không để quá hai đầu.
func (v *view) scrollBy(dy int32) {
	n := len(v.doc.blocks)
	defer user("InvalidateRect", v.hwnd, 0, 0)
	if dy != 0 {
		v.picked = -1
	}
	if n == 0 {
		v.top, v.off = 0, 0
		v.syncBar()
		return
	}
	v.top = min(v.top, n-1)
	v.ensure(v.top)
	v.off += dy
	up := func() {
		for v.off < 0 {
			if v.top == 0 {
				v.off = 0
				break
			}
			v.top--
			off := v.off // ensure coi off là vị trí trong khối top, mà lúc này chưa phải
			v.off = 0
			v.off = off + v.ensure(v.top).h
		}
	}
	up()
	for v.top < n-1 && v.off >= v.ensure(v.top).h {
		v.off -= v.doc.blocks[v.top].lay.h
		v.top++
		off := v.off
		v.off = 0
		v.ensure(v.top)
		v.off = off
	}
	y, i := -v.off, v.top
	for ; i < n && y < v.h; i++ {
		y += v.ensure(i).h
	}
	if i == n {
		if y += v.r.px(bottomPad); y < v.h {
			v.off -= v.h - y
			up()
		}
	}
	v.syncBar()
}

func (v *view) syncBar() {
	if v.editing {
		return
	}
	before, total := int32(0), v.r.px(bottomPad)
	for i := range v.doc.blocks {
		if i == v.top {
			before = total - v.r.px(bottomPad)
		}
		total += v.doc.blocks[i].lay.h
	}
	si := struct {
		size, mask uint32
		min, max   int32
		page       uint32
		pos, track int32
	}{28, 1 | 2 | 4, 0, total - 1, uint32(v.h), before + v.off, 0}
	user("SetScrollInfo", v.hwnd, 1 /*VERT*/, uintptr(unsafe.Pointer(&si)), 1)
}

func (v *view) scrollTo(y int32) {
	v.top, v.off, v.picked = 0, 0, -1
	for v.top < len(v.doc.blocks)-1 && y >= v.doc.blocks[v.top].lay.h {
		y -= v.doc.blocks[v.top].lay.h
		v.top++
	}
	if v.top < len(v.doc.blocks) {
		v.ensure(v.top)
	}
	v.off = y
	v.scrollBy(0)
}

func (v *view) scrollEnd() {
	v.top, v.off = max(0, len(v.doc.blocks)-1), 0
	v.scrollBy(1 << 28)
}

func (v *view) onScrollBar(code uintptr) {
	switch code & 0xFFFF {
	case 0:
		v.scrollBy(-v.line())
	case 1:
		v.scrollBy(v.line())
	case 2:
		v.scrollBy(-v.page())
	case 3:
		v.scrollBy(v.page())
	case 4, 5:
		si := [7]int32{28, 0x10 /*TRACKPOS*/}
		user("GetScrollInfo", v.hwnd, 1, uintptr(unsafe.Pointer(&si)))
		v.scrollTo(si[6])
	}
}

func (v *view) line() int32 { return v.r.px(26) }
func (v *view) page() int32 { return max(v.h-v.r.px(52), v.line()) }

// work dàn dần phần chưa ai nhìn tới, mỗi lần vài mili giây, để thanh cuộn đúng dần mà cửa sổ không khựng.
func (v *view) work() {
	for end := time.Now().Add(8 * time.Millisecond); v.idle < len(v.doc.blocks); v.idle++ {
		v.ensure(v.idle)
		if v.idle&15 == 15 && time.Now().After(end) {
			break
		}
	}
	if v.idle >= len(v.doc.blocks) {
		user("KillTimer", v.hwnd, timerIdle)
		user("SetTimer", v.hwnd, timerSettle, 500, 0) // dàn xong hết rồi mới dọn bộ nhớ
	}
	v.syncBar()
}

func (v *view) setZoom(z float64) {
	v.zoom = max(0.5, min(3, z))
	v.rescale()
}

// blockY là vị trí trên màn hình của đỉnh khối i, chỉ đúng với khối đang ở gần màn hình.
func (v *view) blockY(i int) int32 {
	y := -v.off
	for j := v.top; j < i; j++ {
		y += v.doc.blocks[j].lay.h
	}
	for j := i; j < v.top; j++ {
		y -= v.doc.blocks[j].lay.h
	}
	return y
}

// reveal cuộn để đoạn chữ hiện ra, chừa một khoảng phía trên.
func (v *view) reveal(p pos) {
	l := v.ensure(p.b)
	y, h := l.gap, v.line()
	for i := range l.segs {
		if s := &l.segs[i]; s.from <= p.o && p.o <= s.to {
			y, h = s.top, s.h
			break
		}
	}
	if at := v.blockY(p.b) + y; p.b < v.top || at < v.r.px(8) || at+h > v.h-v.r.px(8) {
		v.top, v.off = p.b, 0
		v.scrollBy(y - v.h/3)
	}
}

// ---- vẽ ----

func (v *view) paint(dc uintptr) {
	fill(dc, rect{0, 0, v.w, v.h}, v.c.bg)
	gdi("SetBkMode", dc, 1)
	for _, p := range v.pics {
		p.used = false
	}
	y := -v.off
	for i := v.top; !v.editing && i < len(v.doc.blocks) && y < v.h; i++ {
		l := v.ensure(i)
		v.paintBlock(dc, i, y)
		y += l.h
	}
	v.pics = slices.DeleteFunc(v.pics, func(p *bitmap) bool {
		if !p.used {
			p.free()
		}
		return !p.used
	})
	if v.finding() {
		p := v.findPanel()
		fill(dc, p, v.c.line)
		fill(dc, rect{p.l + 1, p.t + 1, p.r - 1, p.b - 1}, v.c.panel)
		if s := v.findCount(); s != "" {
			f := v.r.font(fontKey{px: v.r.px(12), weight: 400})
			t := utf16.Encode([]rune(s))
			v.text(dc, f, t, p.r-v.r.px(10)-v.r.width(f, t), (p.t+p.b-f.h)/2, v.c.dim)
		}
	}
}

func (v *view) text(dc uintptr, f *font, t []uint16, x, y int32, color uint32) {
	if len(t) == 0 {
		return
	}
	gdi("SelectObject", dc, f.handle)
	gdi("SetTextColor", dc, uintptr(color))
	gdi("ExtTextOutW", dc, uintptr(x), uintptr(y), 0, 0, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)), 0)
}

func (r *ruler) width(f *font, t []uint16) int32 {
	if len(t) == 0 {
		return 0
	}
	gdi("SelectObject", r.dc, f.handle)
	var size [2]int32
	gdi("GetTextExtentPoint32W", r.dc, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)), uintptr(unsafe.Pointer(&size)))
	return size[0]
}

func (v *view) paintBlock(dc uintptr, i int, y int32) {
	k := &v.doc.blocks[i]
	l := &k.lay
	for bi, b := range k.bars {
		t := y
		if i == 0 || len(v.doc.blocks[i-1].bars) <= bi || v.doc.blocks[i-1].bars[bi] != b { // vạch đầu tiên không ăn lên khoảng trống phía trên
			t += l.gap
		}
		x := v.x0 + v.r.px(float64(b))
		fill(dc, rect{x, t, x + v.r.px(3), y + l.h}, v.c.line)
	}
	x := v.x0 + v.r.px(float64(k.x))
	right := v.x0 + v.colW
	switch k.kind {
	case rule:
		fill(dc, rect{x, y + l.gap, right, y + l.gap + max(1, v.r.px(1))}, v.c.line)
	case code:
		fill(dc, rect{x, y + l.gap, right, y + l.h}, v.c.panel)
	case table:
		for r, b := range l.rows {
			fill(dc, rect{x, y + b - 1, v.x0 + l.cols[len(l.cols)-1], y + b}, v.c.line)
			if r == 0 {
				fill(dc, rect{x, y + b - 1, v.x0 + l.cols[len(l.cols)-1], y + b + max(0, v.r.px(1)-1)}, v.c.dim)
			}
		}
	case picture:
		if l.iw > 0 {
			v.bitmap(k.img, l.iw, l.ih).draw(dc, x, y+l.gap)
		}
	}
	if k.marker != "" {
		v.paintMarker(dc, k, x, y)
	}
	lo, hi := v.selection()
	from, to := int32(0), int32(0)
	if i >= lo.b && i <= hi.b {
		to = int32(len(k.text))
		if i == lo.b {
			from = lo.o
		}
		if i == hi.b {
			to = hi.o
		}
		if l.iw > 0 && to > from {
			fill(dc, rect{x, y + l.h - v.r.px(3), x + l.iw, y + l.h}, v.c.sel)
		}
	}
	h := sort.Search(len(v.hits), func(j int) bool { return v.hits[j].b >= i })
	for si := range l.segs {
		s := &l.segs[si]
		if y+s.top > v.h || y+s.top+s.h < 0 {
			continue
		}
		if s.st&mono != 0 && k.kind != code {
			pad := v.r.px(2)
			fill(dc, rect{v.x0 + s.x - pad, y + s.y - 1, v.x0 + s.x + s.w + pad, y + s.y + s.font.h + 1}, v.c.panel)
		}
		mark := func(a, b int32, c uint32) {
			if a, b = max(a, s.from), min(b, s.to); a < b {
				fill(dc, rect{v.x0 + s.x + v.r.xAt(k, s, a), y + s.top, v.x0 + s.x + v.r.xAt(k, s, b), y + s.top + s.h}, c)
			}
		}
		for j := h; j < len(v.hits) && v.hits[j].b == i; j++ {
			if c := v.c.hit; v.hits[j].to > s.from {
				if v.hits[j].from >= s.to {
					break
				}
				if j == v.now {
					c = v.c.hitNow
				}
				mark(v.hits[j].from, v.hits[j].to, c)
			}
		}
		mark(from, to, v.c.sel)
	}
	for si := range l.segs {
		s := &l.segs[si]
		if y+s.top > v.h || y+s.top+s.h < 0 {
			continue
		}
		c := v.c.fg
		switch {
		case s.link != 0:
			c = v.c.link
		case s.st&(dim|strike) != 0:
			c = v.c.dim
		case s.st&strong != 0 || k.kind == heading:
			c = v.c.bright
		}
		t := k.text[s.from:s.to]
		if s.st&emoji != 0 {
			gdi("SelectObject", dc, s.font.handle)
			v.r.drawEmoji(dc, s.font, t, v.x0+s.x, y+s.y, c)
		} else {
			v.text(dc, s.font, t, v.x0+s.x, y+s.y, c)
		}
		if s.st&strike != 0 {
			m := y + s.y + s.font.ascent*2/3
			fill(dc, rect{v.x0 + s.x, m, v.x0 + s.x + s.w, m + max(1, v.r.px(1))}, c)
		}
	}
}

func (v *view) paintMarker(dc uintptr, k *block, x, y int32) {
	f := v.r.spanFont(k, 0)
	y += k.lay.gap
	if k.kind == code {
		y += v.r.px(codePad)
	}
	h := int32(float64(f.h)*proseLeading + 0.5)
	if k.marker != "☐" && k.marker != "☑" {
		t := utf16.Encode([]rune(k.marker))
		v.text(dc, f, t, x-v.r.px(9)-v.r.width(f, t), y+(h-f.h)/2, v.c.dim)
		return
	}
	n, line := v.r.px(13), max(1, v.r.px(1))
	b := rect{x - v.r.px(8) - n, y + (h-n)/2 + line, 0, 0}
	b.r, b.b = b.l+n, b.t+n
	if k.marker == "☐" {
		fill(dc, b, v.c.dim)
		fill(dc, rect{b.l + line, b.t + line, b.r - line, b.b - line}, v.c.bg)
		return
	}
	fill(dc, b, v.c.link)
	t := []uint16{'✓'}
	c := v.r.font(fontKey{px: v.r.px(12), weight: 600})
	v.text(dc, c, t, b.l+(n-v.r.width(c, t))/2, b.t+(n-c.h)/2, v.c.bg)
}

func (v *view) bitmap(path string, w, h int32) *bitmap {
	for _, p := range v.pics {
		if p.path == path && p.w == w && p.h == h {
			p.used = true
			return p
		}
	}
	p := &bitmap{path: path, w: w, h: h, used: true}
	bg, hwnd := v.c.bg, v.hwnd
	go func() {
		px := p.decode(bg)
		v.decoded <- px
		user("PostMessageW", hwnd, wmPicture, 0, 0)
	}()
	v.pics = append(v.pics, p)
	return p
}

func (v *view) onPaint() {
	var ps struct {
		dc    uintptr
		erase int32
		r     rect
		_     [10]uint32
	}
	dc := user("BeginPaint", v.hwnd, uintptr(unsafe.Pointer(&ps)))
	mem := gdi("CreateCompatibleDC", dc)
	bmp := gdi("CreateCompatibleBitmap", dc, uintptr(max(v.w, 1)), uintptr(max(v.h+v.strip, 1)))
	old := gdi("SelectObject", mem, bmp)
	gdi("SetViewportOrgEx", mem, 0, uintptr(v.strip), 0)
	v.paint(mem)
	v.paintSide(mem)
	gdi("SetViewportOrgEx", mem, 0, 0, 0)
	v.paintTabs(mem)
	gdi("BitBlt", dc, 0, 0, uintptr(v.w), uintptr(v.h+v.strip), mem, 0, 0, 0xCC0020)
	gdi("SelectObject", mem, gdi("GetStockObject", 13)) // font của ta phải rời DC thì sau này mới xoá được
	gdi("SelectObject", mem, old)
	gdi("DeleteObject", bmp)
	gdi("DeleteDC", mem)
	user("EndPaint", v.hwnd, uintptr(unsafe.Pointer(&ps)))
}

// ---- bôi đen, chép, link ----

// xAt là vị trí ngang, tính từ mép trái mẩu chữ, của ký tự thứ o trong khối.
func (r *ruler) xAt(k *block, s *seg, o int32) int32 {
	switch {
	case o <= s.from:
		return 0
	case o >= s.to:
		return s.w
	case s.st&emoji != 0:
		return 0
	}
	return r.width(s.font, k.text[s.from:o])
}

// at tìm chỗ trong chữ gần điểm (x, y) của cửa sổ nhất. link khác 0 khi điểm đó nằm trên chữ của link.
func (v *view) at(x, y int32) (p pos, link int32, onText bool) {
	n := len(v.doc.blocks)
	if n == 0 {
		return
	}
	i, by := v.top, -v.off
	for i < n-1 && y >= by+v.ensure(i).h {
		by += v.doc.blocks[i].lay.h
		i++
	}
	k := &v.doc.blocks[i]
	x, y = x-v.x0, y-by
	best, bestDX, bestDY := (*seg)(nil), int32(0), int32(0)
	for si := range k.lay.segs {
		s := &k.lay.segs[si]
		dx, dy := max(s.x-x, x-(s.x+s.w-1), 0), max(s.top-y, y-(s.top+s.h-1), 0)
		if best == nil || dy < bestDY || dy == bestDY && dx < bestDX {
			best, bestDX, bestDY = s, dx, dy
		}
	}
	if best == nil {
		if l := &k.lay; l.iw > 0 && len(k.spans) > 0 && x >= 0 && y >= l.gap && x < v.r.px(float64(k.x))+l.iw {
			return pos{i, 0}, k.spans[0].link, false
		}
		return pos{i, 0}, 0, false
	}
	if bestDX == 0 && bestDY == 0 {
		onText, link = true, best.link
	}
	if bestDY > 0 && y > best.top {
		return pos{i, best.to}, link, onText
	}
	return pos{i, v.r.charAt(k, best, x-best.x)}, link, onText
}

func (r *ruler) charAt(k *block, s *seg, x int32) int32 {
	if s.st&emoji != 0 || x <= 0 || x >= s.w {
		if x > s.w/2 {
			return s.to
		}
		return s.from
	}
	lo, hi := s.from, s.to
	for lo < hi { // ký tự đầu tiên có mép phải vượt quá x
		if m := (lo + hi) / 2; r.xAt(k, s, m+1) <= x {
			lo = m + 1
		} else {
			hi = m
		}
	}
	a, b := lo, lo+1
	for a > s.from && joins(k.text[a]) {
		a--
	}
	for b < s.to && joins(k.text[b]) {
		b++
	}
	if x-r.xAt(k, s, a) > r.xAt(k, s, b)-x {
		return b
	}
	return a
}

func (v *view) selection() (lo, hi pos) {
	if comparePos(v.a, v.b) <= 0 {
		return v.a, v.b
	}
	return v.b, v.a
}

func (v *view) selected() string {
	lo, hi := v.selection()
	if lo == hi {
		return ""
	}
	var o strings.Builder
	for i := lo.b; i <= hi.b; i++ {
		k := &v.doc.blocks[i]
		from, to := int32(0), int32(len(k.text))
		if i == lo.b {
			from = lo.o
		} else if k.tight && v.doc.blocks[i-1].tight {
			o.WriteString("\r\n")
		} else {
			o.WriteString("\r\n\r\n")
		}
		if i == hi.b {
			to = hi.o
		}
		if from == 0 && to > 0 && k.marker != "" {
			o.WriteString(k.marker + " ")
		}
		o.WriteString(strings.ReplaceAll(string(utf16.Decode(k.text[from:to])), "\n", "\r\n"))
	}
	return o.String()
}

func (v *view) selectWord(p pos) {
	t := v.doc.blocks[p.b].text
	word := func(i int32) bool {
		return joins(t[i]) || t[i] == '_' || unicode.IsLetter(rune(t[i])) || unicode.IsDigit(rune(t[i])) || t[i] >= 0xD800 && t[i] < 0xE000
	}
	a, b := p.o, p.o
	for a > 0 && word(a-1) {
		a--
	}
	for int(b) < len(t) && word(b) {
		b++
	}
	v.a, v.b = pos{p.b, a}, pos{p.b, b}
}

// setClipboard và shellOpen là biến để test thay bằng bản giả.
var setClipboard = func(hwnd uintptr, s string) {
	u, err := windows.UTF16FromString(strings.ReplaceAll(s, "\x00", " "))
	if err != nil {
		return
	}
	for range 10 { // app khác đang giữ clipboard thì chờ một chút
		if user("OpenClipboard", hwnd) != 0 {
			defer user("CloseClipboard")
			m := call(kernel32, "GlobalAlloc", 2 /*MOVEABLE*/, uintptr(len(u)*2))
			if m == 0 {
				return
			}
			p := call(kernel32, "GlobalLock", m)
			copy(unsafe.Slice((*uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), len(u)), u)
			call(kernel32, "GlobalUnlock", m)
			user("EmptyClipboard")
			if user("SetClipboardData", 13 /*UNICODETEXT*/, m) == 0 {
				call(kernel32, "GlobalFree", m)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var shellOpen = func(target, args string) {
	windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	var a uintptr
	if args != "" {
		a = uintptr(wstr(args))
	}
	call(shell32, "ShellExecuteW", 0, 0, uintptr(wstr(target)), a, 0, 1)
}

func isMarkdown(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".md", ".markdown", ".mdown", ".mkd", ".mdx":
		return true
	}
	return false
}

// open mở một link. Tài liệu không được tự mở file bất kỳ trên máy: ngoài markdown ra thì chỉ chỉ chỗ trong Explorer.
func (v *view) open(link int32) {
	to := v.doc.links[link]
	switch {
	case strings.HasPrefix(to, "#"):
		if i, ok := v.doc.anchor(to[1:]); ok {
			v.toBlock(i)
		}
	case isWeb(to):
		shellOpen(to, "")
	default:
		p := localPath(to, filepath.Dir(v.path))
		if st, err := os.Stat(p); p == "" || err != nil {
			return
		} else if isMarkdown(p) && !st.IsDir() {
			v.openFile(p)
		} else {
			shellOpen("explorer.exe", `/select,"`+p+`"`)
		}
	}
}

func (v *view) onMouse(msg uint32, x, y int32) {
	p, link, onText := v.at(x, y)
	switch msg {
	case wmLDown:
		if v.hint {
			v.choose()
			return
		}
		user("SetFocus", v.hwnd)
		user("SetCapture", v.hwnd)
		v.dragging, v.pressed = true, link
		if v.b = p; !held(vkShift) {
			v.a = p
		}
		user("InvalidateRect", v.hwnd, 0, 0)
	case wmLDouble:
		if onText {
			v.selectWord(p)
			user("InvalidateRect", v.hwnd, 0, 0)
		}
	case wmMouseMove:
		if v.dragging {
			if v.b != p {
				v.b = p
				user("InvalidateRect", v.hwnd, 0, 0)
			}
			if y < 0 || y >= v.h {
				user("SetTimer", v.hwnd, timerDrag, 30, 0)
			}
			return
		}
		if link != v.hover {
			v.hover = link
			v.setTitle()
		}
		switch {
		case link != 0 || v.hint:
			setCursor(handCursor)
		case onText:
			setCursor(textCursor)
		default:
			setCursor(arrowCursor)
		}
	case wmLUp:
		if v.dragging {
			user("ReleaseCapture")
			if v.a == v.b && link != 0 && link == v.pressed {
				v.open(link)
			}
		}
	}
}

func (v *view) leaveTabs() {
	if v.tabHover >= 0 {
		v.tabHover = -1
		v.setTitle()
		user("InvalidateRect", v.hwnd, 0, 0)
	}
}

// trackLeave xin Windows báo khi chuột rời cửa sổ.
func (v *view) trackLeave() {
	if v.tracking {
		return
	}
	t := struct {
		size, flags uint32
		hwnd        uintptr
		hover       uint32
	}{24, 2 /*LEAVE*/, v.hwnd, 0}
	v.tracking = user("TrackMouseEvent", uintptr(unsafe.Pointer(&t))) != 0
}

// dragScroll cuộn tiếp khi đang bôi đen mà chuột đã ra ngoài mép trên hoặc dưới.
func (v *view) dragScroll() {
	var c struct{ x, y int32 }
	user("GetCursorPos", uintptr(unsafe.Pointer(&c)))
	user("ScreenToClient", v.hwnd, uintptr(unsafe.Pointer(&c)))
	c.y -= v.strip
	d := min(c.y, 0) + max(c.y-v.h, 0)
	if !v.dragging || d == 0 {
		user("KillTimer", v.hwnd, timerDrag)
		return
	}
	v.scrollBy(d / 2)
	v.b, _, _ = v.at(c.x, max(0, min(c.y, v.h-1)))
}

// ---- tìm ----

func (v *view) finding() bool { return v.edit != 0 && user("IsWindowVisible", v.edit) != 0 }

func (v *view) findPanel() rect {
	w := min(v.r.ui(v, 300), v.w-v.r.ui(v, 16))
	return rect{v.w - w - v.r.ui(v, 14), v.r.ui(v, 12), v.w - v.r.ui(v, 14), v.r.ui(v, 48)}
}

// ui đổi dp sang điểm ảnh cho phần giao diện, không theo mức phóng chữ.
func (r *ruler) ui(v *view, dp float64) int32 { return int32(dp*v.dpi/96 + 0.5) }

func (v *view) placeFind() {
	v.placeBox()
	if v.edit == 0 {
		return
	}
	p, pad := v.findPanel(), v.r.ui(v, 10)
	h := v.r.ui(v, 20)
	user("SetWindowPos", v.edit, 0, uintptr(p.l+pad), uintptr(v.strip+(p.t+p.b-h)/2), uintptr(p.r-p.l-pad-v.r.ui(v, 84)), uintptr(h), 0x14 /*NOZORDER|NOACTIVATE*/)
}

func (v *view) openFind() {
	if v.edit == 0 {
		v.wantFind = true
		v.startTypist()
		return // ô tạo xong thì wmFindReady gọi lại
	}
	v.placeFind()
	user("ShowWindow", v.edit, 5)
	v.placeBox()
	if lo, hi := v.selection(); !v.editing && lo != hi && lo.b == hi.b {
		user("SetWindowTextW", v.edit, uintptr(wstr(string(utf16.Decode(v.doc.blocks[lo.b].text[lo.o:hi.o])))))
	} else {
		v.onQuery()
	}
	user("SendMessageW", v.edit, 0xB1 /*EM_SETSEL*/, 0, ^uintptr(0))
	user("SetFocus", v.edit)
	user("InvalidateRect", v.hwnd, 0, 0)
}

// key là một phím kèm trạng thái Ctrl, Shift lúc bấm.
type key struct {
	vk          uintptr
	ctrl, shift bool
}

func (k key) mods() (m uintptr) {
	if k.ctrl {
		m = 1
	}
	if k.shift {
		m |= 2
	}
	return
}

// inFind: phím mà cửa sổ đọc xử lý cả khi đang gõ trong ô tìm.
func (k key) inFind() bool {
	if k.ctrl {
		switch k.vk {
		case 'B', 'E', 'S', 'F', 'O', 'W', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', vkTab, vkNum0, vkOemPlus, vkAdd, vkOemMinus, vkSubtract:
			return true
		}
		return false
	}
	switch k.vk {
	case vkEscape, vkF3, vkUp, vkDown, vkPrior, vkNext, vkReturn:
		return true
	}
	return false
}

func (v *view) closeFind() {
	user("ShowWindow", v.edit, 0)
	user("SetFocus", v.hwnd)
	v.placeBox()
	if !v.editing && v.now < len(v.hits) { // để lại chỗ vừa tìm thấy thành vùng bôi đen
		h := v.hits[v.now]
		v.a, v.b = pos{h.b, h.from}, pos{h.b, h.to}
	}
	v.query, v.hits, v.now = nil, nil, 0
	user("InvalidateRect", v.hwnd, 0, 0)
}

func (v *view) onQuery() {
	var b [256]uint16
	n := user("GetWindowTextW", v.edit, uintptr(unsafe.Pointer(&b)), uintptr(len(b)))
	v.search(b[:n], true)
}

func lower(c uint16) uint16 {
	switch {
	case c < 'A':
		return c
	case c < 128:
		if c <= 'Z' {
			c += 'a' - 'A'
		}
		return c
	case c >= 0xD800 && c < 0xE000:
		return c
	}
	return uint16(unicode.ToLower(rune(c)))
}

// search tìm không phân biệt hoa thường. move thì nhảy tới chỗ khớp đầu tiên từ đầu màn hình trở xuống.
func (v *view) search(q []uint16, move bool) {
	v.query, v.hits, v.now = slices.Clone(q), nil, 0
	for i := range q {
		v.query[i] = lower(q[i])
	}
	if v.editing {
		v.boxFind(0, move)
	} else if n := int32(len(v.query)); n > 0 {
		for b := range v.doc.blocks {
			find(v.doc.blocks[b].text, v.query, func(at int32) { v.hits = append(v.hits, hit{b, at, at + n}) })
		}
		v.now = sort.Search(len(v.hits), func(j int) bool { return v.hits[j].b >= v.top })
		if v.now == len(v.hits) {
			v.now = 0
		}
		if move {
			v.nextHit(0)
		}
	}
	user("InvalidateRect", v.hwnd, 0, 0)
}

func (v *view) nextHit(d int) {
	if v.editing {
		v.boxFind(d, true)
		user("InvalidateRect", v.hwnd, 0, 0)
		return
	}
	if n := len(v.hits); n > 0 {
		v.now = (v.now + d + n) % n
		v.reveal(pos{v.hits[v.now].b, v.hits[v.now].from})
		user("InvalidateRect", v.hwnd, 0, 0)
	}
}

func (v *view) findCount() string {
	if len(v.query) == 0 {
		return ""
	}
	if len(v.hits) == 0 {
		return "0"
	}
	return strconv.Itoa(v.now+1) + "/" + strconv.Itoa(len(v.hits))
}

// ---- cửa sổ ----

func isLight() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	n, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && n != 0
}

func (v *view) theme(light bool) {
	v.c = darkColors
	mode := uint32(1)
	v.scrollTheme = "DarkMode_Explorer"
	if light {
		v.c, mode, v.scrollTheme = lightColors, 0, "Explorer"
	}
	dwmSet(v.hwnd, 20 /*DARK_MODE*/, mode)
	dwmSet(v.hwnd, 35 /*CAPTION_COLOR*/, v.c.bg)
	dwmSet(v.hwnd, 36 /*TEXT_COLOR*/, v.c.dim)
	call(uxtheme, "SetWindowTheme", v.hwnd, uintptr(wstr(v.scrollTheme)), 0)
	for _, t := range v.tabs {
		if t.box != 0 {
			v.styleBox(t.box)
		}
	}
	if v.editBrush != 0 {
		gdi("DeleteObject", v.editBrush)
	}
	v.editBrush = gdi("CreateSolidBrush", uintptr(v.c.panel))
	for _, p := range v.pics { // ảnh trong suốt đã trộn sẵn với nền cũ
		p.free()
	}
	v.pics = nil
	user("InvalidateRect", v.hwnd, 0, 1)
}

// choose mở hộp chọn file trên luồng riêng, cùng lý do với typist.
func (v *view) choose() {
	if v.choosing {
		return
	}
	v.choosing = true
	if v.chosen == nil {
		v.chosen = make(chan string, 1)
	}
	go func() {
		runtime.LockOSThread() // không mở khoá: luồng này bỏ đi cùng hộp thoại
		v.chosen <- askFile(v.hwnd)
		user("PostMessageW", v.hwnd, wmChosen, 0, 0)
	}()
}

var askFile = func(owner uintptr) string {
	windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	defer windows.CoUninitialize()
	name := make([]uint16, 4096)
	filter, _ := windows.UTF16FromString("Markdown|*.md;*.markdown;*.mdown;*.mkd;*.mdx;*.txt|*.*|*.*|")
	for i, c := range filter {
		if c == '|' {
			filter[i] = 0
		}
	}
	o := struct {
		size                      uint32
		owner, inst               uintptr
		filter                    *uint16
		custom                    uintptr
		nCustom, index            uint32
		file                      *uint16
		nFile                     uint32
		fileTitle                 uintptr
		nTitle                    uint32
		dir, title                uintptr
		flags                     uint32
		offFile, offExt           uint16
		ext, data, hook, template uintptr
		reserved                  uintptr
		reserved2, flagsEx        uint32
	}{owner: owner, filter: &filter[0], file: &name[0], nFile: uint32(len(name)), flags: 0x1000 | 0x800 | 0x80000 | 8}
	o.size = uint32(unsafe.Sizeof(o))
	if call(comdlg32, "GetOpenFileNameW", uintptr(unsafe.Pointer(&o))) != 0 {
		return windows.UTF16ToString(name)
	}
	return ""
}

func (v *view) onDrop(drop uintptr) {
	n := call(shell32, "DragQueryFileW", drop, 0xFFFFFFFF, 0, 0)
	for i := range min(n, 20) {
		var b [4096]uint16
		call(shell32, "DragQueryFileW", drop, i, uintptr(unsafe.Pointer(&b)), uintptr(len(b)))
		v.openFile(windows.UTF16ToString(b[:]))
	}
	call(shell32, "DragFinish", drop)
}

// onKey trả true nếu đã xử lý phím.
func (v *view) onKey(k key) bool {
	vk, shift := k.vk, k.shift
	if k.ctrl {
		switch vk {
		case 'F':
			v.openFind()
		case 'B':
			v.toggleOutline()
		case 'E':
			v.toggleEdit()
		case 'S':
			v.save(v.tab)
		case 'O':
			v.choose()
		case 'W':
			v.closeTab(slices.Index(v.tabs, v.tab))
		case vkTab:
			if shift {
				v.stepTab(-1)
			} else {
				v.stepTab(1)
			}
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			if i := int(vk - '1'); i < len(v.tabs) {
				v.activate(v.tabs[i])
			}
		case vkOemPlus, vkAdd:
			v.setZoom(v.zoom * 1.1)
		case vkOemMinus, vkSubtract:
			v.setZoom(v.zoom / 1.1)
		case '0', vkNum0:
			v.setZoom(1)
		case 'C', 0x2D /*INSERT*/ :
			if s := v.selected(); s != "" {
				setClipboard(v.hwnd, s)
			}
		case 'A':
			if n := len(v.doc.blocks); n > 0 {
				v.a, v.b = pos{}, pos{n - 1, int32(len(v.doc.blocks[n-1].text))}
				user("InvalidateRect", v.hwnd, 0, 0)
			}
		case vkHome:
			v.scrollTo(0)
		case vkEnd:
			v.scrollEnd()
		default:
			return false
		}
		return true
	}
	switch vk {
	case vkEscape:
		if v.finding() {
			v.closeFind()
		} else if v.editing {
			v.stopEdit()
		} else {
			v.closeTab(slices.Index(v.tabs, v.tab))
		}
	case vkF3:
		if !v.finding() {
			v.openFind()
		} else if shift {
			v.nextHit(-1)
		} else {
			v.nextHit(1)
		}
	case vkUp:
		v.scrollBy(-2 * v.line())
	case vkDown:
		v.scrollBy(2 * v.line())
	case vkPrior:
		v.scrollBy(-v.page())
	case vkNext:
		v.scrollBy(v.page())
	case vkReturn:
		if !v.finding() {
			return false
		}
		if shift {
			v.nextHit(-1)
		} else {
			v.nextHit(1)
		}
	case vkSpace:
		if shift {
			v.scrollBy(-v.page())
		} else {
			v.scrollBy(v.page())
		}
	case vkHome:
		v.scrollTo(0)
	case vkEnd:
		v.scrollEnd()
	default:
		return false
	}
	return true
}

func (v *view) onWheel(wp uintptr) {
	d := float64(int16(wp>>16)) / 120
	if wp&8 != 0 {
		v.wheel = 0
		v.setZoom(v.zoom * (1 + 0.1*d))
		return
	}
	if v.side > 0 && v.overSide() {
		v.tocOff -= int32(d * 3 * float64(v.r.ui(v, sideRow)))
		user("InvalidateRect", v.hwnd, 0, 0)
		return
	}
	lines := uint32(3)
	user("SystemParametersInfoW", 0x68, 0, uintptr(unsafe.Pointer(&lines)), 0)
	step := float64(lines) * float64(v.line())
	if lines > 100 { // người dùng chọn cuộn cả trang
		step = float64(v.page())
	}
	v.wheel -= d * step
	n := int32(v.wheel)
	v.wheel -= float64(n)
	if n != 0 {
		v.scrollBy(n)
	}
}

func (v *view) handle(msg uint32, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case wmPaint:
		v.onPaint()
	case wmErase:
		return 1, true
	case wmSize:
		if wp != 1 /*MINIMIZED*/ {
			if w, h := clientSize(v.hwnd); w != v.w || h != v.h+v.strip {
				v.resized()
			}
		}
	case wmVScroll:
		v.onScrollBar(wp)
	case wmWheel:
		v.onWheel(wp)
	case wmLDown, wmLUp, wmLDouble, wmMouseMove, wmMUp:
		x, y := pointOf(lp)
		if msg == wmMouseMove {
			v.trackLeave()
		}
		if y < v.strip && !v.dragging {
			v.onTabs(msg, x)
			break
		}
		v.leaveTabs()
		if x < v.side && !v.dragging {
			v.onSide(msg, y-v.strip)
			break
		}
		v.leaveSide()
		if v.editing { // chỗ này là lề quanh ô tìm
			setCursor(arrowCursor)
			break
		}
		v.onMouse(msg, x, y-v.strip)
	case wmMouseLeave:
		v.tracking, v.hover = false, 0
		v.leaveSide()
		v.leaveTabs()
		v.setTitle()
	case wmCopyData:
		return v.receive(lp), true
	case wmCaptureLost:
		v.dragging = false
	case wmSetCursor:
		if lp&0xFFFF != 1 /*CLIENT*/ || wp != v.hwnd {
			return 0, false
		}
		return 1, true
	case wmKeyDown:
		return 0, v.onKey(key{wp, held(vkControl), held(vkShift)})
	case wmFindKey:
		v.onKey(key{wp, lp&1 != 0, lp&2 != 0})
	case wmFindReady:
		if v.edit = wp; v.wantFind {
			v.openFind()
		}
	case wmPicture:
		p := <-v.decoded
		dc := user("GetDC", v.hwnd)
		p.b.fit(dc, p)
		user("ReleaseDC", v.hwnd, dc)
		v.heavy = true
		user("SetTimer", v.hwnd, timerSettle, 300, 0)
		user("InvalidateRect", v.hwnd, 0, 0)
	case wmChosen:
		v.choosing = false
		if p := <-v.chosen; p != "" {
			v.openFile(p)
		}
	case wmCommand:
		if wp>>16 != 0x300 /*EN_CHANGE*/ {
			break
		}
		if lp == v.edit {
			v.onQuery()
		} else {
			v.boxChanged(lp)
		}
	case wmCtlEdit:
		gdi("SetTextColor", wp, uintptr(v.c.bright))
		gdi("SetBkColor", wp, uintptr(v.c.panel))
		return v.editBrush, true
	case wmTimer:
		switch wp {
		case timerIdle:
			v.work()
		case timerWatch:
			if v.path != "" {
				v.reload()
			}
			v.followBox()
		case timerOutline:
			user("KillTimer", v.hwnd, timerOutline)
			if v.editing {
				v.readOutline()
			}
		case timerDrag:
			v.dragScroll()
		case timerSettle:
			user("KillTimer", v.hwnd, timerSettle)
			v.settle()
		}
	case wmDropFiles:
		v.onDrop(wp)
	case wmSettingChange:
		v.theme(isLight())
		return 0, false
	case wmDPIChanged:
		v.dpi = float64(wp & 0xFFFF)
		r := *(**rect)(unsafe.Pointer(&lp))
		user("SetWindowPos", v.hwnd, 0, uintptr(r.l), uintptr(r.t), uintptr(r.r-r.l), uintptr(r.b-r.t), 0x14)
		v.rescale()
	case wmSetFocus:
		if v.editing { // quay lại từ app khác thì Windows trả con trỏ cho cửa sổ, không phải cho ô đang gõ
			if v.finding() {
				user("SetFocus", v.edit)
			} else {
				user("SetFocus", v.box)
			}
		}
	case wmBoxReady:
		v.boxReady(wp, lp)
	case wmQueryEnd: // Windows sắp tắt máy
		if slices.ContainsFunc(v.tabs, isDirty) {
			return 0, true
		}
		return 0, false
	case wmClose:
		for _, t := range slices.Clone(v.tabs) {
			if !v.mayClose(t) {
				return 0, true
			}
		}
		v.remember()
		return 0, false
	case wmDestroy:
		user("PostQuitMessage", 0)
	default:
		return 0, false
	}
	return 0, true
}
