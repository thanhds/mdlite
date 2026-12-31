package main

// Đọc và ghi file nguồn sao cho phần không sửa giữ nguyên từng byte: BOM, bảng mã, kiểu xuống dòng của từng dòng.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type encoding uint8

const (
	utf8Plain encoding = iota
	utf8BOM
	utf16LE
	utf16BE
)

// decodeText nhận UTF-8 và UTF-16 có BOM (PowerShell 5 ghi `>` ra UTF-16).
func decodeText(s []byte) (string, encoding) {
	switch {
	case bytes.HasPrefix(s, []byte("\xEF\xBB\xBF")):
		return string(s[3:]), utf8BOM
	case bytes.HasPrefix(s, []byte("\xFF\xFE")), bytes.HasPrefix(s, []byte("\xFE\xFF")):
		e, lo, hi := utf16LE, 0, 1
		if s[0] == 0xFE {
			e, lo, hi = utf16BE, 1, 0
		}
		u := make([]uint16, 0, len(s)/2)
		for i := 2; i+1 < len(s); i += 2 {
			u = append(u, uint16(s[i+lo])|uint16(s[i+hi])<<8)
		}
		return string(utf16.Decode(u)), e
	}
	return string(s), utf8Plain
}

func encodeText(s string, e encoding) []byte {
	switch e {
	case utf8BOM:
		return []byte("\xEF\xBB\xBF" + s)
	case utf16LE, utf16BE:
		out := []byte{0xFF, 0xFE}
		if e == utf16BE {
			out = []byte{0xFE, 0xFF}
		}
		for _, c := range utf16.Encode([]rune(s)) {
			if e == utf16LE {
				out = append(out, byte(c), byte(c>>8))
			} else {
				out = append(out, byte(c>>8), byte(c))
			}
		}
		return out
	}
	return []byte(s)
}

// splitLines tách văn bản thành các dòng và dấu xuống dòng của từng dòng. Dòng cuối luôn có dấu rỗng.
func splitLines(s string) (text, ends []string) {
	for {
		i := strings.IndexAny(s, "\r\n")
		if i < 0 {
			return append(text, s), append(ends, "")
		}
		n := 1
		if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
			n = 2
		}
		text, ends = append(text, s[:i]), append(ends, s[i:i+n])
		s = s[i+n:]
	}
}

// boxForm đổi văn bản sang dạng ô soạn dùng: mỗi dòng kết thúc bằng \r.
func boxForm(s string) string {
	t, _ := splitLines(s)
	return strings.Join(t, "\r")
}

// merge trả văn bản đã sửa với dấu xuống dòng như bản gốc. Dòng mới dùng kiểu xuống dòng gặp nhiều nhất trong bản gốc.
func merge(orig, box string) string {
	a, ends := splitLines(orig)
	b := strings.Split(box, "\r")
	usual, count := "\n", map[string]int{}
	for _, e := range ends[:len(ends)-1] {
		if count[e]++; count[e] > count[usual] {
			usual = e
		}
	}
	pre, suf := 0, 0
	for pre < min(len(a), len(b)) && a[pre] == b[pre] {
		pre++
	}
	for suf < min(len(a), len(b))-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var o strings.Builder
	for i, s := range b {
		o.WriteString(s)
		if i == len(b)-1 {
			break
		}
		e := usual
		if i < pre {
			e = ends[i]
		} else if j := len(b) - i; j <= suf {
			e = ends[len(a)-j]
		}
		if e == "" { // vốn là dòng cuối, giờ có dòng khác theo sau
			e = usual
		}
		if e == "\n" && s == "" && strings.HasSuffix(o.String(), "\r") { // đứng ngay sau \r thì hai dấu dính lại thành một
			e = "\r"
		}
		o.WriteString(e)
	}
	return o.String()
}

var errReadOnly = errors.New("file đang đặt chỉ đọc")

// writeFile thay nội dung file. Ghi ra file tạm rồi tráo, nên mất điện hay đầy đĩa giữa chừng thì bản cũ vẫn còn; tráo không được
// (file đang bị app khác giữ, ổ mạng...) thì ghi đè tại chỗ.
func writeFile(path string, data []byte) error {
	if p, err := filepath.EvalSymlinks(path); err == nil { // sửa file mà link trỏ tới, không thay cái link
		path = p
	}
	st, err := os.Stat(path)
	if err == nil && st.Mode()&0o200 == 0 {
		return errReadOnly
	}
	if err == nil {
		if tmp, err := os.CreateTemp(filepath.Dir(path), ".mdlite-*.tmp"); err == nil {
			_, err = tmp.Write(data)
			err = errors.Join(err, tmp.Sync(), tmp.Close())
			if err == nil && call(kernel32, "ReplaceFileW", uintptr(wstr(path)), uintptr(wstr(tmp.Name())), 0, 2|4 /*IGNORE_MERGE_ERRORS | IGNORE_ACL_ERRORS*/, 0, 0) != 0 {
				return nil
			}
			os.Remove(tmp.Name())
			if errors.Is(err, windows.ERROR_DISK_FULL) { // ghi đè tại chỗ lúc này chỉ làm mất bản cũ
				return err
			}
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644) // không cắt trước: chưa ghi được gì thì chưa mất gì
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Truncate(int64(len(data)))
	}
	return errors.Join(err, f.Sync(), f.Close())
}

func fileStamp(path string) (stamp, error) {
	st, err := os.Stat(path)
	if err != nil {
		return stamp{}, err
	}
	return stamp{st.ModTime(), st.Size()}, nil
}

// ask hiện một câu hỏi hay lời báo của Windows; là biến để test trả lời thay.
var ask = func(owner uintptr, text string, buttons uintptr) uintptr {
	return user("MessageBoxW", owner, uintptr(unsafe.Pointer(utf16p(text))), uintptr(wstr("mdlite")), buttons)
}

const (
	btnOK, btnYesNoCancel, btnYesNo       = 0, 3, 4
	answerCancel, answerYes, answerNo     = 2, 6, 7
	maxEdit                           int = 8 << 20
)
