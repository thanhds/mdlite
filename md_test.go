package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

// dump viết tài liệu ra chữ để so: mỗi khối một dòng, chữ có kiểu nằm trong ngoặc.
func dump(d doc) string {
	var o strings.Builder
	for _, k := range d.blocks {
		fmt.Fprintf(&o, "%s%d", [...]string{"p", "h", "code", "hr", "table", "img"}[k.kind], k.level)
		if k.x != 0 || len(k.bars) > 0 {
			fmt.Fprintf(&o, " x%d|%d", k.x, len(k.bars))
		}
		if k.marker != "" {
			o.WriteString(" " + k.marker)
		}
		o.WriteString(":")
		from := int32(0)
		for _, s := range k.spans {
			t := string(utf16.Decode(k.text[from:s.end]))
			if s.st != 0 || s.link != 0 {
				n := ""
				for i, c := range "bicsde" {
					if s.st>>i&1 != 0 {
						n += string(c)
					}
				}
				if s.link != 0 {
					n += "→" + d.links[s.link]
				}
				t = "[" + n + " " + t + "]"
			}
			o.WriteString(t)
			from = s.end
		}
		if int(from) != len(k.text) {
			o.WriteString(" !! span không phủ hết chữ")
		}
		o.WriteString("\n")
	}
	return strings.ReplaceAll(o.String(), "\t", "⇥")
}

func TestParse(t *testing.T) {
	dir := t.TempDir()
	for _, c := range [][2]string{
		{"# Tiêu đề *a*\n\nđoạn\nhai **đậm _cả hai_** `x  y` ~~bỏ~~ \\*sao\\* &amp; &copy;", "h1:Tiêu đề [i a]\np0:đoạn hai [b đậm ][bi cả hai] [c x  y] [s bỏ] *sao* & ©\n"},
		{"a  \nb<br>c <kbd>K</kbd> <!-- ẩn -->", "p0:a\nb\nc K\n"},
		{"- một\n- hai\n  1. ba\n\n     thêm\n- [x] xong\n- [ ] chưa\n-", "p0 x26|0 •:một\np0 x26|0 •:hai\np0 x52|0 1.:ba\np0 x52|0:thêm\np0 x26|0 ☑:xong\np0 x26|0 ☐:chưa\np0 x26|0 •:\n"},
		{"- - trong", "p0 x26|0 •:\np0 x52|0 •:trong\n"},
		{"> a\n>\n> > b\n>\n> - c", "p0 x18|1:a\np0 x36|2:b\np0 x44|1 •:c\n"},
		{"```go\n\tx := 1\r\n\n}\n```\n\n---", "code0:[c     x := 1\n\n}]\nhr0:\n"},
		{"|a|b|\n|-|:-:|\n|1|**2**|\n|3|", "table0:[d a][d ⇥b][d \n]1⇥[b 2]\n3⇥\n"},
		{"[l](https://a.vn/x_y) <b@c.vn> www.d.vn ![ảnh](http://e/f.png)", "p0:[→https://a.vn/x_y l] [→mailto:b@c.vn b@c.vn] [→http://www.d.vn www.d.vn] [d→http://e/f.png ảnh]\n"},
		{"---\nname: x\n---\n\nthân", "code0:[cd name: x]\np0:thân\n"},
		{"---\n---\nx", "p0:x\n"},
		{"xong ✅ 👩‍💻👍🏽 1️⃣ 🇻🇳 ✓ → 1 #", "p0:xong [e ✅] [e 👩‍💻][e 👍🏽] [e 1️⃣] [e 🇻🇳] ✓ → 1 #\n"},
		{"<div align=\"center\">\n<h1>Tên</h1><p>mô &lt;tả&gt;</p>\n<script>bỏ()</script></div>", "p0:Tên\nmô <tả>\n"},
		{"\xEF\xBB\xBF# BOM", "h1:BOM\n"},
		{"\xFF\xFE#\x00 \x00\xD0\x1E", "h1:Ố\n"},
		{"xấu \xff hết", "p0:xấu \uFFFD hết\n"},
		{"", ""},
	} {
		if got := dump(parse([]byte(c[0]), dir)); got != c[1] {
			t.Errorf("%q\n ra  %q\n cần %q", c[0], got, c[1])
		}
	}
}

func TestImages(t *testing.T) {
	d := parse([]byte("trước ![alt](img/a%20b.png) sau\n\n- <img src=\"c.jpg\" alt=\"hai\">\n\n# h ![x](a.png)\n\n![](\\\\\\\\evil\\\\s\\\\a.png) ![](//evil/s/a.png)"), `D:\t`)
	var got []string
	for _, k := range d.blocks {
		got = append(got, fmt.Sprint(k.kind, k.marker, string(utf16.Decode(k.text)), k.img))
	}
	want := `0trước |5altD:\t\img\a b.png|0sau|5•haiD:\t\c.jpg|1h x|0a.png a.png`
	if s := strings.Join(got, "|"); s != strings.Replace(want, "trước |", "trước|", 1) {
		t.Errorf("ra  %s\ncần %s", s, want)
	}
}

func TestLocalPath(t *testing.T) {
	for in, want := range map[string]string{
		"a/b.md#x": `D:\t\a\b.md`, "../c.md": `D:\c.md`, "/D:/x.md": "", "file:///C:/x%20y.md": `C:\x y.md`, `C:\x.md`: `C:\x.md`,
		"//evil/s/a": "", `\\evil\s`: "", "%5C%5Cevil%5Cs": "", "file://evil/s/a.md": "", "https://a.vn": "", "ms-msdt:x": "", "C:x": "", "": "", "a.md:stream": "", `\\?\C:\x`: "",
	} {
		if got := localPath(in, `D:\t`); got != want {
			t.Errorf("%q ra %q, cần %q", in, got, want)
		}
	}
}

func TestAnchor(t *testing.T) {
	d := parse([]byte("# Cài đặt, chạy!\n\n## A\n\n## A"), "")
	for name, want := range map[string]int{"cài-đặt-chạy": 0, "c%C3%A0i-%C4%91%E1%BA%B7t-ch%E1%BA%A1y": 0, "a": 1, "a-1": 2} {
		if i, ok := d.anchor(name); !ok || i != want {
			t.Errorf("%s ra %d %v", name, i, ok)
		}
	}
}

// FuzzParse: file hỏng cỡ nào cũng không được sập, và span luôn phủ đúng chữ.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"# a\n- b\n  > c\n\n|a|b|\n|-|-|\n|1|", "<img src=a.png>✅️", "![a](b.png)![c](d.png)", "---\n---\n&#0;\\"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, s []byte) {
		for _, k := range parse(s, "").blocks {
			last := int32(0)
			for _, p := range k.spans {
				if p.end <= last {
					t.Fatalf("span lùi hoặc rỗng: %v", k.spans)
				}
				last = p.end
			}
			if int(last) != len(k.text) {
				t.Fatalf("span tới %d, chữ dài %d", last, len(k.text))
			}
		}
	})
}

// files gom mọi file .md dưới MDLITE_CORPUS để thử với tài liệu thật.
func TestCorpus(t *testing.T) {
	root := os.Getenv("MDLITE_CORPUS")
	if root == "" {
		t.Skip("đặt MDLITE_CORPUS để chạy")
	}
	runtime.LockOSThread()
	r := newRuler()
	n := 0
	filepath.WalkDir(root, func(p string, e os.DirEntry, err error) error {
		if err == nil && e.IsDir() && (e.Name() == "node_modules" || e.Name() == ".git") {
			return filepath.SkipDir
		}
		if err != nil || e.IsDir() || !strings.EqualFold(filepath.Ext(p), ".md") {
			return nil
		}
		s, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		n++
		d := parse(s, filepath.Dir(p))
		if strings.Contains(dump(d), "!! span") {
			t.Errorf("%s: span không phủ hết", p)
		}
		for _, w := range []int32{820, 60} {
			for i := range d.blocks {
				r.lay(&d, i, w)
				got := 0 // dàn xong không được mất ký tự nào ngoài khoảng trắng ở chỗ ngắt dòng
				for _, g := range d.blocks[i].lay.segs {
					got += len(strings.Join(strings.Fields(utf(d.blocks[i].text[g.from:g.to])), ""))
				}
				if k := &d.blocks[i]; k.kind != rule && k.lay.iw == 0 && got != len(strings.Join(strings.Fields(utf(k.text)), "")) {
					t.Errorf("%s: khối %d mất chữ ở bề rộng %d", p, i, w)
				}
			}
		}
		return nil
	})
	t.Log(n, "file")
}
