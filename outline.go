package main

// Mục lục cố định bên trái: các tiêu đề của tài liệu, đứng yên khi cuộn, sáng mục đang đọc.

import (
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"
)

type entry struct {
	text  string
	level uint8 // 0 là tầng ngoài cùng của tài liệu này
	line  int32 // dòng trong file
	block int
}

// outline là phần của tab dành cho mục lục.
type outline struct {
	entries []entry
	tocOff  int32 // đã cuộn mục lục bao nhiêu điểm ảnh
	picked  int   // mục vừa bấm, sáng cho tới khi cuộn; -1 là không có
	shown   int   // mục đang sáng ở lần vẽ trước, để biết lúc nào phải kéo nó vào tầm nhìn
	boxLine int32 // đang sửa: dòng ở đầu ô soạn
	boxRow  uintptr
	hadToc  bool // có đủ tiêu đề để hiện mục lục lúc bắt đầu sửa
}

const (
	sideWidth = 230
	sideRow   = 27
	sidePad   = 20
	sideLeast = 440 // cột chữ hẹp hơn mức này thì thôi mục lục
	tocLevels = 3   // số tầng tiêu đề được đưa vào
)

func (d *doc) outline() (out []entry) {
	least := uint8(9)
	for i := range d.blocks {
		if k := &d.blocks[i]; k.kind == heading && len(k.text) > 0 {
			least = min(least, k.level)
			out = append(out, entry{string(utf16.Decode(k.text)), k.level, k.line, i})
		}
	}
	kept := out[:0]
	for _, e := range out {
		if e.level -= least; e.level < tocLevels {
			kept = append(kept, e)
		}
	}
	return kept
}

func (t *tab) setOutline(e []entry) {
	t.entries, t.picked, t.shown = e, -1, -1
}

// sideFor là bề rộng dành cho mục lục, 0 khi không hiện.
func (v *view) sideFor() int32 {
	has := len(v.entries) > 1
	if v.editing { // đang gõ mà thêm bớt tiêu đề thì đừng đẩy ô soạn sang ngang
		has = v.hadToc
	}
	if s := v.r.ui(v, sideWidth); !v.tocOffByUser && has && v.w-s >= v.r.ui(v, sideLeast+2*28) {
		return s
	}
	return 0
}

// current là mục chứa chỗ đang đọc, -1 nếu còn ở trước tiêu đề đầu tiên.
func (v *view) current() int {
	if v.picked >= 0 && v.picked < len(v.entries) {
		return v.picked
	}
	at := -1
	if v.editing {
		for i, e := range v.entries {
			if e.line <= v.boxLine {
				at = i
			}
		}
		return at
	}
	limit := v.r.ui(v, 90) // tiêu đề vừa vào phần đầu màn hình là đã tính
	last, y := v.top, -v.off
	for i := v.top; i < len(v.doc.blocks) && y+v.doc.blocks[i].lay.gap <= limit; i++ {
		last = i
		y += v.doc.blocks[i].lay.h
	}
	for i, e := range v.entries {
		if e.block <= last {
			at = i
		}
	}
	return at
}

// clampToc giữ mục lục không cuộn quá hai đầu.
func (v *view) clampToc() {
	full := int32(len(v.entries))*v.r.ui(v, sideRow) + 2*v.r.ui(v, sidePad)
	v.tocOff = max(0, min(v.tocOff, full-v.h))
}

// paintSide vẽ mục lục; gốc toạ độ là góc trên trái vùng dưới thanh tab.
func (v *view) paintSide(dc uintptr) {
	if v.side == 0 {
		return
	}
	row, pad := v.r.ui(v, sideRow), v.r.ui(v, sidePad)
	now := v.current()
	if now != v.shown {
		if v.shown = now; now >= 0 {
			y := pad + int32(now)*row
			v.tocOff = min(v.tocOff, y-row)
			v.tocOff = max(v.tocOff, y+2*row-v.h)
		}
	}
	v.clampToc()
	fill(dc, rect{0, 0, v.side, v.h}, v.c.bg)
	fill(dc, rect{v.side - 1, 0, v.side, v.h}, v.c.line)
	gdi("SelectObject", dc, v.tabFont().handle)
	for i, e := range v.entries {
		y := pad + int32(i)*row - v.tocOff
		if y+row <= 0 || y >= v.h {
			continue
		}
		c := v.c.dim
		if i == v.sideHover {
			c = v.c.fg
		}
		if i == now {
			c = v.c.link
		}
		gdi("SetTextColor", dc, uintptr(c))
		r := rect{v.r.ui(v, 20+14*float64(e.level)), y, v.side - v.r.ui(v, 14), y + row}
		user("DrawTextW", dc, uintptr(wstr(e.text)), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x4|0x20|0x800|0x8000 /*VCENTER | SINGLELINE | NOPREFIX | END_ELLIPSIS*/)
	}
}

func (v *view) sideAt(y int32) int {
	if i := y + v.tocOff - v.r.ui(v, sidePad); i >= 0 && int(i/v.r.ui(v, sideRow)) < len(v.entries) {
		return int(i / v.r.ui(v, sideRow))
	}
	return -1
}

// onSide xử lý chuột trên mục lục.
func (v *view) onSide(msg uint32, y int32) {
	i := v.sideAt(y)
	if i != v.sideHover || v.hover != 0 {
		v.sideHover, v.hover = i, 0
		v.setTitle()
		user("InvalidateRect", v.hwnd, 0, 0)
	}
	if setCursor(arrowCursor); i >= 0 {
		setCursor(handCursor)
		if msg == wmLDown || msg == wmLDouble { // bấm nhanh hai mục thì cú sau tới dưới dạng bấm đúp
			v.jump(i)
		}
	}
}

func (v *view) leaveSide() {
	if v.sideHover >= 0 {
		v.sideHover = -1
		user("InvalidateRect", v.hwnd, 0, 0)
	}
}

// jump đưa tới một mục, ở trang đọc hoặc trong mã nguồn.
func (v *view) jump(i int) {
	if v.editing {
		if v.stale { // dòng có thể đã xê dịch từ lần dựng mục lục trước
			v.readOutline()
		}
		if i >= len(v.entries) {
			return
		}
		v.boxShow(v.entries[i].line)
		v.boxLine = v.boxTop()
		user("SetFocus", v.box)
	} else {
		v.toBlock(v.entries[i].block)
	}
	v.picked = i
	user("InvalidateRect", v.hwnd, 0, 0)
}

// toBlock cuộn cho khối i lên gần đầu màn hình.
func (v *view) toBlock(i int) {
	v.top, v.off = i, 0
	v.scrollBy(max(0, v.ensure(i).gap-v.r.px(20)))
}

// readOutline dựng lại mục lục từ chữ đang có trong ô soạn.
func (v *view) readOutline() {
	s := strings.ReplaceAll(string(utf16.Decode(v.boxText())), "\r", "\n")
	d := parse([]byte(s), filepath.Dir(v.path))
	v.setOutline(d.outline())
	user("InvalidateRect", v.hwnd, 0, 0)
}

// followBox xem ô soạn đã cuộn tới đâu để sáng đúng mục.
func (v *view) followBox() {
	if !v.editing || v.side == 0 {
		return
	}
	if row := boxSend(v.box, emFirstLine, 0, 0); row != v.boxRow {
		if v.boxRow = row; v.picked < 0 || v.boxTop() != v.boxLine {
			v.picked, v.boxLine = -1, v.boxTop()
			user("InvalidateRect", v.hwnd, 0, 0)
		}
	}
}

func (v *view) toggleOutline() {
	v.tocOffByUser = !v.tocOffByUser
	v.resized()
}

func (v *view) overSide() bool {
	var c struct{ x, y int32 }
	user("GetCursorPos", uintptr(unsafe.Pointer(&c)))
	user("ScreenToClient", v.hwnd, uintptr(unsafe.Pointer(&c)))
	return c.x >= 0 && c.x < v.side && c.y >= v.strip && c.y < v.strip+v.h
}
