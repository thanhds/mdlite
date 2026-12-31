package main

// Đổi markdown thành danh sách khối phẳng. Chữ của mỗi khối là một mảng UTF-16 liền, kể cả bảng (ô cách nhau bằng tab, hàng
// bằng xuống dòng), nên bôi đen, tìm và chép chỉ cần một cặp (khối, vị trí).

import (
	"bytes"
	"html"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	xast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

type style uint8

const (
	strong style = 1 << iota
	italic
	mono
	strike
	dim
	emoji
)

// span là đoạn chữ cùng kiểu, bắt đầu từ chỗ span trước kết thúc. link là số thứ tự trong doc.links, 0 là không có.
type span struct {
	end  int32
	link int32
	st   style
}

type kind uint8

const (
	para kind = iota
	heading
	code
	rule
	table
	picture
)

type block struct {
	kind   kind
	level  uint8 // cấp tiêu đề
	tight  bool  // mục trong danh sách khít
	x      int16 // lề trái, tính bằng dp
	bars   []int16
	marker string
	text   []uint16
	spans  []span
	ends   []int32 // bảng: chỗ kết thúc từng ô, hết hàng này tới hàng khác
	align  []uint8 // bảng: 0 trái, 1 giữa, 2 phải
	img    string  // đường dẫn ảnh trên máy
	line   int32   // dòng trong file mà khối bắt đầu

	lay layout
}

type doc struct {
	blocks []block
	links  []string
}

const (
	listIndent  = 26
	quoteIndent = 18
)

type builder struct {
	doc
	src    []byte
	dir    string
	marker string // dấu đầu mục đang chờ khối đầu tiên của mục đó
	cur    *block
	flat   bool // đang ở chỗ không tách được khối ảnh ra: tiêu đề, ô bảng
	pos    int  // vị trí trong src của nút đang dựng
	line0  int  // số dòng của phần đầu file đã tách ra khỏi src
}

func parse(src []byte, dir string) doc {
	s, _ := decodeText(src)
	b := &builder{src: []byte(s), dir: dir}
	b.links = []string{""}
	b.frontMatter()
	md := goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.TaskList, extension.Linkify))
	b.children(md.Parser().Parse(text.NewReader(b.src)), 0, nil)
	b.flushMarker(0, nil)
	line, at := b.line0, 0
	for i := range b.blocks {
		k := &b.blocks[i]
		if to := int(k.line); to > at { // tới đây line còn là vị trí trong src
			line += bytes.Count(b.src[at:to], []byte("\n"))
			at = to
		}
		if k.line >= 0 {
			k.line = int32(line)
		} else {
			k.line = 0
		}
	}
	for i := range b.blocks {
		b.blocks[i].markEmoji()
	}
	return b.doc
}

var frontRE = regexp.MustCompile(`\A---[ \t]*\r?\n((?s:.*?)\r?\n)??(?:---|\.\.\.)[ \t]*(?:\r?\n|\z)`)

// frontMatter lấy phần YAML ở đầu file ra riêng; để nguyên thì markdown hiểu nó là tiêu đề.
func (b *builder) frontMatter() {
	m := frontRE.FindSubmatchIndex(b.src)
	if m == nil {
		return
	}
	if m[2] >= 0 {
		if s := bytes.TrimSpace(b.src[m[2]:m[3]]); len(s) > 0 {
			b.pos = -1
			b.add(block{kind: code})
			b.pos = 0
			b.codeText(s, dim)
		}
	}
	b.line0 = bytes.Count(b.src[:m[1]], []byte("\n"))
	b.src = b.src[m[1]:]
}

func (b *builder) add(n block) {
	n.marker, b.marker, n.line = b.marker, "", int32(b.pos)
	b.blocks = append(b.blocks, n)
	b.cur = &b.blocks[len(b.blocks)-1]
}

func (b *builder) flushMarker(x int16, bars []int16) {
	if b.marker != "" {
		b.add(block{x: x, bars: bars, tight: true})
	}
}

func (b *builder) children(n ast.Node, x int16, bars []int16) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if p := start(c); p >= 0 {
			b.pos = p
		}
		switch c := c.(type) {
		case *ast.Heading:
			b.add(block{kind: heading, level: uint8(c.Level), x: x, bars: bars})
			b.flat = true
			b.inline(c, 0, 0)
			b.flat = false
		case *ast.Paragraph:
			b.paragraph(c, block{x: x, bars: bars})
		case *ast.TextBlock:
			b.paragraph(c, block{x: x, bars: bars, tight: true})
		case *ast.ThematicBreak:
			b.add(block{kind: rule, x: x, bars: bars})
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			if _, fenced := c.(*ast.FencedCodeBlock); fenced && b.pos > 0 { // kể từ dòng ``` mở khối
				b.pos = bytes.LastIndexByte(b.src[:b.pos-1], '\n') + 1
			}
			b.add(block{kind: code, x: x, bars: bars})
			b.codeText(bytes.TrimRight(lines(c, b.src), "\r\n"), 0)
		case *ast.HTMLBlock:
			raw := lines(c, b.src)
			if c.HasClosure() {
				raw = append(raw, c.ClosureLine.Value(b.src)...)
			}
			b.html(string(raw), block{x: x, bars: bars})
		case *ast.Blockquote:
			b.children(c, x+quoteIndent, append(bars[:len(bars):len(bars)], x))
		case *ast.List:
			i := c.Start
			for it := c.FirstChild(); it != nil; it = it.NextSibling() {
				b.flushMarker(x, bars)
				b.marker = "•"
				if c.IsOrdered() {
					b.marker = strconv.Itoa(i) + string(c.Marker)
					i++
				}
				b.children(it, x+listIndent, bars)
				b.flushMarker(x+listIndent, bars)
			}
		case *xast.Table:
			b.table(c, block{kind: table, x: x, bars: bars})
		default:
			b.children(c, x, bars)
		}
	}
}

// start là vị trí trong file mà một nút bắt đầu, -1 nếu nút không giữ thông tin đó.
func start(n ast.Node) int {
	if n.Type() == ast.TypeBlock && n.Lines() != nil && n.Lines().Len() > 0 {
		return n.Lines().At(0).Start
	}
	if t, ok := n.(*ast.Text); ok {
		return t.Segment.Start
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if p := start(c); p >= 0 {
			return p
		}
	}
	return -1
}

func lines(n ast.Node, src []byte) (out []byte) {
	for i := 0; i < n.Lines().Len(); i++ {
		s := n.Lines().At(i)
		out = append(out, s.Value(src)...)
	}
	return
}

func (b *builder) codeText(s []byte, st style) {
	b.write(strings.ReplaceAll(strings.ReplaceAll(string(s), "\r\n", "\n"), "\t", "    "), st|mono, 0)
}

// paragraph thêm đoạn văn; ảnh trên máy nằm trong đoạn thì thành khối riêng, nên một đoạn có thể ra nhiều khối.
func (b *builder) paragraph(n ast.Node, tpl block) {
	b.add(tpl)
	first := len(b.blocks) - 1
	b.inline(n, 0, 0)
	b.tidy(first)
}

// tidy bỏ các khối chữ rỗng sinh ra khi tách ảnh, từ khối thứ first.
func (b *builder) tidy(first int) {
	keep := b.blocks[:first]
	marker := ""
	for _, k := range b.blocks[first:] {
		if k.kind == para {
			k.trim()
			if len(k.text) == 0 && (k.marker == "" || first+1 < len(b.blocks)) {
				marker += k.marker
				continue
			}
		}
		if k.marker == "" {
			k.marker, marker = marker, ""
		}
		keep = append(keep, k)
	}
	b.blocks, b.cur = keep, nil
}

// trim bỏ khoảng trắng cuối khối.
func (k *block) trim() {
	n := len(k.text)
	for n > 0 && (k.text[n-1] == ' ' || k.text[n-1] == '\n') {
		n--
	}
	k.text = k.text[:n]
	for len(k.spans) > 0 && (len(k.spans) > 1 && int(k.spans[len(k.spans)-2].end) >= n || n == 0) {
		k.spans = k.spans[:len(k.spans)-1]
	}
	if len(k.spans) > 0 {
		k.spans[len(k.spans)-1].end = int32(n)
	}
}

// write nối chữ vào khối đang dựng.
func (b *builder) write(s string, st style, link int32) {
	k := b.cur
	for _, r := range s {
		if r < ' ' && (r != '\n' || k.kind == table) || r == 0x7F {
			r = ' '
		}
		if r == ' ' && k.kind == para && st&mono == 0 && (len(k.text) == 0 || k.text[len(k.text)-1] == '\n') {
			continue
		}
		k.text = utf16.AppendRune(k.text, r)
	}
	n := int32(len(k.text))
	if l := len(k.spans); l > 0 && k.spans[l-1].st == st && k.spans[l-1].link == link {
		k.spans[l-1].end = n
	} else if l == 0 && n > 0 || l > 0 && n > k.spans[l-1].end {
		k.spans = append(k.spans, span{n, link, st})
	}
}

func (b *builder) link(to string) int32 {
	b.links = append(b.links, to)
	return int32(len(b.links) - 1)
}

func (b *builder) inline(n ast.Node, st style, link int32) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			s := string(c.Segment.Value(b.src))
			if !c.IsRaw() {
				s = unescape(s)
			}
			b.write(s, st, link)
			if c.HardLineBreak() {
				b.write("\n", st, link)
			} else if c.SoftLineBreak() {
				b.write(" ", st, link)
			}
		case *ast.String:
			b.write(string(c.Value), st, link)
		case *ast.CodeSpan:
			for t := c.FirstChild(); t != nil; t = t.NextSibling() {
				if t, ok := t.(*ast.Text); ok {
					b.write(strings.ReplaceAll(string(t.Segment.Value(b.src)), "\n", " "), st|mono, link)
				}
			}
		case *ast.Emphasis:
			if c.Level > 1 {
				b.inline(c, st|strong, link)
			} else {
				b.inline(c, st|italic, link)
			}
		case *xast.Strikethrough:
			b.inline(c, st|strike, link)
		case *ast.Link:
			b.inline(c, st, b.link(unescape(string(c.Destination))))
		case *ast.AutoLink:
			u := string(c.URL(b.src))
			if c.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(u), "mailto:") {
				u = "mailto:" + u
			}
			b.write(string(c.Label(b.src)), st, b.link(u))
		case *ast.Image:
			var alt []uint16
			sub := builder{src: b.src, flat: true}
			sub.links = []string{""}
			sub.add(block{})
			sub.inline(c, 0, 0)
			alt = sub.cur.text
			b.image(unescape(string(c.Destination)), string(utf16.Decode(alt)), st, link)
		case *xast.TaskCheckBox:
			b.cur.marker = "☐"
			if c.IsChecked {
				b.cur.marker = "☑"
			}
		case *ast.RawHTML:
			var raw []byte
			for i := 0; i < c.Segments.Len(); i++ {
				s := c.Segments.At(i)
				raw = append(raw, s.Value(b.src)...)
			}
			b.tag(string(raw), st, link)
		default:
			b.inline(c, st, link)
		}
	}
}

// image thêm ảnh trên máy thành khối riêng. Ảnh trên mạng, hoặc ở chỗ không tách khối được, thì chỉ hiện chữ thay thế.
func (b *builder) image(src, alt string, st style, link int32) {
	if p := localPath(src, b.dir); p != "" && !b.flat && canDecode(p) {
		tpl := *b.cur
		tpl.marker, tpl.text, tpl.spans = "", nil, nil
		pic := tpl
		pic.kind, pic.img = picture, p
		b.add(pic)
		b.write(alt, 0, link)
		b.add(tpl)
		return
	}
	if link == 0 && isWeb(src) {
		link = b.link(src)
	}
	if alt == "" {
		alt = filepath.Base(src)
	}
	b.write(alt, st|dim, link)
}

var (
	tagRE     = regexp.MustCompile(`(?s)<!--.*?(?:-->|\z)|<[/!?a-zA-Z][^>]*>`)
	hiddenRE  = regexp.MustCompile(`(?is)<(script|style)\b.*?(?:</(?:script|style)\s*>|\z)`)
	tagNameRE = regexp.MustCompile(`^</?([a-zA-Z][a-zA-Z0-9]*)`)
	attrRE    = regexp.MustCompile(`(?is)\s(src|alt)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	spaceRE   = regexp.MustCompile(`\s+`)
)

// tag xử lý một thẻ HTML nằm trong đoạn: chỉ <br> và <img> có tác dụng.
func (b *builder) tag(t string, st style, link int32) {
	m := tagNameRE.FindStringSubmatch(t)
	if m == nil {
		return
	}
	switch strings.ToLower(m[1]) {
	case "br":
		b.write("\n", st, link)
	case "img":
		a := map[string]string{}
		for _, m := range attrRE.FindAllStringSubmatch(t, -1) {
			a[strings.ToLower(m[1])] = html.UnescapeString(m[2] + m[3] + m[4])
		}
		b.image(a["src"], a["alt"], st, link)
	}
}

var breaking = map[string]bool{"p": true, "div": true, "li": true, "tr": true, "summary": true, "details": true, "ul": true, "ol": true,
	"table": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "pre": true, "center": true, "dt": true, "dd": true}

// html hiện phần chữ của một khối HTML, không dựng bố cục.
func (b *builder) html(raw string, tpl block) {
	raw = hiddenRE.ReplaceAllString(raw, "")
	b.add(tpl)
	first, at := len(b.blocks)-1, 0
	put := func(s string) { b.write(html.UnescapeString(spaceRE.ReplaceAllString(s, " ")), 0, 0) }
	for _, m := range tagRE.FindAllStringIndex(raw, -1) {
		put(raw[at:m[0]])
		t := raw[m[0]:m[1]]
		at = m[1]
		if n := tagNameRE.FindStringSubmatch(t); n != nil && breaking[strings.ToLower(n[1])] {
			if k := b.cur; len(k.text) > 0 && k.text[len(k.text)-1] != '\n' {
				b.write("\n", 0, 0)
			}
			continue
		}
		b.tag(t, 0, 0)
	}
	put(raw[at:])
	b.tidy(first)
}

func (b *builder) table(t *xast.Table, tpl block) {
	for _, a := range t.Alignments {
		n := uint8(0)
		if a == xast.AlignCenter {
			n = 1
		} else if a == xast.AlignRight {
			n = 2
		}
		tpl.align = append(tpl.align, n)
	}
	b.add(tpl)
	b.flat = true
	k := b.cur
	for r := t.FirstChild(); r != nil; r = r.NextSibling() {
		if len(k.ends) > 0 {
			k.text[len(k.text)-1] = '\n' // thay tab cuối hàng trước
		}
		c, st := r.FirstChild(), style(0)
		if _, ok := r.(*xast.TableHeader); ok {
			st = dim
		}
		for range tpl.align {
			if c != nil {
				b.inline(c, st, 0)
				c = c.NextSibling()
			}
			k.ends = append(k.ends, int32(len(k.text)))
			k.text = append(k.text, '\t')
			k.spans = append(k.spans, span{int32(len(k.text)), 0, st})
		}
	}
	if len(k.text) > 0 {
		k.text = k.text[:len(k.text)-1]
		k.spans = k.spans[:len(k.spans)-1] // span cuối chỉ chứa đúng tab vừa bỏ
	}
	b.flat = false
}

// unescape bỏ dấu \ trước dấu câu và đổi &amp; các loại.
func unescape(s string) string {
	if !strings.ContainsAny(s, `\&`) {
		return s
	}
	var o strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] < 128 && (unicode.IsPunct(rune(s[i+1])) || unicode.IsSymbol(rune(s[i+1]))) {
			i++
		} else if s[i] == '&' {
			if e := strings.IndexByte(s[i:], ';'); e > 0 {
				if u := html.UnescapeString(s[i : i+e+1]); u != s[i:i+e+1] {
					o.WriteString(u)
					i += e
					continue
				}
			}
		}
		o.WriteByte(s[i])
	}
	return o.String()
}

func isWeb(u string) bool {
	u = strings.ToLower(u)
	return strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "mailto:")
}

// localPath đổi đích của link hay ảnh sang đường dẫn trên máy, "" nếu không phải. Đường dẫn mạng \\máy\... bị từ chối: chỉ cần
// chạm vào là Windows tự gửi thông tin đăng nhập sang máy đó.
func localPath(u, dir string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if len(u) >= 8 && strings.EqualFold(u[:8], "file:///") {
		u = u[8:]
	}
	if p, err := url.PathUnescape(u); err == nil {
		u = p
	}
	p := filepath.FromSlash(u)
	if p == "" || strings.HasPrefix(p, `\`) || strings.ContainsAny(p, "\x00\"<>|*") {
		return ""
	}
	if v := filepath.VolumeName(p); v != "" {
		if len(v) != 2 || !filepath.IsAbs(p) { // "https:" cũng có dấu hai chấm, nhưng ổ đĩa thì chỉ một chữ
			return ""
		}
		return filepath.Clean(p)
	}
	if strings.Contains(p, ":") {
		return ""
	}
	return filepath.Join(dir, p)
}

func canDecode(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	}
	return false
}

// slug đặt tên neo cho tiêu đề giống GitHub.
func slug(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case r == '-', r == '_', unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsMark(r):
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// anchor tìm tiêu đề mà link #name trỏ tới.
func (d *doc) anchor(name string) (int, bool) {
	if n, err := url.PathUnescape(name); err == nil {
		name = n
	}
	seen := map[string]int{}
	for i := range d.blocks {
		if d.blocks[i].kind == heading {
			s := slug(string(utf16.Decode(d.blocks[i].text)))
			n := seen[s]
			seen[s]++
			if n > 0 {
				s += "-" + strconv.Itoa(n)
			}
			if strings.EqualFold(s, name) {
				return i, true
			}
		}
	}
	return 0, false
}

// emojiAt trả độ dài (đơn vị UTF-16) của emoji màu bắt đầu ở i, 0 nếu không phải. Gộp cả màu da, ZWJ, cờ và phím số.
func emojiAt(t []uint16, i int) int {
	r, n := runeAt(t, i)
	next, nn := runeAt(t, i+n)
	switch {
	case (r >= '0' && r <= '9' || r == '#' || r == '*') && next == 0xFE0F && i+n+nn < len(t) && t[i+n+nn] == 0x20E3:
		return n + nn + 1
	case r >= 0x1F1E6 && r <= 0x1F1FF:
		if next >= 0x1F1E6 && next <= 0x1F1FF {
			return n + nn
		}
		return n
	case r >= 0x1F300 && r <= 0x1FAFF, r == 0x1F004, r == 0x1F0CF, r >= 0x1F18E && r <= 0x1F251:
	case r >= 0x2190 && r <= 0x3299 && next == 0xFE0F, strings.ContainsRune(colorful, r):
	default:
		return 0
	}
	if next == 0xFE0E { // người viết xin bản đen trắng
		return 0
	}
	e := i + n
	for {
		r, n := runeAt(t, e)
		switch {
		case r == 0xFE0F, r == 0x20E3, r >= 0x1F3FB && r <= 0x1F3FF, r >= 0xE0020 && r <= 0xE007F:
			e += n
			continue
		case r == 0x200D:
			if _, m := runeAt(t, e+1); m > 0 {
				e += 1 + m
				continue
			}
		}
		return e - i
	}
}

// colorful là các ký hiệu ngoài dải emoji mà Unicode quy định mặc định có màu.
const colorful = "⌚⌛⏩⏪⏫⏬⏰⏳◽◾☔☕♈♉♊♋♌♍♎♏♐♑♒♓♿⚓⚡⚪⚫⚽⚾⛄⛅⛎⛔⛪⛲⛳⛵⛺⛽✅✊✋✨❌❎❓❔❕❗➕➖➗➰➿⬛⬜⭐⭕"

func runeAt(t []uint16, i int) (rune, int) {
	if i >= len(t) {
		return 0, 0
	}
	if i+1 < len(t) {
		if r := utf16.DecodeRune(rune(t[i]), rune(t[i+1])); r != unicode.ReplacementChar {
			return r, 2
		}
	}
	return rune(t[i]), 1
}

// markEmoji tách emoji ra thành span riêng vì chúng được vẽ bằng cách khác.
func (k *block) markEmoji() {
	var out []span
	from := int32(0)
	for si, s := range k.spans {
		for i := from; i < s.end; {
			if k.text[i] < 0x2190 && !(i+1 < s.end && k.text[i+1] == 0xFE0F) {
				i++
				continue
			}
			n := int32(emojiAt(k.text[:s.end], int(i)))
			if n == 0 {
				_, m := runeAt(k.text, int(i))
				i += int32(m)
				continue
			}
			if out == nil {
				out = append(make([]span, 0, len(k.spans)+2), k.spans[:si]...)
			}
			if i > from {
				out = append(out, span{i, s.link, s.st})
			}
			i += n
			from = i
			out = append(out, span{i, s.link, s.st | emoji})
		}
		if out != nil && s.end > from {
			out = append(out, s)
		}
		from = s.end
	}
	if out != nil {
		k.spans = out
	}
}
