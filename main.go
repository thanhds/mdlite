// mdlite: đọc file markdown. Xem docs/design.md.
package main

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func main() {
	runtime.LockOSThread()
	path := ""
	if len(os.Args) > 1 {
		path = os.Args[1]
		if p, err := filepath.Abs(path); err == nil {
			path = p
		}
	}
	if handOver(path) {
		return
	}
	type loaded struct {
		d   doc
		s   stamp
		err error
	}
	c := make(chan loaded, 1)
	go func() { // đọc file trong lúc Windows dựng cửa sổ
		if path == "" {
			c <- loaded{d: message("Kéo file vào đây, hoặc bấm để chọn")}
			return
		}
		d, s, err := load(path)
		c <- loaded{d, s, err}
	}()
	v := newView()
	l := <-c
	v.addTab(path, l.d, l.s, l.err)
	v.present()
	loop(func(uintptr, uint32, uintptr, uintptr) bool { return false })
}

var settingsKey = `Software\mdlite`

// newView tạo cửa sổ còn ẩn, cỡ như lần đóng trước.
func newView() *view {
	call(imm32, "ImmDisableIME", 0) // phải gọi trước cửa sổ đầu tiên; xem typist
	v := &view{r: newRuler(), zoom: 1, dpi: 96, tabHover: -1, sideHover: -1, tab: &tab{}, decoded: make(chan pixels, 1)}
	proc := windows.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
		if v.hwnd != 0 {
			if r, done := v.handle(uint32(msg), wp, lp); done {
				return r
			}
		}
		return user("DefWindowProcW", hwnd, msg, wp, lp)
	})
	inst := call(kernel32, "GetModuleHandleW", 0)
	icon := func(size uintptr) uintptr { return user("LoadImageW", inst, 3, 1, size, size, 0) }
	wc := struct {
		size, style         uint32
		proc                uintptr
		clsExtra, wndExtra  int32
		inst, icon, cur, bg uintptr
		menu, name          *uint16
		small               uintptr
	}{style: 8 /*DBLCLKS*/, proc: proc, inst: inst, icon: icon(32), small: icon(16), name: utf16p(className)}
	wc.size = uint32(unsafe.Sizeof(wc))
	user("RegisterClassExW", uintptr(unsafe.Pointer(&wc)))
	const auto = 0x80000000
	hwnd := user("CreateWindowExW", 0, uintptr(wstr(className)), 0, 0x00CF0000|0x02000000|0x00200000, /*OVERLAPPEDWINDOW | CLIPCHILDREN | VSCROLL*/
		auto, auto, auto, auto, 0, 0, inst, 0)
	v.dpi = max(float64(user("GetDpiForWindow", hwnd)), 96)

	w, h := uint64(1080), uint64(1040)
	if k, err := registry.OpenKey(registry.CURRENT_USER, settingsKey, registry.QUERY_VALUE); err == nil {
		get := func(name string, lo, hi, def uint64) uint64 {
			if n, _, err := k.GetIntegerValue(name); err == nil && n >= lo && n <= hi {
				return n
			}
			return def
		}
		w, h = get("Width", 200, 10000, w), get("Height", 150, 10000, h)
		v.zoom = float64(get("Zoom", 50, 300, 100)) / 100
		v.tocOffByUser = get("Outline", 0, 1, 1) == 0
		k.Close()
	}
	var r rect
	user("GetWindowRect", hwnd, uintptr(unsafe.Pointer(&r)))
	mi := struct {
		size       uint32
		full, work rect
		flags      uint32
	}{size: 40}
	user("GetMonitorInfoW", user("MonitorFromWindow", hwnd, 2), uintptr(unsafe.Pointer(&mi)))
	cw, ch := min(int32(float64(w)*v.dpi/96), mi.work.r-mi.work.l), min(int32(float64(h)*v.dpi/96), mi.work.b-mi.work.t)
	x, y := max(mi.work.l, min(r.l, mi.work.r-cw)), max(mi.work.t, min(r.t, mi.work.b-ch))
	user("SetWindowPos", hwnd, 0, uintptr(x), uintptr(y), uintptr(cw), uintptr(ch), 0x14)

	v.hwnd = hwnd
	if p, err := windows.GetProcAddressByOrdinal(windows.Handle(uxtheme.Handle()), 135); err == nil { // SetPreferredAppMode: cho thanh cuộn theo giao diện tối
		allowDark(p)
	}
	v.theme(isLight())
	call(shell32, "DragAcceptFiles", hwnd, 1)
	return v
}

func (v *view) present() {
	user("ShowWindow", v.hwnd, 5)
	user("UpdateWindow", v.hwnd)
	user("SetTimer", v.hwnd, timerWatch, 400, 0) // ponytail: nhìn giờ sửa file mỗi 0,4 giây; đổi sang ReadDirectoryChangesW nếu cần theo nhiều file
	user("SetTimer", v.hwnd, timerSettle, 700, 0)
}

// loop chạy vòng lặp thông điệp của luồng hiện tại. eat trả true thì thông điệp đó bỏ qua.
func loop(eat func(hwnd uintptr, msg uint32, wp, lp uintptr) bool) {
	var m struct {
		hwnd    uintptr
		msg     uint32
		wp, lp  uintptr
		time    uint32
		x, y    int32
		private uint32
	}
	for int32(user("GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
		if eat(m.hwnd, m.msg, m.wp, m.lp) {
			continue
		}
		user("TranslateMessage", uintptr(unsafe.Pointer(&m)))
		user("DispatchMessageW", uintptr(unsafe.Pointer(&m)))
	}
}

// remember lưu cỡ cửa sổ (theo dp) và mức phóng cho lần sau.
func (v *view) remember() {
	wp := struct {
		size, flags, show uint32
		min, max          [2]int32
		r                 rect
	}{size: 44}
	if user("GetWindowPlacement", v.hwnd, uintptr(unsafe.Pointer(&wp))) == 0 {
		return
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, settingsKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	k.SetDWordValue("Width", uint32(float64(wp.r.r-wp.r.l)*96/v.dpi+0.5))
	k.SetDWordValue("Height", uint32(float64(wp.r.b-wp.r.t)*96/v.dpi+0.5))
	k.SetDWordValue("Zoom", uint32(v.zoom*100+0.5))
	on := uint32(1)
	if v.tocOffByUser {
		on = 0
	}
	k.SetDWordValue("Outline", on)
}

// settle làm những việc không gấp, sau khi trang đã hiện.
func (v *view) settle() {
	if enroll {
		register()
	}
	if v.heavy { // file nhỏ thì chưa có gì để dọn, mà dọn lại tốn thêm gần 1 MB
		debug.FreeOSMemory()
		v.heavy = false
	}
}

var enroll = true // test thì không ghi vào danh sách "Open with"

// register ghi mdlite vào danh sách "Open with" cho file markdown. Chỉ ghi khi chỗ để exe thay đổi, và không tự nhận làm mặc định:
// việc đó Windows bắt người dùng tự chọn.
func register() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if k, err := registry.OpenKey(registry.CURRENT_USER, settingsKey, registry.QUERY_VALUE); err == nil {
		was, _, _ := k.GetStringValue("Exe")
		k.Close()
		if was == exe {
			return
		}
	}
	const id = "mdlite.markdown"
	caps := settingsKey + `\Capabilities`
	set := func(key, name, value string) bool {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
		if err != nil {
			return false
		}
		defer k.Close()
		return k.SetStringValue(name, value) == nil
	}
	ok := set(`Software\Classes\`+id, "", "Markdown") &&
		set(`Software\Classes\`+id+`\DefaultIcon`, "", `"`+exe+`",0`) &&
		set(`Software\Classes\`+id+`\shell\open\command`, "", `"`+exe+`" "%1"`) &&
		set(caps, "ApplicationName", "mdlite") &&
		set(caps, "ApplicationDescription", "Đọc file markdown") &&
		set(caps, "ApplicationIcon", `"`+exe+`",0`) &&
		set(`Software\RegisteredApplications`, "mdlite", caps)
	for _, ext := range []string{".md", ".markdown"} {
		ok = ok && set(`Software\Classes\`+ext+`\OpenWithProgids`, id, "") && set(caps+`\FileAssociations`, ext, id)
	}
	if ok {
		set(settingsKey, "Exe", exe)
		call(shell32, "SHChangeNotify", 0x8000000 /*ASSOCCHANGED*/, 0, 0, 0)
	}
}
