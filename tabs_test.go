package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func (b *bench) write(name, src string) string {
	b.Helper()
	p := filepath.Join(filepath.Dir(b.path), name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		b.Fatal(err)
	}
	return p
}

func (b *bench) title() string {
	var s [500]uint16
	return utf(s[:user("GetWindowTextW", b.hwnd, uintptr(unsafe.Pointer(&s)), 500)])
}

// state là các tab theo thứ tự, tab đang hiện nằm trong ngoặc.
func (b *bench) state() string {
	s := b.labels()
	for i, t := range b.tabs {
		if t == b.tab {
			s[i] = "[" + s[i] + "]"
		}
	}
	return strings.Join(s, " ")
}

func TestTabs(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	long := strings.Repeat("một đoạn chữ\n\n", 200)
	b := newBench(t, long)
	expect := func(what, want string) {
		t.Helper()
		b.pump(0)
		if got := b.state(); got != want {
			t.Errorf("%s: %s, cần %s", what, got, want)
		}
		if (b.strip > 0) != (len(b.tabs) > 1) {
			t.Errorf("%s: %d tab mà thanh tab cao %d", what, len(b.tabs), b.strip)
		}
		if _, h := clientSize(b.hwnd); h != b.h+b.strip {
			t.Errorf("%s: vùng đọc cao %d, thanh tab %d, cửa sổ %d", what, b.h, b.strip, h)
		}
	}
	a, r1, r2 := b.path, b.write("x/README.md", "chữ x"), b.write("y/readme.md", long)
	expect("một file", "[a.md]")
	b.scrollTo(1500)
	top, off := b.top, b.off
	b.openFile(r1)
	expect("mở thêm", "a.md [README.md]")
	b.openFile(r2)
	expect("trùng tên", "a.md x/README.md [y/readme.md]")
	b.shot("tab")
	b.openFile(strings.ToUpper(a))
	expect("mở lại file đang mở", "[a.md] x/README.md y/readme.md")
	if b.top != top || b.off != off {
		t.Errorf("quay lại tab thì nhảy từ %d+%d sang %d+%d", top, off, b.top, b.off)
	}
	b.onKey(key{vk: vkTab, ctrl: true, shift: true})
	expect("Ctrl+Shift+Tab", "a.md x/README.md [y/readme.md]")
	b.onKey(key{vk: vkTab, ctrl: true})
	expect("Ctrl+Tab quay vòng", "[a.md] x/README.md y/readme.md")
	b.onKey(key{vk: '2', ctrl: true})
	expect("Ctrl+2", "a.md [x/README.md] y/readme.md")

	// phóng chữ ở tab này thì tab kia cũng phải dàn lại, vì font cũ đã bị xoá
	b.setZoom(1.3)
	b.onKey(key{vk: '1', ctrl: true})
	if b.top != top {
		t.Errorf("phóng chữ xong đổi tab: khối %d (cần %d)", b.top, top)
	}
	alive := func(what string) {
		t.Helper()
		b.pump(0)
		for _, s := range b.doc.blocks[b.top].lay.segs {
			if b.r.fonts[fontKey{px: b.r.px(bodySize), weight: 400}] != s.font {
				t.Error(what + ": còn dùng font đã xoá")
			}
		}
	}
	alive("phóng chữ")
	b.onKey(key{vk: '3', ctrl: true})
	b.setZoom(2)
	b.setZoom(1.3) // về đúng tỉ lệ cũ, nhưng mọi font đã tạo lại
	b.onKey(key{vk: '1', ctrl: true})
	alive("phóng rồi thu lại")

	// chuột: trỏ, bấm, bấm dấu ×, bấm con lăn
	mid := func(i int) uintptr { e := b.tabEdges(b.labels()); return at((e[i]+e[i+1])/2, 10) }
	b.send(wmMouseMove, 0, mid(1))
	if b.title() != r1 {
		t.Errorf("trỏ vào tab thì tiêu đề là %q", b.title())
	}
	b.send(wmLDown, 1, mid(2))
	b.send(wmLUp, 0, mid(2))
	expect("bấm tab", "a.md x/README.md [y/readme.md]")
	b.send(wmMouseMove, 0, mid(1))
	b.shot("tab-tro")
	e := b.tabEdges(b.labels())
	b.send(wmLDown, 1, at(e[2]-5, 10))
	expect("bấm ×", "a.md [readme.md]")
	b.send(wmMUp, 0, mid(1))
	expect("bấm con lăn", "[a.md]")
	b.openFile(r1)

	// file ở tab nằm sau đổi, quay về phải thấy bản mới; ô tìm theo sang tab mới
	time.Sleep(20 * time.Millisecond)
	os.WriteFile(a, []byte("bản mới của a"), 0o644)
	b.openFind()
	b.waitFind()
	user("SetWindowTextW", b.edit, uintptr(wstr("mới")))
	b.pump(0)
	if b.findCount() != "0" {
		t.Errorf("tìm ở tab README: %s", b.findCount())
	}
	user("PostMessageW", b.edit, wmKeyDown, '1', 0) // không giữ Ctrl: chỉ là chữ số, không được đổi tab
	b.pump(30 * time.Millisecond)
	expect("gõ số trong ô tìm", "a.md [README.md]")
	b.onKey(key{vk: '1', ctrl: true})
	b.search(windowsText("mới"), true)
	if utf(b.doc.blocks[0].text) != "bản mới của a" || b.findCount() != "1/1" {
		t.Errorf("quay về tab đã đổi trên đĩa: %q, tìm thấy %s", utf(b.doc.blocks[0].text), b.findCount())
	}
	b.onKey(key{vk: vkEscape}) // đóng ô tìm trước, rồi mới tới tab
	expect("Esc lần một", "[a.md] README.md")
	b.onKey(key{vk: vkEscape})
	expect("Esc lần hai", "[README.md]")

	// nhiều tab hơn chỗ chứa
	for i := range 40 {
		b.openFile(b.write(fmt.Sprintf("nhiều/tài liệu số %d.md", i), "x"))
	}
	if e := b.tabEdges(b.labels()); e[len(e)-1] > b.w {
		t.Errorf("%d tab tràn ra ngoài: %d/%d", len(b.tabs), e[len(e)-1], b.w)
	}
	b.pump(0)
	b.shot("tab-nhieu")
}

func windowsText(s string) (u []uint16) {
	for _, r := range s {
		u = append(u, uint16(r))
	}
	return
}

// Tiến trình thứ hai phải giao file cho cửa sổ đang có rồi thoát, kể cả khi nó tới lúc cửa sổ đó chưa kịp mở.
func TestHandOver(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	runtime.LockOSThread()
	if handOver(`C:\đầu tiên.md`) {
		t.Fatal("chưa có cửa sổ nào mà đã giao được")
	}
	dir := t.TempDir()
	got := make(chan bool, 5)
	for i := range 5 {
		p := filepath.Join(dir, fmt.Sprintf("số %d.md", i))
		os.WriteFile(p, []byte("x"), 0o644)
		go func() {
			runtime.LockOSThread()
			got <- handOver(p)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	b := newBench(t, "a")
	for end := time.Now().Add(4 * time.Second); len(got) < 5 && time.Now().Before(end); b.pump(5 * time.Millisecond) {
	}
	for range 5 {
		if len(got) == 0 || !<-got {
			t.Fatal("không giao được file")
		}
	}
	if len(b.tabs) != 6 {
		t.Errorf("có %d tab, cần 6: %s", len(b.tabs), b.state())
	}
}
