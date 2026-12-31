package main

// Ảnh trên máy. Chỉ giữ bản đã thu về đúng cỡ hiển thị của những ảnh đang ở gần màn hình.

import (
	"bufio"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"sync"
	"sync/atomic"
	"unsafe"
)

const maxPixels = 64 << 20 // ảnh lớn hơn thì chỉ hiện chữ thay thế

var sizes = map[string][2]int{}

func openImage[T any](path string, f func(*bufio.Reader) (T, error)) (v T, err error) {
	h, err := os.Open(path)
	if err != nil {
		return v, err
	}
	defer h.Close()
	return f(bufio.NewReader(h))
}

// pictureSize đọc cỡ ảnh từ đầu file, 0 nếu không đọc được.
func pictureSize(path string) (w, h int) {
	s, ok := sizes[path]
	if !ok {
		c, err := openImage(path, func(r *bufio.Reader) (image.Config, error) { c, _, err := image.DecodeConfig(r); return c, err })
		if err == nil && c.Width > 0 && c.Height > 0 && c.Width <= maxPixels/c.Height {
			s = [2]int{c.Width, c.Height}
		}
		sizes[path] = s
	}
	return s[0], s[1]
}

type bitmap struct {
	path   string
	handle uintptr // 0 là chưa giải nén xong, hoặc ảnh hỏng
	w, h   int32
	used   bool
	gone   atomic.Bool // đã cuộn qua, khỏi giải nén nữa
}

// pixels là ảnh đã giải nén, dạng BGRX.
type pixels struct {
	b    *bitmap
	pix  []uint8
	w, h int
}

var decoding sync.Mutex // mỗi lúc một ảnh, để nhiều ảnh to không cùng chiếm bộ nhớ

// decode giải nén ảnh rồi đặt lên nền bg. Chạy ở luồng nền: ảnh to mất cả trăm mili giây, chữ không phải chờ nó.
func (b *bitmap) decode(bg uint32) (p pixels) {
	decoding.Lock()
	defer decoding.Unlock()
	p.b = b
	if b.gone.Load() {
		return
	}
	m, err := openImage(b.path, func(r *bufio.Reader) (image.Image, error) { m, _, err := image.Decode(r); return m, err })
	if err != nil || m.Bounds().Empty() {
		return
	}
	p.w, p.h = m.Bounds().Dx(), m.Bounds().Dy()
	stride := 4 * p.w
	switch m := m.(type) { // PNG thường gặp: dùng luôn mảng của nó, khỏi chép thêm một bản
	case *image.NRGBA:
		if m.Stride == stride {
			p.pix = m.Pix
			for i := 0; i < len(p.pix); i += 4 {
				if a := uint32(p.pix[i+3]); a != 255 {
					for j := range 3 {
						p.pix[i+j] = uint8(uint32(p.pix[i+j]) * a / 255)
					}
				}
			}
		}
	case *image.RGBA:
		if m.Stride == stride {
			p.pix = m.Pix
		}
	}
	if p.pix == nil {
		c := image.NewRGBA(image.Rect(0, 0, p.w, p.h))
		draw.Draw(c, c.Bounds(), m, m.Bounds().Min, draw.Src)
		p.pix = c.Pix
	}
	for i := 0; i < len(p.pix); i += 4 { // RGBA đã nhân alpha sang BGRX
		q := p.pix[i : i+4 : i+4]
		a := 255 - uint32(q[3])
		r, g, bl := uint32(q[0])+(bg&0xFF)*a/255, uint32(q[1])+(bg>>8&0xFF)*a/255, uint32(q[2])+(bg>>16&0xFF)*a/255
		q[0], q[1], q[2], q[3] = uint8(min(bl, 255)), uint8(min(g, 255)), uint8(min(r, 255)), 0
	}
	return
}

// fit thu ảnh đã giải nén về cỡ hiển thị.
func (b *bitmap) fit(dc uintptr, p pixels) {
	if p.pix == nil || b.gone.Load() {
		return
	}
	b.handle = gdi("CreateCompatibleBitmap", dc, uintptr(b.w), uintptr(b.h))
	mem := gdi("CreateCompatibleDC", dc)
	old := gdi("SelectObject", mem, b.handle)
	gdi("SetStretchBltMode", mem, 4 /*HALFTONE*/)
	hdr := [10]uint32{40, uint32(p.w), uint32(-int32(p.h)), 1 | 32<<16}
	gdi("StretchDIBits", mem, 0, 0, uintptr(b.w), uintptr(b.h), 0, 0, uintptr(p.w), uintptr(p.h), uintptr(unsafe.Pointer(&p.pix[0])), uintptr(unsafe.Pointer(&hdr)), 0, 0xCC0020)
	gdi("SelectObject", mem, old)
	gdi("DeleteDC", mem)
}

func (b *bitmap) draw(dc uintptr, x, y int32) {
	if b.handle == 0 {
		return
	}
	mem := gdi("CreateCompatibleDC", dc)
	old := gdi("SelectObject", mem, b.handle)
	gdi("BitBlt", dc, uintptr(x), uintptr(y), uintptr(b.w), uintptr(b.h), mem, 0, 0, 0xCC0020)
	gdi("SelectObject", mem, old)
	gdi("DeleteDC", mem)
}

func (b *bitmap) free() {
	b.gone.Store(true)
	if b.handle != 0 {
		gdi("DeleteObject", b.handle)
	}
}
