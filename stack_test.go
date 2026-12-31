package main

import (
	"runtime"
	"testing"
	"unsafe"
)

// askSelection hỏi vùng chọn ở độ sâu ngăn xếp cho trước.
//
//go:noinline
func askSelection(b *bench, depth int) [2]int32 {
	var pad [48]byte
	pad[depth%48] = 1
	if depth > 0 {
		s := askSelection(b, depth-1)
		runtime.KeepAlive(&pad)
		return s
	}
	var s [2]int32
	boxSend(b.box, emGetSel, 0, uintptr(unsafe.Pointer(&s)))
	return s
}

// Bộ dọn rác thu nhỏ ngăn xếp, rồi gọi ở mọi độ sâu: có những độ sâu mà ngăn xếp phải nới ra, tức là dời đi, ngay giữa lời gọi.
// Từng có lỗi là RichEdit khi đó ghi vào chỗ cũ, nên app thỉnh thoảng từ chối mở sửa một file bình thường.
func TestStack(t *testing.T) {
	if !onDesktop(t) {
		return
	}
	b := newBench(t, "một hai ba")
	b.openSource()
	b.boxSelect(1, 3)
	bad := 0
	for d := range 1500 {
		runtime.GC()
		if askSelection(b, d) != [2]int32{1, 3} {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("RichEdit trả lời vào nhầm chỗ %d trên 1500 lần", bad)
	}
}
