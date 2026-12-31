package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestMerge(t *testing.T) {
	for _, c := range [][3]string{
		{"a\r\nb\nc\r\n", "a\rb\rc\r", "a\r\nb\nc\r\n"},              // không sửa: xuống dòng lẫn lộn vẫn y nguyên
		{"a\r\nb\nc\r\nd\r\n", "a\rb\rX\rd\r", "a\r\nb\nX\r\nd\r\n"}, // chỉ dòng sửa đổi theo số đông
		{"a\nb", "a\rb\rc", "a\nb\nc"},                               // thêm sau dòng cuối
		{"a\r\nb\r\n", "a\rnew\rb\r", "a\r\nnew\r\nb\r\n"},
		{"a\nb\n", "a\rb", "a\nb"}, // bỏ dòng trống cuối
		{"", "x\ry", "x\ny"},
		{"a\nb\nc\n", "", ""},
		{"a\n", "a\ra\ra\r", "a\na\na\n"},
	} {
		if got := merge(c[0], c[1]); got != c[2] {
			t.Errorf("merge(%q, %q) = %q, cần %q", c[0], c[1], got, c[2])
		}
	}
}

func FuzzMerge(f *testing.F) {
	f.Add("a\r\nb\nc\rd", "a\rx\rd")
	f.Fuzz(func(t *testing.T, orig, box string) {
		if got := merge(orig, boxForm(orig)); got != orig {
			t.Fatalf("không sửa gì mà %q thành %q", orig, got)
		}
		box = strings.ReplaceAll(box, "\n", "")
		if got := boxForm(merge(orig, box)); got != box {
			t.Fatalf("gõ %q lưu thành %q", box, got)
		}
	})
}

func TestLines(t *testing.T) {
	src := "---\na: 1\n---\n\n# Một\n\nđoạn\ndài\n\n- x\n- y\n\n```\ncode\n```\n\n|a|\n|-|\n|b|\n\n---\n\ncuối"
	d := parse([]byte(src), "")
	var got []int32
	for _, k := range d.blocks {
		got = append(got, k.line)
	}
	want := []int32{0, 4, 6, 9, 10, 12, 16, 16, 22}
	for i := range want {
		if len(got) != len(want) || got[i] != want[i] && d.blocks[i].kind != rule {
			t.Fatalf("dòng %v, cần %v", got, want)
		}
	}
}

func (b *bench) openSource() {
	b.Helper()
	b.onKey(key{vk: 'E', ctrl: true})
	for end := time.Now().Add(4 * time.Second); !b.editing; b.pump(5 * time.Millisecond) {
		if time.Now().After(end) {
			b.Fatal("không vào được chế độ sửa")
		}
	}
}

func (b *bench) insert(at int32, s string) {
	b.boxSelect(at, at)
	boxSend(b.box, emReplaceSel, 1, uintptr(wstr(s)))
	b.pump(0)
}

func (b *bench) disk() string { s, _ := os.ReadFile(b.path); return string(s) }

func TestEdit(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	var asked []string
	answer := uintptr(answerCancel)
	question := func(what, part string) {
		t.Helper()
		if len(asked) != 1 || !strings.Contains(asked[0], part) {
			t.Errorf("%s: đã hỏi %q, cần một câu có %q", what, asked, part)
		}
		asked = nil
	}
	quiet := func(what string) {
		t.Helper()
		if len(asked) != 0 {
			t.Errorf("%s mà lại hỏi %q", what, asked)
			asked = nil
		}
	}

	src := "# Đầu\r\n\r\nmột\nhai\r\n"
	b := newBench(t, src)
	ask = func(_ uintptr, s string, _ uintptr) uintptr { asked = append(asked, s); return answer }
	b.openSource()
	b.onKey(key{vk: 'S', ctrl: true})
	b.onKey(key{vk: vkEscape})
	if b.disk() != src || b.editing || b.box != 0 || len(b.tabs) != 1 {
		t.Errorf("mở ra rồi đóng lại: file %q, còn sửa %v", b.disk(), b.editing)
	}

	b.openSource()
	if b.dirty || b.title() != "a.md" {
		t.Errorf("vừa mở mã nguồn đã coi như đã sửa: %q", b.title())
	}
	b.insert(0, "mới ")
	if !b.dirty || b.title() != "• a.md" {
		t.Errorf("gõ xong: dirty %v, tiêu đề %q", b.dirty, b.title())
	}
	b.onKey(key{vk: 'E', ctrl: true})
	if s := utf(b.doc.blocks[0].text); s != "mới # Đầu" || b.disk() != src {
		t.Errorf("về trang đọc thấy %q; file %q", s, b.disk())
	}
	b.onKey(key{vk: 'S', ctrl: true}) // lưu từ trang đọc
	if b.disk() != "mới "+src || b.dirty || b.title() != "a.md" {
		t.Errorf("lưu: %q dirty %v tiêu đề %q", b.disk(), b.dirty, b.title())
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(b.path), ".mdlite*"))
	if left != nil {
		t.Errorf("còn sót file tạm %q", left)
	}
	b.pump(time.Second) // lưu xong không được tự nạp lại chính mình
	b.openSource()
	boxSend(b.box, 0xC7 /*UNDO*/, 0, 0)
	b.pump(0)
	if !b.dirty || strings.HasPrefix(utf(b.boxText()), "mới") {
		t.Errorf("hoàn tác sau khi lưu: dirty %v, %q", b.dirty, utf(b.boxText()))
	}
	quiet("tới đây")

	// app khác ghi vào file trong lúc đang sửa dở
	time.Sleep(20 * time.Millisecond)
	os.WriteFile(b.path, []byte("của app khác"), 0o644)
	b.pump(1200 * time.Millisecond)
	if strings.Contains(utf(b.boxText()), "app khác") {
		t.Fatal("tự nạp lại đè mất chữ đang sửa")
	}
	answer = answerNo
	b.onKey(key{vk: 'S', ctrl: true})
	question("lưu đè", "vừa bị app khác sửa")
	if b.disk() != "của app khác" || !b.dirty {
		t.Errorf("không đồng ý mà vẫn ghi: %q", b.disk())
	}

	// đóng khi chưa lưu
	answer = answerCancel
	b.send(wmClose, 0, 0)
	question("đóng cửa sổ", "Lưu thay đổi")
	if user("IsWindow", b.hwnd) == 0 {
		t.Fatal("bấm Huỷ mà cửa sổ vẫn đóng")
	}
	if b.send(wmQueryEnd, 0, 0); user("SendMessageW", b.hwnd, wmQueryEnd, 0, 0) != 0 {
		t.Error("để Windows tắt máy khi chưa lưu")
	}
	other := b.write("khác.md", "yên")
	b.openFile(other)
	if b.state() != "• a.md [khác.md]" || user("IsWindowVisible", b.tabs[0].box) != 0 {
		t.Errorf("mở thêm khi đang sửa: %s", b.state())
	}
	b.openSource() // hai tab cùng sửa
	b.closeTab(1)
	quiet("đóng tab không sửa gì")
	b.pump(20 * time.Millisecond)
	if b.state() != "[• a.md]" || user("IsWindowVisible", b.box) == 0 {
		t.Errorf("về tab đang sửa: %s", b.state())
	}
	b.openFile(other)
	b.closeTab(0)
	question("đóng tab đang sửa", "Lưu thay đổi trong a.md")
	if len(b.tabs) != 2 {
		t.Error("bấm Huỷ mà tab vẫn đóng")
	}
	answer = answerNo
	b.closeTab(0)
	if question("bỏ thay đổi", "Lưu"); b.state() != "[khác.md]" {
		t.Errorf("bỏ thay đổi: %s", b.state())
	}

	// không sửa gì thì app khác đổi file là ô soạn đổi theo
	b.openSource()
	time.Sleep(20 * time.Millisecond)
	os.WriteFile(b.path, []byte("một\n\nhai"), 0o644)
	b.pump(1200 * time.Millisecond)
	if s := utf(b.boxText()); s != "một\r\rhai" || !b.editing || b.dirty {
		t.Errorf("tự nạp lại lúc đang mở mã nguồn: %q", s)
	}

	// file chỉ đọc: báo lỗi, giữ chữ, không đụng file
	b.insert(0, "x")
	p, _ := syscall.UTF16PtrFromString(b.path)
	syscall.SetFileAttributes(p, syscall.FILE_ATTRIBUTE_READONLY)
	b.onKey(key{vk: 'S', ctrl: true})
	question("file chỉ đọc", "chỉ đọc")
	if !b.dirty || b.disk() != "một\n\nhai" {
		t.Errorf("file chỉ đọc: dirty %v, file %q", b.dirty, b.disk())
	}
	syscall.SetFileAttributes(p, syscall.FILE_ATTRIBUTE_NORMAL)

	// file đang bị app khác giữ, không cho xoá hay tráo
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	b.onKey(key{vk: 'S', ctrl: true})
	syscall.CloseHandle(h)
	if quiet("file đang mở ở app khác"); b.disk() != "xmột\n\nhai" || b.dirty {
		t.Errorf("file đang mở ở app khác: %q", b.disk())
	}
	left, _ = filepath.Glob(filepath.Join(filepath.Dir(b.path), ".mdlite*"))
	if left != nil {
		t.Errorf("còn sót file tạm %q", left)
	}
}

// Nội dung nào không giữ được nguyên vẹn thì không cho sửa; giữ được thì lưu lại y nguyên phần không đụng tới.
func TestEditFidelity(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	said := ""
	b := newBench(t, "x")
	ask = func(_ uintptr, s string, _ uintptr) uintptr { said = s; return answerCancel }
	for name, s := range map[string]string{"rác": "a\xffb", "thay thế": "a\uFFFDb\xff", "điều khiển": "a\u2028b", "nul": "a\x00b"} {
		b.openFile(b.write(name+".md", s))
		said = ""
		b.onKey(key{vk: 'E', ctrl: true})
		for end := time.Now().Add(3 * time.Second); said == "" && time.Now().Before(end); b.pump(5 * time.Millisecond) {
		}
		if said == "" || b.editing || b.box != 0 {
			t.Errorf("%s: vẫn cho sửa (%q)", name, said)
		}
	}
	mau, _ := os.ReadFile("testdata/mau.md")
	for name, s := range map[string]string{
		"bom":   "\xEF\xBB\xBFa\r\nb",
		"le":    string(encodeText("Ố 👩‍💻\r\nb", utf16LE)),
		"be":    string(encodeText("Ố\nb", utf16BE)),
		"rtf":   "{\\rtf1 x}\n",
		"mẫu":   string(mau),
		"trống": "",
		"cuối":  "a\n\n\n",
	} {
		b.openFile(b.write(name+".md", s))
		b.openSource()
		b.insert(int32(len(b.boxText())), "Z")
		b.onKey(key{vk: 'S', ctrl: true})
		plain, enc := decodeText([]byte(s))
		if want := encodeText(plain+"Z", enc); !bytes.Equal([]byte(b.disk()), want) {
			t.Errorf("%s: %.80q\ncần %.80q", name, b.disk(), want)
		}
	}
}

func TestEditPlace(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	mau, _ := os.ReadFile("testdata/mau.md")
	b := newBench(t, strings.Repeat(string(mau)+"\n\n", 8))
	b.pump(100 * time.Millisecond)
	for _, y := range []int32{0, 700, 3000, 6000} {
		b.scrollTo(y)
		was := b.lineAtTop()
		b.openSource()
		mid := b.boxTop()
		b.onKey(key{vk: 'E', ctrl: true})
		b.pump(20 * time.Millisecond)
		if now := b.lineAtTop(); mid < was-1 || mid > was+1 || now < was-3 || now > was+3 {
			t.Errorf("cuộn %d: dòng %d, vào sửa %d, quay về %d", y, was, mid, now)
		}
	}
	b.scrollTo(700)
	b.openSource()
	b.pump(50 * time.Millisecond)
	b.shot("sua")

	// tìm trong mã nguồn: có cả ký hiệu markdown, đi tới lui
	b.openFind()
	b.waitFind()
	user("SetWindowTextW", b.edit, uintptr(wstr("## danh")))
	b.pump(0)
	if len(b.hits) != 8 {
		t.Errorf("tìm trong mã nguồn thấy %d chỗ: %q", len(b.hits), utf(b.query))
	}
	first := b.now
	b.onKey(key{vk: vkReturn})
	b.onKey(key{vk: vkF3})
	if b.now != (first+2)%8 {
		t.Errorf("Enter rồi F3: từ %d tới %d", first, b.now)
	}
	b.onKey(key{vk: vkReturn, shift: true})
	var s [2]int32
	boxSend(b.box, emGetSel, 0, uintptr(unsafe.Pointer(&s)))
	if b.now != (first+1)%8 || strings.ToLower(utf(b.boxText()[s[0]:s[1]])) != "## danh" {
		t.Errorf("Shift+Enter: %d, chọn %v", b.now, s)
	}
	b.pump(50 * time.Millisecond)
	b.shot("sua-tim")
	b.onKey(key{vk: vkEscape})
	b.setZoom(1.5)
	b.pump(50 * time.Millisecond)
	b.shot("sua-150")
	b.setZoom(1)

	big := b.write("to.md", strings.Repeat("một dòng chữ dài dài để đo\n", 40000))
	b.openFile(big)
	start := time.Now()
	b.openSource()
	t.Log("mở mã nguồn 1,4 MB:", time.Since(start))
	if d := time.Since(start); d > 5*time.Second { // lỗi cũ là cả phút; máy bận thì khoảng 1 giây
		t.Errorf("mở mã nguồn file to mất %v", d)
	}
	start = time.Now()
	b.theme(true) // từng treo cả phút ở đây
	b.theme(false)
	if d := time.Since(start); d > 5*time.Second { // lỗi cũ là cả phút; máy bận thì khoảng 1 giây
		t.Errorf("đổi sáng tối mất %v", d)
	}
	if b.dirty {
		t.Error("đổi màu mà coi như đã sửa")
	}
	b.insert(5, "Z")
	start = time.Now()
	b.onKey(key{vk: 'S', ctrl: true})
	t.Log("lưu:", time.Since(start))
	if b.dirty || time.Since(start) > 3*time.Second {
		t.Error("lưu file to không xong")
	}
}

// Gõ thật vào ô soạn, qua vòng lặp thông điệp của luồng riêng.
func TestEditTyping(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "cũ")
	b.openSource()
	if ime := func(h uintptr) uintptr { return call(imm32, "ImmGetDefaultIMEWnd", h) }; ime(b.box) == 0 || ime(b.hwnd) != 0 {
		t.Error("bộ gõ phải có ở ô soạn và không có ở cửa sổ đọc")
	}
	for _, c := range "Tiếng ẫ" {
		user("PostMessageW", b.box, 0x102 /*CHAR*/, uintptr(c), 0)
	}
	user("PostMessageW", b.box, wmKeyDown, vkReturn, 0)
	b.until(func() bool { return utf(b.boxText()) == "Tiếng ẫ\rcũ" && b.dirty })
	if s := utf(b.boxText()); s != "Tiếng ẫ\rcũ" || !b.dirty {
		t.Errorf("gõ ra %q, dirty %v", s, b.dirty)
	}
	user("PostMessageW", b.box, wmKeyDown, vkEscape, 0)
	b.until(func() bool { return !b.editing })
	if b.editing || len(b.tabs) != 1 || utf(b.doc.blocks[0].text) != "Tiếng ẫ cũ" {
		t.Errorf("Esc trong ô soạn: còn sửa %v, đọc thấy %q", b.editing, utf(b.doc.blocks[0].text))
	}
	for k, want := range map[key][2]bool{ // cửa sổ xử lý, ô soạn xử lý; không ai nhận thì phím bị bỏ
		{'S', true, false}: {true, false}, {'E', true, false}: {true, false}, {vkTab, true, false}: {true, true},
		{'V', true, false}: {false, true}, {vkLeft, true, true}: {false, true}, {vkControl, true, false}: {false, true},
		{'L', true, false}: {false, false}, {'I', true, false}: {false, false}, {'B', true, false}: {true, false}, {vkOemPlus, true, false}: {true, false},
	} {
		if got := [2]bool{k.inBox(), k.plainEditing()}; got != want {
			t.Errorf("Ctrl+%#x: %v, cần %v", k.vk, got, want)
		}
	}
}

// Mở đóng mã nguồn nhiều lần: từng có lỗi từ lần thứ năm trở đi thì lần nào cũng đứng 2 giây (xem typist).
func TestEditAgain(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "x")
	slow := 0 // máy bận thì lẻ tẻ một hai lần chậm; lỗi cũ thì từ lần thứ năm lần nào cũng chậm
	for i := range 12 {
		start := time.Now()
		b.openSource()
		if d := time.Since(start); d > time.Second {
			t.Logf("lần %d mở mã nguồn mất %v", i+1, d)
			if slow++; slow > 3 {
				t.Fatalf("lần %d mở mã nguồn mất %v, đã %d lần chậm", i+1, d, slow)
			}
		}
		b.onKey(key{vk: vkEscape})
		b.pump(20 * time.Millisecond)
		if b.box != 0 {
			t.Fatal("không sửa gì mà ô soạn còn giữ lại")
		}
	}
}
