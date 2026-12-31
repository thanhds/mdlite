package main

// Gọi thẳng Win32, không cgo. Hàm được gọi bằng tên: user("ShowWindow", hwnd, 5).

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	uxtheme  = windows.NewLazySystemDLL("uxtheme.dll")
	comdlg32 = windows.NewLazySystemDLL("comdlg32.dll")
	imm32    = windows.NewLazySystemDLL("imm32.dll")
	usp10    = windows.NewLazySystemDLL("usp10.dll")

	procs sync.Map // tên hàm -> *windows.LazyProc
)

// uintptrescapes giữ cho thứ mà con trỏ đổi sang uintptr đang trỏ tới còn sống tới hết lời gọi.
//
//go:uintptrescapes
func call(dll *windows.LazyDLL, name string, a ...uintptr) uintptr {
	p, ok := procs.Load(name)
	if !ok {
		p, _ = procs.LoadOrStore(name, dll.NewProc(name))
	}
	r, _, _ := p.(*windows.LazyProc).Call(a...)
	return r
}

//go:uintptrescapes
func user(name string, a ...uintptr) uintptr { return call(user32, name, a...) }

//go:uintptrescapes
func gdi(name string, a ...uintptr) uintptr { return call(gdi32, name, a...) }

func utf16p(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil { // chuỗi có ký tự NUL
		p = new(uint16)
	}
	return p
}

// wstr chỉ dùng ngay trong danh sách đối số của call, user, gdi.
func wstr(s string) unsafe.Pointer { return unsafe.Pointer(utf16p(s)) }

// rect là RECT của Win32.
type rect struct{ l, t, r, b int32 }

// pointOf đọc toạ độ chuột trong lParam; toạ độ có thể âm.
func pointOf(lp uintptr) (x, y int32) { return int32(int16(lp)), int32(int16(lp >> 16)) }

func clientSize(hwnd uintptr) (w, h int32) {
	var r rect
	user("GetClientRect", hwnd, uintptr(unsafe.Pointer(&r)))
	return r.r, r.b
}

const (
	wmSetRedraw                                                                         = 0x0B
	wmCreate, wmDestroy, wmSize, wmSetFocus, wmPaint, wmClose, wmErase, wmSettingChange = 0x01, 0x02, 0x05, 0x07, 0x0F, 0x10, 0x14, 0x1A
	wmSetCursor, wmSetFont, wmKeyDown, wmCommand, wmTimer, wmVScroll                    = 0x20, 0x30, 0x100, 0x111, 0x113, 0x115
	wmCtlEdit, wmMouseMove, wmLDown, wmLUp, wmLDouble, wmRUp, wmWheel, wmCaptureLost    = 0x133, 0x200, 0x201, 0x202, 0x203, 0x205, 0x20A, 0x215
	wmMUp, wmMouseLeave, wmCopyData, wmQueryEnd                                         = 0x208, 0x2A3, 0x4A, 0x11
	wmDropFiles, wmDPIChanged, wmApp                                                    = 0x233, 0x2E0, 0x8000
	arrowCursor, textCursor, handCursor                                                 = 32512, 32513, 32649
	vkBack, vkTab, vkReturn, vkShift, vkControl, vkEscape, vkSpace                      = 0x08, 0x09, 0x0D, 0x10, 0x11, 0x1B, 0x20
	vkPrior, vkNext, vkEnd, vkHome, vkLeft, vkUp, vkRight, vkDown, vkF3                 = 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x72
	vkAdd, vkSubtract, vkOemPlus, vkOemMinus, vkNum0                                    = 0x6B, 0x6D, 0xBB, 0xBD, 0x60
)

func setCursor(id uintptr) { user("SetCursor", user("LoadCursorW", 0, id)) }

func held(vk uintptr) bool { return int16(user("GetKeyState", vk)) < 0 }

func fill(dc uintptr, r rect, color uint32) {
	gdi("SetDCBrushColor", dc, uintptr(color))
	user("FillRect", dc, uintptr(unsafe.Pointer(&r)), gdi("GetStockObject", 18 /*DC_BRUSH*/))
}

func dwmSet(hwnd, attr uintptr, v uint32) {
	call(dwmapi, "DwmSetWindowAttribute", hwnd, attr, uintptr(unsafe.Pointer(&v)), 4)
}

func allowDark(setPreferredAppMode uintptr) { syscall.SyscallN(setPreferredAppMode, 1 /*ALLOW_DARK*/) }
