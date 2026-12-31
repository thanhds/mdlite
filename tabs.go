package main

// Tab: mọi file mở ra đều vào chung một cửa sổ. Chỉ có một file thì không có thanh tab.

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// tab là một file đang mở cùng chỗ đang đọc của nó. view nhúng tab đang hiện.
type tab struct {
	source
	outline
	doc        doc
	path       string
	read, seen stamp // bản đang hiện, và lần nhìn file gần nhất
	hint       bool  // đang hiện lời nhắn thay cho tài liệu: bấm vào là chọn file
	failed     bool  // không đọc được file, đang hiện lời báo lỗi
	fonts      int   // thế hệ font lúc dàn; khác ruler.gen thì phải dàn lại vì font cũ đã xoá
	top        int
	off        int32
	idle       int
	a, b       pos // đầu cố định và đầu đang kéo của vùng bôi đen
	pics       []*bitmap
}

func (t *tab) dropPics() {
	for _, p := range t.pics {
		p.free()
	}
	t.pics = nil
}

const (
	stripHeight = 34
	tabMax      = 220
	closeSize   = 26
)

// openFile hiện file trong tab: tab đang có sẵn file đó, hoặc tab mới ngay sau tab đang xem.
func (v *view) openFile(path string) {
	for _, t := range v.tabs {
		if strings.EqualFold(t.path, path) {
			v.activate(t)
			return
		}
	}
	d, s, err := load(path)
	v.addTab(path, d, s, err)
}

func (v *view) addTab(path string, d doc, s stamp, err error) {
	v.lastID++
	t := &tab{path: path, source: source{id: v.lastID}}
	if v.tab != nil && v.hint {
		v.tabs[slices.Index(v.tabs, v.tab)] = t
	} else {
		v.tabs = slices.Insert(v.tabs, slices.Index(v.tabs, v.tab)+1, t)
	}
	v.leave()
	v.tab = t
	v.show(d, s, err)
}

// leave dọn những gì chỉ có nghĩa với tab đang hiện, trước khi đổi sang tab khác.
func (v *view) leave() {
	if v.dragging {
		user("ReleaseCapture")
	}
	v.hover, v.pressed, v.dragging = 0, 0, false
	if v.tab != nil {
		if v.editing {
			user("ShowWindow", v.box, 0)
		}
		v.dropPics() // giải nén lại khi quay về, đỡ giữ ảnh của tab không ai nhìn
	}
}

func (v *view) activate(t *tab) {
	if t == v.tab {
		return
	}
	v.leave()
	v.tab = t
	if s, err := fileStamp(t.path); err == nil && s != t.read && !t.dirty { // lúc nằm sau thì không ai để ý file có đổi không
		v.refresh()
	}
	if t.fonts != v.r.gen {
		v.rescale()
	} else {
		v.resized()
	}
	if v.editing {
		user("ShowWindow", v.box, 5)
		if !v.finding() {
			user("SetFocus", v.box)
		}
	} else if !v.finding() {
		user("SetFocus", v.hwnd)
	}
	v.setTitle()
	if v.query != nil {
		v.search(v.query, false)
	}
}

func (v *view) closeTab(i int) {
	if len(v.tabs) == 1 {
		user("PostMessageW", v.hwnd, wmClose, 0, 0)
		return
	}
	t := v.tabs[i]
	if !v.mayClose(t) {
		return
	}
	if i = slices.Index(v.tabs, t); i < 0 || len(v.tabs) == 1 { // trong lúc hỏi thì tab khác có thể đã mở thêm hay đóng đi
		return
	}
	if t.editing {
		user("ShowWindow", t.box, 0)
	}
	t.closeBox()
	v.heavy = v.heavy || t.read.size > 256<<10
	v.tabs = slices.Delete(v.tabs, i, i+1)
	v.tabHover = -1
	if t == v.tab {
		v.activate(v.tabs[min(i, len(v.tabs)-1)])
	} else {
		v.resized()
	}
}

// stepTab sang tab kế, quay vòng.
func (v *view) stepTab(d int) {
	n := len(v.tabs)
	v.activate(v.tabs[(slices.Index(v.tabs, v.tab)+d+n)%n])
}

// resized dàn lại theo cỡ cửa sổ hiện tại, thanh tab hiện hay ẩn cũng là đổi cỡ.
func (v *view) resized() {
	v.measureWindow()
	v.placeFind()
	v.scrollBy(0)
}

// labels là tên hiện trên tab: tên file, kèm thư mục khi có hai file trùng tên.
func (v *view) labels() []string {
	count := map[string]int{}
	for _, t := range v.tabs {
		count[strings.ToLower(filepath.Base(t.path))]++
	}
	out := make([]string, len(v.tabs))
	for i, t := range v.tabs {
		out[i] = t.label()
		if count[strings.ToLower(out[i])] > 1 {
			out[i] = filepath.Base(filepath.Dir(t.path)) + "/" + out[i]
		}
		out[i] = marked(out[i], t.dirty)
	}
	return out
}

func (v *view) tabFont() *font { return v.r.font(fontKey{px: v.r.ui(v, 13), weight: 400}) }

// tabEdges trả mép trái của từng tab rồi mép phải của tab cuối.
func (v *view) tabEdges(labels []string) []int32 {
	least, want := make([]int32, len(labels)), make([]int32, len(labels))
	for i, s := range labels {
		want[i] = min(v.r.width(v.tabFont(), utf16.Encode([]rune(s)))+v.r.ui(v, 14+closeSize), v.r.ui(v, tabMax))
		least[i] = min(want[i], v.r.ui(v, 60))
	}
	edges := []int32{0}
	for _, w := range fit(least, want, v.w) {
		edges = append(edges, edges[len(edges)-1]+w)
	}
	return edges
}

func (v *view) paintTabs(dc uintptr) {
	if v.strip == 0 {
		return
	}
	fill(dc, rect{0, 0, v.w, v.strip}, v.c.bg)
	fill(dc, rect{0, v.strip - 1, v.w, v.strip}, v.c.line)
	labels := v.labels()
	edges := v.tabEdges(labels)
	gdi("SelectObject", dc, v.tabFont().handle)
	pad := v.r.ui(v, 14)
	for i, s := range labels {
		c, end := v.c.dim, edges[i+1]-v.r.ui(v, 6)
		if v.tabs[i] == v.tab {
			c = v.c.bright
			fill(dc, rect{edges[i], 0, edges[i+1], v.strip}, v.c.panel)
		}
		gdi("SetTextColor", dc, uintptr(c))
		if i == v.tabHover && v.closable(edges, i) {
			end = edges[i+1] - v.r.ui(v, closeSize)
			x := rect{end, 0, edges[i+1], v.strip}
			user("DrawTextW", dc, uintptr(wstr("×")), ^uintptr(0), uintptr(unsafe.Pointer(&x)), 0x1|0x4|0x20 /*CENTER | VCENTER | SINGLELINE*/)
		}
		r := rect{edges[i] + min(pad, (edges[i+1]-edges[i])/6), 0, end, v.strip}
		user("DrawTextW", dc, uintptr(wstr(s)), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x4|0x20|0x800|0x8000 /*VCENTER | SINGLELINE | NOPREFIX | END_ELLIPSIS*/)
	}
}

func (v *view) closable(edges []int32, i int) bool { return edges[i+1]-edges[i] >= v.r.ui(v, 56) }

// onTabs xử lý chuột trên thanh tab.
func (v *view) onTabs(msg uint32, x int32) {
	edges, at := v.tabEdges(v.labels()), -1
	for i := range v.tabs {
		if x >= edges[i] && x < edges[i+1] {
			at = i
		}
	}
	setCursor(arrowCursor)
	if msg == wmMouseMove {
		if at != v.tabHover || v.hover != 0 {
			v.tabHover, v.hover = at, 0
			v.setTitle()
			user("InvalidateRect", v.hwnd, 0, 0)
		}
		return
	}
	if at < 0 {
		return
	}
	switch msg {
	case wmLDown, wmLDouble:
		if v.closable(edges, at) && at == v.tabHover && x >= edges[at+1]-v.r.ui(v, closeSize) {
			v.closeTab(at)
		} else {
			v.activate(v.tabs[at])
		}
	case wmMUp:
		v.closeTab(at)
	}
}

// ---- một cửa sổ cho mọi lần mở ----

type copyData struct {
	kind uintptr
	size uint32
	data unsafe.Pointer
}

// handOver giao file cho cửa sổ mdlite đang chạy. false nghĩa là chưa có cửa sổ nào nhận, tiến trình này phải tự mở.
func handOver(path string) bool {
	var desk [100]uint16
	var n uint32
	user("GetUserObjectInformationW", user("GetThreadDesktop", uintptr(windows.GetCurrentThreadId())), 2 /*NAME*/, uintptr(unsafe.Pointer(&desk)), 200, uintptr(unsafe.Pointer(&n)))
	lock, err := windows.CreateMutex(nil, false, utf16p(`Local\`+className+"-"+windows.UTF16ToString(desk[:])))
	if lock == 0 || err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return false
	}
	// Chọn nhiều file rồi Enter thì nhiều tiến trình cùng khởi động: một cái giữ được khoá và mở cửa sổ, các cái kia chờ cửa sổ đó.
	// Khoá giữ tới hết đời tiến trình.
	for end, wait := time.Now().Add(3*time.Second), uint32(0); time.Now().Before(end); wait = 10 {
		if ev, err := windows.WaitForSingleObject(lock, wait); err != nil || ev == windows.WAIT_OBJECT_0 || ev == windows.WAIT_ABANDONED {
			return false
		}
		if h := user("FindWindowW", uintptr(wstr(className)), 0); h != 0 {
			return send(h, path)
		}
	}
	return false
}

func send(h uintptr, path string) bool {
	var pid uint32
	windows.GetWindowThreadProcessId(windows.HWND(h), &pid)
	user("AllowSetForegroundWindow", uintptr(pid)) // Explorer vừa cho tiến trình này quyền lên trước; nhường lại
	u := utf16.Encode([]rune(path + "\x00"))
	c := copyData{1, uint32(2 * len(u)), unsafe.Pointer(&u[0])}
	var took uintptr
	user("SendMessageTimeoutW", h, wmCopyData, 0, uintptr(unsafe.Pointer(&c)), 2 /*ABORTIFHUNG*/, 5000, uintptr(unsafe.Pointer(&took)))
	return took == 1
}

// receive nhận file mà handOver của một tiến trình khác gửi sang.
func (v *view) receive(lp uintptr) uintptr {
	c := *(**copyData)(unsafe.Pointer(&lp))
	if c.kind != 1 || c.size < 2 || c.size > 1<<16 {
		return 0
	}
	path := windows.UTF16ToString(unsafe.Slice((*uint16)(c.data), c.size/2))
	user("ReplyMessage", 1) // cho tiến trình kia thoát ngay, không phải chờ đọc file
	if filepath.IsAbs(path) {
		v.openFile(path)
	}
	if user("IsIconic", v.hwnd) != 0 {
		user("ShowWindow", v.hwnd, 9 /*RESTORE*/)
	}
	user("SetForegroundWindow", v.hwnd)
	return 1
}
