// icon vẽ res/icon.ico bằng mã, mỗi cỡ vẽ riêng nên cỡ nhỏ vẫn nét. Chạy ở gốc repo:
//
//	go run ./tools/icon
//
// Hình: dấu # của tiêu đề markdown và các dòng chữ bên dưới.
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
)

type shape struct {
	x0, y0, x1, y1, r float64 // đoạn thẳng đầu tròn, bán kính r
	c                 color.NRGBA
}

func render(n int) image.Image {
	white, blue, gray := color.NRGBA{0xF2, 0xF4, 0xF7, 255}, color.NRGBA{0x7D, 0xB7, 0xFF, 255}, color.NRGBA{0x85, 0x8D, 0x99, 255}
	w := 9.0
	if n <= 32 {
		w = 12
	}
	shapes := []shape{
		{88, 52, 76, 136, w, blue}, {128, 52, 116, 136, w, blue}, {58, 78, 144, 78, w, blue}, {52, 110, 138, 110, w, blue},
		{174, 94, 206, 94, w, white}, {52, 168, 204, 168, w, gray}, {52, 206, 150, 206, w, gray},
	}
	m := image.NewNRGBA(image.Rect(0, 0, n, n))
	k := 256 / float64(n)
	cover := func(d float64) float64 { return max(0, min(1, 0.5-d/k)) }
	for y := range n {
		for x := range n {
			px, py := (float64(x)+0.5)*k, (float64(y)+0.5)*k
			dx, dy := max(math.Abs(px-128)-72, 0), max(math.Abs(py-128)-72, 0)
			r, g, b := 0x1B/1.0, 0x20/1.0, 0x27/1.0
			for _, s := range shapes {
				vx, vy := s.x1-s.x0, s.y1-s.y0
				t := max(0, min(1, ((px-s.x0)*vx+(py-s.y0)*vy)/(vx*vx+vy*vy)))
				a := cover(math.Hypot(px-s.x0-t*vx, py-s.y0-t*vy) - s.r)
				r, g, b = r+(float64(s.c.R)-r)*a, g+(float64(s.c.G)-g)*a, b+(float64(s.c.B)-b)*a
			}
			m.SetNRGBA(x, y, color.NRGBA{uint8(r), uint8(g), uint8(b), uint8(255*cover(math.Hypot(dx, dy)-52) + 0.5)})
		}
	}
	return m
}

func main() {
	sizes := []int{16, 20, 24, 32, 48, 64, 256}
	var head, body bytes.Buffer
	binary.Write(&head, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	for _, n := range sizes {
		var b bytes.Buffer
		if err := png.Encode(&b, render(n)); err != nil {
			log.Fatal(err)
		}
		head.Write([]byte{byte(n), byte(n), 0, 0, 1, 0, 32, 0})
		binary.Write(&head, binary.LittleEndian, [2]uint32{uint32(b.Len()), uint32(6 + 16*len(sizes) + body.Len())})
		body.Write(b.Bytes())
	}
	if err := os.WriteFile("res/icon.ico", append(head.Bytes(), body.Bytes()...), 0o644); err != nil {
		log.Fatal(err)
	}
	if len(os.Args) > 1 {
		f, _ := os.Create(os.Args[1])
		png.Encode(f, render(256))
		f.Close()
	}
}
