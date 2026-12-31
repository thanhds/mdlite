package main

// Sửa mã nguồn. Ô soạn là RichEdit ở chế độ chữ thuần, mỗi tab một ô, chỉ tạo khi cần.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// source là phần của tab dành cho việc sửa.
type source struct {
	id      uintptr // để wmBoxReady biết ô vừa tạo là của tab nào
	box     uintptr // ô soạn, 0 là chưa có
	opening bool
	editing bool // đang hiện mã nguồn chứ không phải trang đã dàn
	dirty   bool // có thay đổi chưa lưu
	stale   bool // doc chưa theo kịp chữ trong ô soạn
	orig    string
	enc     encoding
}

const (
	emSetTextMode, emExLimitText, emSetLang, emSetFormat, emSetBack = 0x459, 0x435, 0x478, 0x444, 0x443
	emSetEvents, emSetZoom, emSetUndo, emSetText, emGetText         = 0x445, 0x4E1, 0x452, 0x461, 0x45E
	emTextLen, emSetSel, emGetSel, emLineOf                         = 0x45F, 0x437, 0x434, 0x436
	emSetRect, emLineScroll, emScrollCaret, emGetModify, emModify   = 0xB3, 0xB6, 0xB7, 0xB8, 0xB9
	emLineIndex, emCanUndo, emFirstLine, emSetTabs, emReplaceSel    = 0xBB, 0xC6, 0xCE, 0xCB, 0xC2

	boxFontSize = 14
	boxFont     = "Consolas" // Cascadia Mono trong RichEdit bị cắt dấu tầng hai: "Ễ" thành "Ê"
)

// boxSend cần uintptrescapes như user: thiếu nó thì ngăn xếp nới ra giữa lời gọi là RichEdit đọc và ghi vào chỗ cũ đã bỏ
// (TestStack bắt lỗi này).
//
//go:uintptrescapes
func boxSend(box uintptr, msg uint32, wp, lp uintptr) uintptr {
	return user("SendMessageW", box, uintptr(msg), wp, lp)
}

func newBox(parent uintptr) uintptr {
	windows.NewLazySystemDLL("msftedit.dll").Load()
	h := user("CreateWindowExW", 4 /*NOPARENTNOTIFY*/, uintptr(wstr("RICHEDIT50W")), 0,
		0x40000000|0x200000|0x4|0x40|0x100 /*CHILD | VSCROLL | MULTILINE | AUTOVSCROLL | NOHIDESEL*/, 0, 0, 10, 10, parent, 2, 0, 0)
	boxSend(h, emSetTextMode, 1|8 /*PLAINTEXT | MULTILEVELUNDO*/, 0)
	boxSend(h, emExLimitText, 0, 1<<30)
	boxSend(h, emSetUndo, 1000, 0)
	return h
}

func newFind(parent, fontHeight uintptr) uintptr {
	h := user("CreateWindowExW", 4, uintptr(wstr("EDIT")), 0, 0x40000000|0x80 /*CHILD | AUTOHSCROLL*/, 0, 0, 10, 10, parent, 1, 0, 0)
	f := gdi("CreateFontW", fontHeight, 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(wstr("Segoe UI")))
	user("SendMessageW", h, wmSetFont, f, 0)
	return h
}

// typist là luồng giữ mọi ô gõ chữ: ô tìm và các ô soạn. Luồng chính tắt bộ gõ của Windows vì nạp nó tốn 4 MB và làm chậm lần
// hiện đầu, mà tắt là tắt cho cả luồng.
//
// Ô tìm được tạo ngay và không bao giờ huỷ, dù chưa ai tìm: luồng mà hết cửa sổ thì bộ gõ bị dẹp rồi dựng lại, và sau vài lần như
// vậy thì lần đưa con trỏ vào nào cũng đứng đúng 2 giây.
func typist(parent, fontHeight uintptr, ready chan<- uint32) {
	runtime.LockOSThread()
	var m [6]uintptr
	user("PeekMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0, 0) // có hàng đợi rồi mới nhận được PostThreadMessage
	ready <- windows.GetCurrentThreadId()
	find := newFind(parent, fontHeight)
	user("PostMessageW", parent, wmFindReady, find, 0)
	loop(func(hwnd uintptr, msg uint32, wp, lp uintptr) bool {
		if hwnd == 0 {
			if msg == wmMakeBox {
				user("PostMessageW", parent, wmBoxReady, newBox(parent), wp)
			}
			return true
		}
		switch msg {
		case wmClose:
			user("DestroyWindow", hwnd)
			return true
		case wmDropFiles:
			user("PostMessageW", parent, wmDropFiles, wp, lp)
			return true
		case wmWheel:
			if wp&8 != 0 { // Ctrl+cuộn: phóng cả cửa sổ chứ không riêng ô này
				user("PostMessageW", parent, wmWheel, wp, lp)
				return true
			}
		case wmKeyDown:
			k := key{wp, held(vkControl), held(vkShift)}
			if k.ctrl && held(0x12 /*ALT*/) { // AltGr
				return false
			}
			mine, eat := k.inFind(), false
			if hwnd != find {
				mine = k.inBox()
				eat = k.ctrl && !k.plainEditing()
			}
			if mine {
				user("PostMessageW", parent, wmFindKey, k.vk, k.mods())
			}
			return mine || eat
		}
		return false
	})
}

// startTypist mở luồng gõ nếu chưa có; ô tìm xong thì wmFindReady tới.
func (v *view) startTypist() {
	if v.typist == 0 {
		ready := make(chan uint32)
		go typist(v.hwnd, uintptr(-v.r.ui(v, 14)), ready)
		v.typist = <-ready
	}
}

// inBox: phím mà cửa sổ chính xử lý cả khi đang gõ trong ô soạn.
func (k key) inBox() bool {
	if k.ctrl {
		return k.vk == 'E' || k.vk == 'S' || k.inFind()
	}
	return k.vk == vkEscape || k.vk == vkF3
}

// plainEditing: phím Ctrl để lại cho ô soạn. Các phím còn lại của RichEdit là định dạng chữ, vô nghĩa ở đây.
func (k key) plainEditing() bool {
	switch k.vk {
	case 'A', 'C', 'X', 'V', 'Z', 'Y':
		return true
	}
	return k.vk < '0' // phím điều hướng, xoá, và chính Ctrl, Shift
}

// ---- chữ trong ô soạn ----

func (t *tab) boxText() []uint16 {
	l := [2]uint32{8 | 2 /*NUMCHARS | PRECISE*/, 1200}
	n := boxSend(t.box, emTextLen, uintptr(unsafe.Pointer(&l)), 0)
	g := struct {
		size, flags, codepage uint32
		def, used             uintptr
	}{size: uint32(2*n + 2), codepage: 1200}
	b := make([]uint16, n+1)
	return b[:boxSend(t.box, emGetText, uintptr(unsafe.Pointer(&g)), uintptr(unsafe.Pointer(&b[0])))]
}

// fill đưa nội dung file vào ô soạn. Lỗi nghĩa là có thứ mà lưu lại sẽ khác bản gốc, dù chưa sửa gì.
func (t *tab) fill(r *ruler, raw []byte) error {
	s, enc := decodeText(raw)
	if !utf8.ValidString(s) || !bytes.Equal(encodeText(s, enc), raw) {
		return errors.New("file có chỗ không phải UTF-8 hợp lệ")
	}
	want := boxForm(s)
	u := append(utf16.Encode([]rune(want)), 0)
	st := [2]uint32{0, 1200}
	// RichEdit tự đổi font theo ngôn ngữ thì nạp chữ có dấu chậm theo bình phương số dòng, nên lúc nạp thì tắt.
	boxSend(t.box, emSetEvents, 0, 0)
	defer boxSend(t.box, emSetEvents, 0, 1 /*ENM_CHANGE*/)
	boxSend(t.box, emSetLang, 0, 0)
	boxSend(t.box, emSetText, uintptr(unsafe.Pointer(&st)), uintptr(unsafe.Pointer(&u[0])))
	boxSend(t.box, emSetLang, 0, 2 /*AUTOFONT*/)
	t.patchFonts(r, u[:len(u)-1])
	if !slices.Equal(t.boxText(), u[:len(u)-1]) {
		return errors.New("file có ký tự điều khiển mà ô soạn không giữ được")
	}
	t.orig, t.enc, t.dirty, t.stale = s, enc, false, false
	boxSend(t.box, emModify, 0, 0)
	return nil
}

// patchFonts chèn lại tại chỗ những ký tự mà font chữ đều nét không có (emoji, chữ Hán...) để RichEdit chọn font khác cho chúng.
func (t *tab) patchFonts(r *ruler, u []uint16) {
	if len(u) == 0 {
		return
	}
	f := gdi("CreateFontW", boxFontSize, 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 0, 0, uintptr(wstr(boxFont)))
	old := gdi("SelectObject", r.dc, f)
	glyphs := make([]uint16, len(u))
	gdi("GetGlyphIndicesW", r.dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&glyphs[0])), 1 /*MARK_NONEXISTING*/)
	gdi("SelectObject", r.dc, old)
	gdi("DeleteObject", f)
	missing := func(i int) bool { return u[i] > ' ' && (glyphs[i] == 0xFFFF || u[i]&0xF800 == 0xD800) }
	boxSend(t.box, wmSetRedraw, 0, 0)
	// ponytail: file có quá nhiều chữ như vậy thì phần còn lại hiện ô vuông, nội dung không ảnh hưởng
	for i, end := 0, time.Now().Add(300*time.Millisecond); i < len(u) && time.Now().Before(end); i++ {
		if !missing(i) {
			continue
		}
		e := i + 1
		for e < len(u) && (missing(e) || joins(u[e])) {
			e++
		}
		t.boxSelect(int32(i), int32(e))
		var s [2]int32 // RichEdit tự nới vùng chọn cho trọn cụm ký tự, nên chèn lại đúng phần nó đã chọn
		boxSend(t.box, emGetSel, 0, uintptr(unsafe.Pointer(&s)))
		part := append(slices.Clone(u[s[0]:s[1]]), 0)
		boxSend(t.box, emReplaceSel, 0, uintptr(unsafe.Pointer(&part[0])))
		i = max(e, int(s[1])) - 1
	}
	t.boxSelect(0, 0)
	boxSend(t.box, wmSetRedraw, 1, 0)
	user("InvalidateRect", t.box, 0, 1)
}

func (t *tab) closeBox() {
	if t.box != 0 {
		user("PostMessageW", t.box, wmClose, 0, 0)
	}
	t.box, t.editing, t.dirty, t.stale, t.orig = 0, false, false, false, ""
}

// styleBox đặt font và màu mặc định, ở chế độ chữ thuần là áp cho cả bài. Đừng dùng SCF_ALL: file 40.000 dòng thì treo cả phút.
func (v *view) styleBox(box uintptr) {
	f := struct {
		size, mask, effects uint32
		height, offset      int32
		color               uint32
		charset, pitch      uint8
		face                [32]uint16
	}{size: 92, mask: 0x80000000 | 0x40000000 | 0x20000000 | 0x08000000 /*SIZE | COLOR | FACE | CHARSET*/, height: boxFontSize * 15, color: v.c.fg, charset: 1}
	copy(f.face[:], utf16.Encode([]rune(boxFont)))
	boxSend(box, emSetFormat, 0, uintptr(unsafe.Pointer(&f)))
	tab := uint32(16) // một tab rộng bốn ký tự
	boxSend(box, emSetTabs, 1, uintptr(unsafe.Pointer(&tab)))
	boxSend(box, emSetBack, 0, uintptr(v.c.bg))
	call(uxtheme, "SetWindowTheme", box, uintptr(wstr(v.scrollTheme)), 0)
}

// placeBox xếp ô soạn vào vùng đọc, chữ nằm đúng cột như lúc đọc. Đang tìm thì chừa chỗ cho ô tìm.
func (v *view) placeBox() {
	if !v.editing {
		return
	}
	y := v.strip
	if v.finding() {
		y += v.r.ui(v, 60)
	}
	h := max(v.h+v.strip-y, 1)
	user("SetWindowPos", v.box, 0, uintptr(v.side), uintptr(y), uintptr(v.w-v.side), uintptr(h), 0x14 /*NOZORDER | NOACTIVATE*/)
	x := v.x0 - v.side
	r := rect{x, v.r.ui(v, 16), x + v.colW, h}
	boxSend(v.box, emSetRect, 0, uintptr(unsafe.Pointer(&r)))
	boxSend(v.box, emSetZoom, uintptr(v.zoom*100+0.5), 100)
}

// boxTop là số thứ tự dòng (của file) đang ở đầu ô soạn.
func (t *tab) boxTop() int32 {
	at := boxSend(t.box, emLineIndex, boxSend(t.box, emFirstLine, 0, 0), 0)
	return int32(countCR(t.boxText(), int(at)))
}

func countCR(u []uint16, to int) (n int) {
	for _, c := range u[:min(to, len(u))] {
		if c == '\r' {
			n++
		}
	}
	return
}

// boxShow cuộn ô soạn cho dòng thứ line của file lên đầu và đặt con trỏ ở đó.
func (t *tab) boxShow(line int32) {
	at := int32(0)
	for i, c := range t.boxText() {
		if line == 0 {
			break
		}
		if c == '\r' {
			line--
			at = int32(i) + 1
		}
	}
	t.boxSelect(at, at)
	row := boxSend(t.box, emLineOf, 0, uintptr(at))
	boxSend(t.box, emLineScroll, 0, row-boxSend(t.box, emFirstLine, 0, 0))
}

func (t *tab) boxSelect(from, to int32) {
	s := [2]int32{from, to}
	boxSend(t.box, emSetSel, 0, uintptr(unsafe.Pointer(&s)))
}

// ---- đổi giữa đọc và sửa ----

func (v *view) toggleEdit() {
	switch {
	case v.editing:
		v.stopEdit()
	case v.hint || v.failed || v.opening:
	case v.box != 0:
		v.startEdit()
	default:
		v.opening = true
		v.startTypist()
		user("PostThreadMessageW", uintptr(v.typist), wmMakeBox, v.id, 0) // ô tạo xong thì wmBoxReady tới
	}
}

// boxReady nhận ô soạn vừa tạo xong cho tab có số id.
func (v *view) boxReady(box, id uintptr) {
	i := slices.IndexFunc(v.tabs, func(t *tab) bool { return t.id == id })
	if i < 0 || v.tabs[i] != v.tab { // tab đã đóng, hoặc người dùng đã sang tab khác
		if i >= 0 {
			v.tabs[i].opening = false
		}
		user("PostMessageW", box, wmClose, 0, 0)
		return
	}
	v.opening, v.box = false, box
	v.styleBox(box)
	d, s, raw, err := loadRaw(v.path)
	if err == nil && len(raw) > maxEdit {
		err = errors.New("file lớn quá 8 MB")
	}
	if err == nil {
		err = v.fill(v.r, raw)
	}
	if err != nil {
		v.closeBox()
		ask(v.hwnd, "Không sửa được "+filepath.Base(v.path)+": "+err.Error()+".", btnOK)
		return
	}
	if s != v.read {
		v.show(d, s, nil)
	}
	v.startEdit()
}

func (v *view) startEdit() {
	line := v.lineAtTop()
	v.hadToc = len(v.entries) > 1
	v.editing = true
	v.resized()
	v.boxShow(line)
	v.boxLine, v.picked = line, -1
	user("ShowWindow", v.box, 5)
	user("SetFocus", v.box)
	v.search(v.query, false)
}

func (v *view) stopEdit() {
	line := v.boxTop()
	if v.stale {
		s := merge(v.orig, string(utf16.Decode(v.boxText())))
		v.stale = false
		v.show(parse([]byte(s), filepath.Dir(v.path)), v.read, nil)
	}
	v.editing = false
	user("ShowWindow", v.box, 0)
	user("SetFocus", v.hwnd)
	if !v.dirty && boxSend(v.box, emCanUndo, 0, 0) == 0 { // chưa động tới thì trả bộ nhớ
		v.closeBox()
	}
	v.resized()
	v.scrollToLine(line)
	v.search(v.query, false)
}

// showMode cho hiện đúng thứ của tab đang chọn: ô soạn hoặc thanh cuộn của trang đọc.
func (v *view) showMode() {
	bar := uintptr(1)
	if v.editing {
		bar = 0
	}
	if v.barHidden != v.editing {
		v.barHidden = v.editing
		user("ShowScrollBar", v.hwnd, 1 /*VERT*/, bar)
	}
}

// boxChanged chạy mỗi khi chữ trong một ô soạn đổi.
func (v *view) boxChanged(box uintptr) {
	for _, t := range v.tabs {
		if t.box == box {
			t.stale = true
			user("SetTimer", v.hwnd, timerOutline, 400, 0) // ngừng gõ một lúc mới dựng lại mục lục
			if !t.dirty && boxSend(box, emGetModify, 0, 0) != 0 {
				t.dirty = true
				v.setTitle()
				user("InvalidateRect", v.hwnd, 0, 0)
			}
		}
	}
}

// lineAtTop là dòng của file ứng với chỗ đang ở đầu màn hình khi đọc.
func (v *view) lineAtTop() int32 {
	if len(v.doc.blocks) == 0 {
		return 0
	}
	from, to := v.doc.lines(v.top)
	return from + int32(int64(to-from)*int64(v.off)/int64(max(v.ensure(v.top).h, 1)))
}

func (d *doc) lines(i int) (from, to int32) {
	from = d.blocks[i].line
	if i+1 < len(d.blocks) {
		return from, max(from, d.blocks[i+1].line)
	}
	n := int32(1)
	for _, c := range d.blocks[i].text {
		if c == '\n' {
			n++
		}
	}
	return from, from + n
}

func (v *view) scrollToLine(line int32) {
	if len(v.doc.blocks) == 0 {
		return
	}
	i := 0
	for i+1 < len(v.doc.blocks) && v.doc.blocks[i+1].line <= line {
		i++
	}
	v.top, v.off = i, 0
	h := v.ensure(i).h
	if from, to := v.doc.lines(i); to > from && line > from {
		v.off = int32(int64(h) * int64(min(line, to)-from) / int64(to-from))
	}
	v.scrollBy(0)
}

// ---- lưu ----

// save ghi tab ra đĩa, trả false nếu chưa ghi được hoặc người dùng thôi không ghi.
func (v *view) save(t *tab) bool {
	if !t.dirty {
		return true
	}
	name := filepath.Base(t.path)
	if s, err := fileStamp(t.path); err == nil && s != t.read {
		if ask(v.hwnd, name+" vừa bị app khác sửa trên đĩa. Ghi đè bằng bản của bạn?", btnYesNo|0x30|0x100 /*WARNING | nút hai mặc định*/) != answerYes {
			return false
		}
	}
	s := merge(t.orig, string(utf16.Decode(t.boxText())))
	if err := writeFile(t.path, encodeText(s, t.enc)); err != nil {
		if errors.Is(err, os.ErrPermission) {
			if ask(v.hwnd, "Windows không cho ghi "+name+". Nếu file nằm trong Documents, Desktop hay Pictures thì thường là Defender chặn app lạ. Mở trang của Defender để cho phép mdlite?", btnYesNo) == answerYes {
				shellOpen("windowsdefender://allowappthroughfolder/", "")
			}
		} else {
			ask(v.hwnd, "Không lưu được "+name+": "+err.Error()+".", btnOK)
		}
		return false
	}
	if st, err := fileStamp(t.path); err == nil {
		t.read, t.seen = st, st
	}
	t.orig, t.dirty = s, false
	boxSend(t.box, emModify, 0, 0)
	v.setTitle()
	user("InvalidateRect", v.hwnd, 0, 0)
	return true
}

// mayClose hỏi trước khi bỏ một tab còn thay đổi chưa lưu.
func (v *view) mayClose(t *tab) bool {
	if !t.dirty {
		return true
	}
	v.activate(t)
	switch ask(v.hwnd, "Lưu thay đổi trong "+filepath.Base(t.path)+"?", btnYesNoCancel) {
	case answerYes:
		return v.save(t)
	case answerNo:
		return true
	}
	return false
}

// ---- tìm trong mã nguồn ----

func find(t, q []uint16, each func(at int32)) {
	for i := 0; len(q) > 0 && i+len(q) <= len(t); i++ {
		j := 0
		for j < len(q) && lower(t[i+j]) == q[j] {
			j++
		}
		if j == len(q) {
			each(int32(i))
			i += len(q) - 1
		}
	}
}

// boxFind chọn chỗ khớp kế tiếp tính từ con trỏ; d là 0 thì lấy cả chỗ ngay tại con trỏ.
func (v *view) boxFind(d int, move bool) {
	v.hits, v.now = nil, 0
	find(v.boxText(), v.query, func(at int32) { v.hits = append(v.hits, hit{0, at, at + int32(len(v.query))}) })
	if len(v.hits) == 0 {
		return
	}
	var s [2]int32
	boxSend(v.box, emGetSel, 0, uintptr(unsafe.Pointer(&s)))
	if d < 0 {
		v.now = len(v.hits) - 1
	}
	for i, h := range v.hits {
		if d < 0 && h.from < s[0] {
			v.now = i
		} else if d == 0 && h.from >= s[0] || d > 0 && h.from > s[0] {
			v.now = i
			break
		}
	}
	if move {
		h := v.hits[v.now]
		v.boxSelect(h.from, h.to)
		boxSend(v.box, emScrollCaret, 0, 0)
	}
}

func isDirty(t *tab) bool { return t.dirty }

func (t *tab) label() string {
	n := "mdlite"
	if t.path != "" {
		n = filepath.Base(t.path)
	}
	return n
}

func marked(name string, dirty bool) string {
	if dirty {
		return "• " + strings.TrimSpace(name)
	}
	return name
}
