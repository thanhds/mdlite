# mdlite

Đọc và sửa nhanh file markdown trên Windows: bấm đúp là lên, đóng là thoát hẳn. Một file exe khoảng 3,5 MB, không cần cài gì thêm.

## Tải về

Lấy `mdlite.exe` ở [trang Releases](https://github.com/thanhds/mdlite/releases/latest), để vào chỗ cố định rồi mở. Chạy trên Windows 10 và 11, 64 bit.

File chưa có chữ ký số nên lần đầu Windows có thể hiện "Windows protected your PC": bấm `More info`, rồi `Run anyway`. Máy bật Smart App Control thì có thể chặn hẳn. Muốn chắc file không bị thay đổi thì so kết quả lệnh này với `SHA256SUMS.txt` ở cùng trang:

```powershell
Get-FileHash .\mdlite.exe
```

Lần chạy đầu, app ghi tên mình vào danh sách "Open with" của file markdown (chỉ cho người dùng hiện tại, không đổi app mặc định). App không gửi gì lên mạng.

## Dùng

Mở file `.md` bằng mdlite, kéo file vào cửa sổ, hoặc `Ctrl+O`. File mở thêm thành tab trong cửa sổ đang có; chỉ một file thì không có thanh tab.

| Phím | |
|---|---|
| Cuộn, mũi tên, PgUp/PgDn, Space, Home/End | di chuyển |
| `Ctrl+F` | tìm; `Enter` tới, `Shift+Enter` lùi |
| `Ctrl+C`, `Ctrl+A` | chép, chọn hết; bấm đúp chọn một từ |
| `Ctrl+cuộn`, `Ctrl` `+` `-` `0` | cỡ chữ |
| `Ctrl+Tab`, `Ctrl+Shift+Tab`, `Ctrl+1` tới `Ctrl+9` | đổi tab |
| `Ctrl+B` | ẩn, hiện mục lục |
| `Ctrl+E` | đổi giữa đọc và sửa mã nguồn, giữ nguyên chỗ đang xem |
| `Ctrl+S` | lưu |
| `Esc`, `Ctrl+W`, bấm con lăn vào tab, dấu × | đóng tab; tab cuối thì đóng cửa sổ |

Trong lúc sửa thì `Esc` quay về đọc chứ không đóng tab.

Mục lục nằm cố định bên trái, sáng mục đang đọc, bấm là nhảy tới; dùng được cả khi đang sửa. Nó gồm ba tầng tiêu đề ngoài cùng, và tự ẩn khi cửa sổ hẹp hoặc file có dưới hai tiêu đề.

File đổi trên đĩa thì tự nạp lại và giữ nguyên chỗ đang đọc. Trỏ vào link hay tab thì địa chỉ hiện trên thanh tiêu đề. Link web mở bằng trình duyệt, link tới file markdown khác mở thành tab, file loại khác thì chỉ chỉ chỗ trong Explorer chứ không mở. Ảnh trên mạng không tự tải, chỉ hiện chữ thay thế.

## Sửa file

- Dấu • trước tên file nghĩa là chưa lưu. Đóng tab, đóng cửa sổ hay tắt máy lúc đó đều được hỏi hoặc giữ lại. App không tự lưu, nên app hay máy sập thì mất phần chưa lưu.
- Lưu chỉ đổi những dòng đã sửa: BOM, bảng mã và kiểu xuống dòng của các dòng khác giữ nguyên.
- App khác sửa cùng file khi đang có thay đổi chưa lưu: chữ đang gõ được giữ, lúc lưu sẽ hỏi có ghi đè không.
- Không cho sửa file quá 8 MB, file không phải UTF-8 hay UTF-16 hợp lệ, hoặc file có ký tự mà ô soạn không giữ được.
- **Báo "Windows không cho ghi":** thường là Controlled folder access của Defender. Mở `windowsdefender://allowappthroughfolder/`, chọn `Add an allowed app`, thêm `mdlite.exe`, rồi mở lại mdlite.

## Đặt làm mặc định

1. Mở `mdlite.exe` một lần để nó ghi tên vào danh sách "Open with".
2. Chuột phải vào một file `.md`, `Open with`, `Choose another app`, chọn mdlite rồi bấm `Always`.

Dời exe đi chỗ khác thì mở lại nó một lần.

**Gỡ:** xoá exe, rồi:

```powershell
'Software\mdlite','Software\Classes\mdlite.markdown' | % { Remove-Item "HKCU:\$_" -Recurse }; Remove-ItemProperty 'HKCU:\Software\RegisteredApplications' mdlite; '.md','.markdown' | % { Remove-ItemProperty "HKCU:\Software\Classes\$_\OpenWithProgids" mdlite.markdown }
```

## Build

```powershell
go build -trimpath -ldflags "-s -w -H windowsgui" -o bin/mdlite.exe .
```

Chỉ khi đổi icon hay manifest trong `res/`:

```powershell
go run ./tools/icon
wails3 generate syso -arch amd64 -icon res/icon.ico -manifest res/app.manifest -info res/info.json -out rsrc_windows_amd64.syso
```

## Test

`go test ./...` chạy cửa sổ thật trên desktop ẩn, không đụng tới màn hình hay clipboard đang dùng. Các biến môi trường tuỳ chọn:

- `MDLITE_BENCH=1` đo tốc độ mở và RAM của `bin\mdlite.exe` (`go test -run OpenSpeed -v .`).
- `MDLITE_SHOT=<thư mục>` lưu ảnh chụp các trạng thái cửa sổ (`-run Shots`).
- `MDLITE_CORPUS=<thư mục>` thử với mọi file `.md` trong đó (`-run Corpus`).

## Phát hành

Sửa số phiên bản trong `res/info.json`, tạo lại file `.syso` như trên, commit, rồi đẩy tag cùng số đó (`v0.2.0`). GitHub Actions tự test, build và tạo Release.

## Giấy phép

[MIT](LICENSE). Giấy phép của các thư viện dùng trong exe nằm ở [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt).
