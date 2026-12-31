package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestOpenSpeed đo bin/mdlite.exe thật trên desktop ẩn: từ lúc tạo tiến trình tới lúc cửa sổ đã vẽ xong và rảnh, rồi RAM riêng
// sau khi yên. Đặt MDLITE_BENCH=1 để chạy.
func TestOpenSpeed(t *testing.T) {
	if os.Getenv("MDLITE_BENCH") == "" {
		t.Skip("đặt MDLITE_BENCH=1 để chạy")
	}
	if !onDesktop(t) {
		return
	}
	src, _ := os.ReadFile("testdata/mau.md")
	dir := t.TempDir()
	plain := "# Tiêu đề\n\n" + strings.Repeat("Đoạn văn có **chữ đậm** và `code`.\n\n- một\n- hai\n\n", 20)
	files := map[string]string{
		"1-chữ thường 2 KB": plain,
		"2-mẫu đủ thứ 2 KB": string(src),
		"4-ảnh 2560x1440":   "![ảnh](to.png)\n\n" + plain,
		"3-file 1 MB":       strings.Repeat(string(src)+"\n\n", 1<<20/len(src)),
	}
	shot := image.NewNRGBA(image.Rect(0, 0, 2560, 1440)) // giống ảnh chụp màn hình: mảng phẳng xen chữ
	for i := range shot.Pix {
		x, y := i/4%2560, i/4/2560
		shot.Pix[i] = 0xF0
		if i%4 == 3 {
			shot.Pix[i] = 255
		} else if y%24 < 12 && (x*7+y*13)%11 < 4 {
			shot.Pix[i] = uint8(x * y)
		}
	}
	f, _ := os.Create(filepath.Join(dir, "to.png"))
	png.Encode(f, shot)
	f.Close()
	exe, _ := filepath.Abs("bin/mdlite.exe")
	var names []string
	took, ram := map[string][]float64{}, map[string][]float64{}
	for n, s := range files {
		names = append(names, n)
		os.WriteFile(filepath.Join(dir, n+".md"), []byte(s), 0o644)
	}
	slices.Sort(names)
	for range runs() {
		for _, n := range names {
			si := windows.StartupInfo{}
			si.Cb = uint32(unsafe.Sizeof(si))
			var pi windows.ProcessInformation
			if err := windows.CreateProcess(nil, utf16p(fmt.Sprintf(`"%s" "%s"`, exe, filepath.Join(dir, n+".md"))), nil, nil, false, 0, nil, nil, &si, &pi); err != nil {
				t.Fatal(err)
			}
			user("WaitForInputIdle", uintptr(pi.Process), 10000)
			var c, e, k, u windows.Filetime
			windows.GetProcessTimes(pi.Process, &c, &e, &k, &u)
			took[n] = append(took[n], time.Since(time.Unix(0, c.Nanoseconds())).Seconds()*1000)
			wait := 1100 * time.Millisecond
			if n[0] == '3' { // còn dàn nốt phần chưa nhìn tới
				wait = 4 * time.Second
			}
			time.Sleep(wait)
			var m [10]uintptr
			m[0] = 80
			call(kernel32, "K32GetProcessMemoryInfo", uintptr(pi.Process), uintptr(unsafe.Pointer(&m)), 80)
			ram[n] = append(ram[n], float64(m[9])/1e6)
			windows.TerminateProcess(pi.Process, 0)
			windows.CloseHandle(pi.Process)
			windows.CloseHandle(pi.Thread)
		}
	}
	joinWindow(t, exe, dir, plain)
	for _, n := range names {
		slices.Sort(took[n])
		slices.Sort(ram[n])
		t.Logf("%-20s mở %.0f ms (tệ nhất %.0f), RAM %.1f MB (nhiều nhất %.1f)", n, took[n][len(took[n])/2], took[n][len(took[n])-1], ram[n][len(ram[n])/2], ram[n][len(ram[n])-1])
	}
}

func runs() int {
	n := 3 // nhiều hơn thì vượt giới hạn 50 giây của tiến trình con
	fmt.Sscan(os.Getenv("MDLITE_BENCH_RUNS"), &n)
	return n
}

// joinWindow đo việc mở thêm file khác nhau khi đã có cửa sổ: từ lúc tạo tiến trình thứ hai tới lúc cửa sổ đã nạp xong tab và rảnh.
func joinWindow(t *testing.T, exe, dir, src string) {
	file := func(i int) string {
		p := filepath.Join(dir, fmt.Sprintf("thêm %d.md", i))
		os.WriteFile(p, []byte(src), 0o644)
		return p
	}
	start := func(path string) windows.ProcessInformation {
		si := windows.StartupInfo{}
		si.Cb = uint32(unsafe.Sizeof(si))
		var pi windows.ProcessInformation
		if err := windows.CreateProcess(nil, utf16p(fmt.Sprintf(`"%s" "%s"`, exe, path)), nil, nil, false, 0, nil, nil, &si, &pi); err != nil {
			t.Fatal(err)
		}
		return pi
	}
	private := func(p windows.Handle) float64 {
		var m [10]uintptr
		m[0] = 80
		call(kernel32, "K32GetProcessMemoryInfo", uintptr(p), uintptr(unsafe.Pointer(&m)), 80)
		return float64(m[9]) / 1e6
	}
	main := start(file(0))
	user("WaitForInputIdle", uintptr(main.Process), 10000)
	time.Sleep(time.Second)
	before := private(main.Process)
	var took []float64
	for i := range 5 {
		path := file(i + 1)
		at := time.Now()
		p := start(path)
		if ev, _ := windows.WaitForSingleObject(p.Process, 5000); ev != windows.WAIT_OBJECT_0 {
			windows.TerminateProcess(p.Process, 1)
			t.Error("tiến trình thứ hai không thoát")
		}
		var r uintptr
		user("SendMessageTimeoutW", user("FindWindowW", uintptr(wstr(className)), 0), 0 /*WM_NULL*/, 0, 0, 0, 5000, uintptr(unsafe.Pointer(&r)))
		user("WaitForInputIdle", uintptr(main.Process), 5000)
		took = append(took, time.Since(at).Seconds()*1000)
	}
	time.Sleep(time.Second)
	slices.Sort(took)
	t.Logf("mở thêm vào cửa sổ sẵn có: %.0f ms (tệ nhất %.0f), RAM từ %.1f lên %.1f MB sau 5 tab", took[2], took[4], before, private(main.Process))
	before = private(main.Process)
	h := user("FindWindowW", uintptr(wstr(className)), 0)
	at := time.Now()
	user("PostMessageW", h, wmFindKey, 'E', 1)
	for box := uintptr(0); (box == 0 || user("IsWindowVisible", box) == 0) && time.Since(at) < 5*time.Second; time.Sleep(time.Millisecond) {
		box = user("FindWindowExW", h, 0, uintptr(wstr("RICHEDIT50W")), 0)
	}
	user("SendMessageTimeoutW", h, 0 /*WM_NULL*/, 0, 0, 0, 5000, uintptr(unsafe.Pointer(new(uintptr)))) // cửa sổ chính làm xong hết, kể cả đưa con trỏ vào ô
	shown := time.Since(at)
	time.Sleep(time.Second)
	t.Logf("mở mã nguồn: gõ được sau %v, RAM từ %.1f lên %.1f MB", shown.Round(time.Millisecond), before, private(main.Process))
	windows.TerminateProcess(main.Process, 0)
}
