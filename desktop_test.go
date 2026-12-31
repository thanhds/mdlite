package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const childEnv = "MDLITE_TEST_DESKTOP"

var (
	inChild  = os.Getenv(childEnv) != ""
	spawning sync.Mutex
	slots    = make(chan struct{}, 4) // nhiều hơn thì máy nghẽn, các test có đo thời gian hỏng oan
)

// onDesktop chạy lại đúng test này trong một tiến trình con trên desktop riêng, nên có cửa sổ thật mà không đụng tới màn hình
// người đang dùng máy. Trả true khi đang ở trong tiến trình con đó.
func onDesktop(t *testing.T) bool {
	t.Helper()
	if inChild {
		return true
	}
	t.Parallel() // mỗi tiến trình con có desktop riêng nên không đụng nhau
	slots <- struct{}{}
	defer func() { <-slots }()
	name := fmt.Sprintf("mdlite-test-%d-%s", os.Getpid(), t.Name())
	desk := user("CreateDesktopW", uintptr(wstr(name)), 0, 0, 0, 0x10000000, 0)
	if desk == 0 {
		t.Skip("máy không cho tạo desktop riêng")
	}
	defer user("CloseDesktop", desk)
	log, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	out := windows.Handle(log.Fd())
	si := windows.StartupInfo{Desktop: utf16p(`WinSta0\` + name), Flags: windows.STARTF_USESTDHANDLES, StdOutput: out, StdErr: out}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	spawning.Lock() // file log chỉ cho đúng tiến trình con này thừa kế, nếu không test khác giữ nó và không xoá được thư mục tạm
	os.Setenv(childEnv, "1")
	windows.SetHandleInformation(out, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	err = windows.CreateProcess(nil, utf16p(fmt.Sprintf(`"%s" -test.run=^%s$ -test.v -test.timeout=50s`, os.Args[0], t.Name())), nil, nil, true, 0, nil, nil, &si, &pi)
	windows.SetHandleInformation(out, windows.HANDLE_FLAG_INHERIT, 0)
	spawning.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	code := uint32(1)
	if ev, _ := windows.WaitForSingleObject(pi.Process, 55_000); ev == windows.WAIT_OBJECT_0 {
		windows.GetExitCodeProcess(pi.Process, &code)
	} else {
		windows.TerminateProcess(pi.Process, 1)
	}
	b, _ := os.ReadFile(log.Name())
	t.Logf("%s", b)
	if code != 0 {
		t.Fail()
	}
	return false
}

// bench là cửa sổ thật mở file thật; clipboard và việc mở app khác thay bằng bản giả.
type bench struct {
	*testing.T
	*view
	clip   string
	opened []string
}

func newBench(t *testing.T, src string) *bench {
	runtime.LockOSThread()
	b := &bench{T: t}
	settingsKey = fmt.Sprintf(`Software\mdlite-test-%d`, os.Getpid())
	enroll = false
	setClipboard = func(_ uintptr, s string) { b.clip = s }
	shellOpen = func(target, args string) { b.opened = append(b.opened, target+" "+args) }
	dir := t.TempDir()
	path := filepath.Join(dir, "a.md")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	m := image.NewNRGBA(image.Rect(0, 0, 240, 90))
	for i := range m.Pix {
		m.Pix[i] = uint8(i / 160)
	}
	m.Set(0, 0, color.NRGBA{})
	f, _ := os.Create(filepath.Join(dir, "anh.png"))
	png.Encode(f, m)
	f.Close()
	ask = func(_ uintptr, s string, _ uintptr) uintptr {
		t.Errorf("hộp hỏi không ai chờ: %s", s)
		return answerCancel
	}
	b.view = newView()
	d, s, err := load(path)
	b.addTab(path, d, s, err)
	b.present()
	b.pump(0)
	t.Cleanup(func() {
		registry.DeleteKey(registry.CURRENT_USER, settingsKey)
	})
	return b
}

// until chạy vòng lặp thông điệp tới khi ok trả true, tối đa 5 giây.
func (b *bench) until(ok func() bool) {
	for end := time.Now().Add(5 * time.Second); !ok() && time.Now().Before(end); b.pump(5 * time.Millisecond) {
	}
	b.pump(0)
}

// pump chạy vòng lặp thông điệp tới khi hết việc và đã qua d.
func (b *bench) pump(d time.Duration) {
	end := time.Now().Add(d)
	var m [6]uintptr
	for {
		if user("PeekMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1) != 0 {
			user("TranslateMessage", uintptr(unsafe.Pointer(&m)))
			user("DispatchMessageW", uintptr(unsafe.Pointer(&m)))
		} else if time.Now().After(end) {
			return
		} else {
			time.Sleep(time.Millisecond)
		}
	}
}

// shot chụp cửa sổ vào MDLITE_SHOT, nếu có đặt.
func (b *bench) shot(name string) {
	dir := os.Getenv("MDLITE_SHOT")
	if dir == "" {
		return
	}
	var r rect
	user("GetWindowRect", b.hwnd, uintptr(unsafe.Pointer(&r)))
	w, h := int(r.r-r.l), int(r.b-r.t)
	dc := user("GetDC", 0)
	mem, bmp := gdi("CreateCompatibleDC", dc), gdi("CreateCompatibleBitmap", dc, uintptr(w), uintptr(h))
	gdi("SelectObject", mem, bmp)
	user("PrintWindow", b.hwnd, mem, 2)
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	hdr := [10]uint32{40, uint32(w), uint32(-int32(h)), 1 | 32<<16}
	gdi("GetDIBits", mem, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&m.Pix[0])), uintptr(unsafe.Pointer(&hdr)), 0)
	for i := 0; i < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+2], m.Pix[i+3] = m.Pix[i+2], m.Pix[i], 255
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, m)
}

//go:uintptrescapes
func (b *bench) send(msg uint32, wp, lp uintptr) { user("SendMessageW", b.hwnd, uintptr(msg), wp, lp) }

// find trả vị trí trên màn hình của giữa đoạn chữ s.
func (b *bench) find(s string) (x, y int32) {
	b.Helper()
	by := -b.off
	for i := b.top; i < len(b.doc.blocks); i++ {
		k := &b.doc.blocks[i]
		l := b.ensure(i)
		for si := range l.segs {
			g := &l.segs[si]
			t := windows.UTF16ToString(k.text[g.from:g.to])
			if j := strings.Index(t, s); j >= 0 {
				from := g.from + int32(len(windows.StringToUTF16(t[:j]))) - 1
				to := from + int32(len(windows.StringToUTF16(s))) - 1
				return b.x0 + g.x + (b.r.xAt(k, g, from)+b.r.xAt(k, g, to))/2, b.strip + by + g.top + g.h/2
			}
		}
		by += l.h
	}
	b.Fatalf("không thấy %q trên màn hình", s)
	return
}

func at(x, y int32) uintptr { return uintptr(uint16(x)) | uintptr(uint16(y))<<16 }

func (b *bench) click(s string) {
	b.Helper()
	x, y := b.find(s)
	b.send(wmLDown, 1, at(x, y))
	b.send(wmLUp, 0, at(x, y))
}

func TestShots(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	src, err := os.ReadFile("testdata/mau.md")
	if err != nil {
		t.Fatal(err)
	}
	b := newBench(t, string(src))
	b.pump(100 * time.Millisecond)
	t.Log("dpi", b.dpi, "cỡ", b.w, b.h, "khối", len(b.doc.blocks))
	b.shot("toi-1")
	b.scrollEnd()
	b.pump(50 * time.Millisecond)
	b.shot("toi-2")
	b.scrollTo(0)
	b.theme(true)
	b.pump(50 * time.Millisecond)
	b.shot("sang")
	b.theme(false)
	b.openFind()
	b.waitFind()
	user("SetWindowTextW", b.edit, uintptr(wstr("mục")))
	b.pump(50 * time.Millisecond)
	b.shot("tim")
	b.closeFind()
	user("SetWindowPos", b.hwnd, 0, 0, 0, 420, 800, 2)
	b.pump(50 * time.Millisecond)
	b.scrollEnd()
	b.pump(50 * time.Millisecond)
	b.shot("hep")
	var r rect
	r.r, r.b = 1400, 1500
	b.send(wmDPIChanged, 144|144<<16, uintptr(unsafe.Pointer(&r)))
	b.scrollTo(0)
	b.pump(50 * time.Millisecond)
	b.shot("dpi150")
	b.addTab("", message("Kéo file vào đây, hoặc bấm để chọn"), stamp{}, nil)
	b.pump(50 * time.Millisecond)
	b.shot("trong")
}

func (b *bench) waitFind() {
	b.Helper()
	for end := time.Now().Add(3 * time.Second); !b.finding(); b.pump(5 * time.Millisecond) {
		if time.Now().After(end) {
			b.Fatal("ô tìm không hiện")
		}
	}
}
