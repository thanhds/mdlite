package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func (b *bench) toc() string {
	var o []string
	now := b.current()
	for i, e := range b.entries {
		s := strings.Repeat(">", int(e.level)) + e.text
		if i == now {
			s = "[" + s + "]"
		}
		o = append(o, s)
	}
	return strings.Join(o, " ")
}

func (b *bench) clickToc(i int) {
	y := b.strip + b.r.ui(b.view, sidePad) + int32(i)*b.r.ui(b.view, sideRow) - b.tocOff + 5
	b.send(wmMouseMove, 0, at(40, y))
	b.send(wmLDown, 1, at(40, y))
	b.send(wmLUp, 0, at(40, y))
	b.pump(0)
}

func TestOutline(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	fill := strings.Repeat("một đoạn chữ\n\n", 30)
	src := "## Mở đầu\n\n" + fill + "### Chi *tiết* `x`\n\n" + fill + "##### Sâu quá\n\n" + fill + "## Giữa\n\n" + fill + "## Cuối\n\nhết"
	b := newBench(t, src)
	expect := func(what, want string) {
		t.Helper()
		b.pump(0)
		if got := b.toc(); got != want {
			t.Errorf("%s: %s\ncần %s", what, got, want)
		}
	}
	expect("mới mở", "[Mở đầu] >Chi tiết x Giữa Cuối")
	if b.side == 0 || b.x0 < b.side || b.x0+b.colW > b.w {
		t.Fatalf("mục lục %d, chữ từ %d rộng %d, cửa sổ %d", b.side, b.x0, b.colW, b.w)
	}
	b.clickToc(1)
	expect("bấm mục hai", "Mở đầu [>Chi tiết x] Giữa Cuối")
	if _, y := b.find("Chi "); y > b.r.px(80) {
		t.Errorf("bấm xong tiêu đề nằm ở %d", y)
	}
	b.scrollBy(-40)
	expect("cuộn lên một chút", "Mở đầu [>Chi tiết x] Giữa Cuối")
	b.scrollBy(-400)
	expect("cuộn lên nữa", "[Mở đầu] >Chi tiết x Giữa Cuối")
	b.clickToc(3) // mục cuối không lên đầu màn hình được, vẫn phải sáng đúng nó
	expect("bấm mục cuối", "Mở đầu >Chi tiết x Giữa [Cuối]")
	b.scrollTo(0)
	expect("về đầu", "[Mở đầu] >Chi tiết x Giữa Cuối")

	// lúc đang sửa
	b.openSource()
	b.clickToc(2)
	b.pump(500 * time.Millisecond)
	expect("bấm lúc đang sửa", "Mở đầu >Chi tiết x [Giữa] Cuối")
	if got := strings.Split(utf(b.boxText()), "\r")[b.boxTop()]; got != "## Giữa" {
		t.Errorf("ô soạn tới dòng %q", got)
	}
	b.insert(0, "## Mới thêm\r\r")
	b.pump(600 * time.Millisecond)
	if got := b.toc(); !strings.Contains(got, "Mới thêm") || len(b.entries) != 5 {
		t.Errorf("gõ thêm tiêu đề: %s", got)
	}
	b.insert(0, "đẩy xuống\r\r") // bấm ngay khi mục lục chưa kịp dựng lại
	b.clickToc(3)
	if got := strings.Split(utf(b.boxText()), "\r")[b.boxTop()]; got != "## Giữa" {
		t.Errorf("mục lục cũ đưa tới dòng %q", got)
	}
	b.onKey(key{vk: vkEscape})
	b.pump(0)
	if got := b.toc(); !strings.Contains(got, "[Giữa]") {
		t.Errorf("về trang đọc: %s", got)
	}

	// ẩn, hiện
	was := b.colW
	b.onKey(key{vk: 'B', ctrl: true})
	if b.side != 0 || b.colW <= was {
		t.Errorf("Ctrl+B: mục lục %d, cột chữ %d rồi %d", b.side, was, b.colW)
	}
	b.remember()
	if v := newView(); !v.tocOffByUser {
		t.Error("tắt mục lục rồi mà lần sau lại hiện")
	}
}

func TestOutlineSpace(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	var s strings.Builder
	for i := range 80 {
		fmt.Fprintf(&s, "## Mục số %d có cái tên khá là dài để xem cắt chữ\n\nchữ\n\nchữ\n\nchữ\n\n", i)
	}
	b := newBench(t, s.String())
	b.clickToc(5)
	row := func(i int32) int32 {
		return b.strip + b.r.ui(b.view, sidePad) + i*b.r.ui(b.view, sideRow) - b.tocOff + 5
	}
	b.send(wmLDouble, 1, at(40, row(7)))
	if b.current() != 7 {
		t.Errorf("bấm nhanh sang mục khác: đang ở mục %d", b.current())
	}
	b.scrollEnd()
	b.pump(0)
	i := int32(b.current())
	if y := b.r.ui(b.view, sidePad) + i*b.r.ui(b.view, sideRow) - b.tocOff; y < 0 || y > b.h-b.r.ui(b.view, sideRow) {
		t.Errorf("mục đang đọc (%d) nằm ngoài tầm nhìn: %d/%d", i, y, b.h)
	}
	b.openFile(b.write("ngắn.md", "# Một\n\nkhông có mục khác"))
	if b.side != 0 {
		t.Error("một tiêu đề thì không cần mục lục")
	}
	b.openSource()
	x := b.x0
	b.insert(0, "# Thêm\r\r")
	b.pump(600 * time.Millisecond)
	if len(b.entries) != 2 || b.x0 != x || b.side != 0 {
		t.Errorf("gõ thêm tiêu đề thứ hai: %d mục, chữ dời từ %d sang %d", len(b.entries), x, b.x0)
	}
	b.onKey(key{vk: vkEscape})
	if b.side == 0 {
		t.Error("về trang đọc với hai tiêu đề mà mục lục chưa hiện")
	}
	b.dirty = false // bỏ thay đổi, khỏi hỏi lúc đóng
	b.stepTab(1)
	if b.side == 0 {
		t.Error("về tab dài mà mục lục không hiện lại")
	}
	user("SetWindowPos", b.hwnd, 0, 0, 0, 560, 600, 2)
	b.pump(0)
	if b.side != 0 {
		t.Errorf("cửa sổ rộng %d mà vẫn chừa mục lục", b.w)
	}
	mau, _ := os.ReadFile("testdata/mau.md")
	user("SetWindowPos", b.hwnd, 0, 0, 0, 1100, 900, 2)
	b.openFile(b.write("mẫu.md", string(mau)+"\n\n"+string(mau)))
	b.scrollBy(500)
	b.pump(50 * time.Millisecond)
	b.shot("mucluc")
	b.theme(true)
	b.openSource()
	b.pump(500 * time.Millisecond)
	b.shot("mucluc-sua")
}
