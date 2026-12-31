package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unsafe"
)

func TestMouse(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "đầu **đậm** cuối\n\n- một\n- hai\n\n|a|b|\n|-|-|\n|x|y|\n\n[web](https://a.vn/?q=1) [neo](#đích) [md](a.md) [exe](a.exe) [mất](khong-co.md) [lạ](ms-msdt:abc)\n\n"+
		strings.Repeat("dài\n\n", 100)+"# Đích\n\n"+strings.Repeat("dài\n\n", 100))
	os.WriteFile(filepath.Join(filepath.Dir(b.path), "a.exe"), nil, 0o644)

	// bôi đen từ khối đầu tới giữa bảng rồi chép
	x, y := b.find("đầu")
	b.send(wmLDown, 1, at(0, y))
	x2, y2 := b.find("y")
	b.send(wmMouseMove, 1, at(x2+20, y2))
	b.send(wmLUp, 0, at(x2+20, y2))
	if got, want := b.selected(), "đầu đậm cuối\r\n\r\n• một\r\n• hai\r\n\r\na\tb\r\nx\ty"; got != want {
		t.Errorf("chép ra %q\ncần %q", got, want)
	}
	b.send(wmLDouble, 1, at(x, y))
	if got := b.selected(); got != "đầu" {
		t.Errorf("bấm đúp ra %q", got)
	}
	// bôi đen mà điểm thả nằm trên link thì không mở link
	b.send(wmLDown, 1, at(x, y))
	x, y = b.find("web")
	b.send(wmMouseMove, 1, at(x, y))
	b.send(wmLUp, 0, at(x, y))
	b.click("lạ")
	b.click("mất")
	if len(b.opened) != 0 {
		t.Errorf("mở nhầm %q", b.opened)
	}
	b.click("web")
	b.click("md")
	b.click("exe")
	dir := filepath.Dir(b.path)
	want := []string{"https://a.vn/?q=1 ", `explorer.exe /select,"` + filepath.Join(dir, "a.exe") + `"`}
	if fmt.Sprint(b.opened) != fmt.Sprint(want) {
		t.Errorf("mở %q\ncần %q", b.opened, want)
	}
	b.send(wmMouseMove, 0, at(x, y))
	var title [100]uint16
	n := user("GetWindowTextW", b.hwnd, uintptr(unsafe.Pointer(&title)), 100)
	if s := string(utf16.Decode(title[:n])); s != "a.md   https://a.vn/?q=1" {
		t.Errorf("tiêu đề khi trỏ vào link: %q", s)
	}
	b.click("neo")
	if k := b.doc.blocks[b.top]; k.kind != heading || b.off < 0 {
		t.Errorf("link neo tới khối %d %v", b.top, k.kind)
	}
}

func TestFind(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "Kim ở đây\n\n"+strings.Repeat("rơm\n\n", 200)+"cây KIM và ĐƯỜNG\n\n"+strings.Repeat("rơm\n\n", 200))
	b.openFind()
	b.waitFind()
	type_ := func(s string) { user("SetWindowTextW", b.edit, uintptr(wstr(s))); b.pump(0) }
	if ime := func(h uintptr) uintptr { return call(imm32, "ImmGetDefaultIMEWnd", h) }; ime(b.edit) == 0 || ime(b.hwnd) != 0 {
		t.Errorf("bộ gõ: ô tìm %x, cửa sổ đọc %x; cần có ở ô tìm và không có ở cửa sổ đọc", ime(b.edit), ime(b.hwnd))
	}
	for _, c := range "Kím" { // gõ thật vào ô, qua vòng lặp của luồng riêng
		user("PostMessageW", b.edit, 0x102 /*CHAR*/, uintptr(c), 0)
	}
	user("PostMessageW", b.edit, wmKeyDown, vkReturn, 0)
	b.until(func() bool { return utf(b.query) == "kím" })
	if s := utf(b.query); s != "kím" {
		t.Errorf("gõ vào ô tìm ra %q", s)
	}
	type_("kim")
	if b.findCount() != "1/2" || b.top != 0 {
		t.Errorf("tìm kim: %s, khối %d", b.findCount(), b.top)
	}
	b.onKey(key{vk: vkReturn})
	if _, y := b.find("KIM"); b.findCount() != "2/2" || y < 0 || y > b.h {
		t.Errorf("Enter không tới chỗ thứ hai: %s y=%d", b.findCount(), y)
	}
	b.onKey(key{vk: vkReturn})
	if b.findCount() != "1/2" || b.top != 0 {
		t.Errorf("Enter không quay vòng: %s", b.findCount())
	}
	type_("đường")
	if b.findCount() != "1/1" {
		t.Errorf("chữ hoa có dấu: %s", b.findCount())
	}
	type_("không có")
	b.onKey(key{vk: vkReturn})
	if b.findCount() != "0" {
		t.Errorf("không có: %s", b.findCount())
	}
	type_("đường")
	b.onKey(key{vk: vkEscape})
	if b.finding() || b.selected() != "ĐƯỜNG" {
		t.Errorf("Esc: còn mở %v, bôi đen %q", b.finding(), b.selected())
	}
}

// Đang đọc dở mà file đổi, cửa sổ đổi cỡ hay phóng chữ thì vẫn phải ở đúng đoạn đó.
func TestKeepPlace(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	var parts []string
	for i := range 300 {
		parts = append(parts, fmt.Sprintf("Đoạn %d %s", i, strings.Repeat("chữ cho dài ra ", i%40)))
	}
	b := newBench(t, strings.Join(parts, "\n\n"))
	b.scrollTo(4000)
	b.pump(200 * time.Millisecond)
	head := func() string { return strings.Join(strings.Fields(utf(b.doc.blocks[b.top].text))[:2], " ") }
	was := head()
	save := func(p []string) {
		b.Helper()
		os.WriteFile(b.path, []byte(strings.Join(p, "\n\n")), 0o644)
		n := len(b.doc.blocks)
		for end := time.Now().Add(4 * time.Second); len(b.doc.blocks) == n; b.pump(20 * time.Millisecond) {
			if time.Now().After(end) {
				b.Fatal("file đổi mà không tự nạp lại")
			}
		}
		if head() != was {
			b.Errorf("nạp lại xong nhảy từ %s sang %s", was, head())
		}
	}
	save(append([]string{"# Mới", "thêm ở đầu"}, parts...))
	save(append(append([]string{"# Mới", "thêm ở đầu"}, parts...), "thêm ở cuối"))
	user("SetWindowPos", b.hwnd, 0, 0, 0, 500, 700, 2)
	b.pump(300 * time.Millisecond)
	if head() != was {
		t.Errorf("đổi cỡ xong nhảy từ %s sang %s", was, head())
	}
	b.setZoom(1.5)
	b.pump(300 * time.Millisecond)
	if head() != was {
		t.Errorf("phóng chữ xong nhảy từ %s sang %s", was, head())
	}
	os.Remove(b.path)
	b.pump(time.Second)
	if head() != was {
		t.Error("xoá file thì mất luôn nội dung đang đọc")
	}
}

// Cuộn lung tung thì vị trí luôn hợp lệ, và hai đầu tới được.
func TestScroll(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	src, _ := os.ReadFile("testdata/mau.md")
	b := newBench(t, strings.Repeat(string(src)+"\n\n", 15))
	r := rand.New(rand.NewSource(1))
	check := func(what string) {
		y := -b.off
		for i := b.top; i < len(b.doc.blocks); i++ {
			y += b.doc.blocks[i].lay.h
		}
		if b.off < 0 || b.off > 0 && b.off >= b.doc.blocks[b.top].lay.h || b.top > len(b.doc.blocks)-30 && y+b.r.px(bottomPad) < b.h {
			t.Fatalf("%s: khối %d lệch %d (cao %d), đáy %d/%d", what, b.top, b.off, b.doc.blocks[b.top].lay.h, y, b.h)
		}
	}
	b.pump(0)
	handles := user("GetGuiResources", ^uintptr(0), 0)
	for i := range 300 {
		switch r.Intn(5) {
		case 0:
			b.scrollBy(int32(r.Intn(6000) - 3000))
		case 1:
			b.scrollTo(int32(r.Intn(30000)))
		case 2:
			b.scrollEnd()
		case 3:
			user("SetWindowPos", b.hwnd, 0, 0, 0, uintptr(300+r.Intn(900)), uintptr(200+r.Intn(800)), 2)
		case 4:
			b.setZoom(0.5 + r.Float64()*2)
		}
		if i%10 == 0 {
			b.pump(0)
		}
		check(fmt.Sprint("bước ", i))
	}
	b.scrollTo(0)
	if b.top != 0 || b.off != 0 {
		t.Error("không về được đầu")
	}
	b.scrollEnd()
	end, off := b.top, b.off
	b.scrollBy(5000)
	if b.top != end || b.off != off {
		t.Error("cuối trang chưa phải là cuối")
	}
	b.setZoom(1)
	b.pump(50 * time.Millisecond)
	if now := user("GetGuiResources", ^uintptr(0), 0); now > handles+20 {
		t.Errorf("rò GDI: từ %d lên %d handle", handles, now)
	}
}

func TestErrors(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "")
	b.pump(20 * time.Millisecond)
	for _, vk := range []uintptr{vkDown, vkEnd, vkHome, vkNext} {
		b.onKey(key{vk: vk})
	}
	b.send(wmLDown, 1, at(50, 50))
	b.send(wmLUp, 0, at(50, 50))
	b.openFile(filepath.Join(t.TempDir(), "không có.md"))
	if s := utf(b.doc.blocks[0].text); !strings.HasPrefix(s, "Không mở được") {
		t.Errorf("file không có: %q", s)
	}
	b.openFile(t.TempDir()) // thư mục
	b.pump(20 * time.Millisecond)
}

func utf(t []uint16) string { return string(utf16.Decode(t)) }

func TestFit(t *testing.T) {
	for _, c := range []struct{ least, want, room, out []int32 }{
		{[]int32{10, 10}, []int32{50, 40}, []int32{100}, []int32{50, 40}},
		{[]int32{20, 20}, []int32{20, 200}, []int32{100}, []int32{20, 80}},
		{[]int32{100, 300}, []int32{100, 300}, []int32{200}, []int32{50, 150}},
	} {
		if got := fit(c.least, c.want, c.room[0]); fmt.Sprint(got) != fmt.Sprint(c.out) {
			t.Errorf("%v ra %v", c, got)
		}
	}
}

func TestChooseAndPicture(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "![ảnh nhỏ](anh.png)\n\nchữ")
	pic := func() bool { return len(b.pics) == 1 && b.pics[0].handle != 0 }
	for end := time.Now().Add(3 * time.Second); !pic() && time.Now().Before(end); b.pump(5 * time.Millisecond) {
	}
	if !pic() || b.pics[0].w != 240 {
		t.Error("ảnh không lên")
	}
	other := filepath.Join(t.TempDir(), "khác.md")
	os.WriteFile(other, []byte("file khác"), 0o644)
	answer := ""
	askFile = func(uintptr) string { return answer }
	b.onKey(key{vk: 'O', ctrl: true})
	b.pump(50 * time.Millisecond)
	if utf(b.doc.blocks[len(b.doc.blocks)-1].text) != "chữ" || b.choosing {
		t.Error("bấm Huỷ mà tài liệu đổi, hoặc không mở lại được hộp chọn")
	}
	answer = other
	b.onKey(key{vk: 'O', ctrl: true})
	b.pump(50 * time.Millisecond)
	if b.path != other || utf(b.doc.blocks[0].text) != "file khác" || len(b.pics) != 0 {
		t.Errorf("chọn file: đang mở %s", b.path)
	}
}
