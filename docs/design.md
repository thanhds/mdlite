# mdlite: thiết kế

Mục tiêu (31/12/2026): app đọc markdown nhẹ, mở cực nhanh, tốn cực ít RAM, dễ dùng. Go gọi thẳng Win32, không cgo, không WebView.

## Phạm vi

Có: tiêu đề, danh sách, ô việc, bảng, code, trích dẫn, link, ảnh trên máy, emoji màu, phần YAML đầu file; tìm, chép, đổi cỡ chữ, tự nạp lại, sáng tối theo Windows. Có tab và mục lục cố định bên trái.

Không: cây thư mục, tô màu cú pháp, vẽ Mermaid (hiện dạng code), chú thích cuối trang, công thức toán. Một cửa sổ cho mọi file, không nằm khay. Sửa file là sửa mã nguồn (`Ctrl+E`), không có kiểu hai cột. Không sửa thẳng trên trang đã dàn, vì phải viết lại markdown của người dùng.

## Vì sao tự vẽ bằng GDI

Đo 31/12/2026 trên một laptop Windows 11, 16 luồng CPU, từ lúc tạo tiến trình tới khung hình đầu, bản thử nhỏ:

| Cách | Khung hình đầu | RAM riêng |
|---|--:|--:|
| RichEdit + RTF | 150-270 ms | 16 MB |
| Direct2D phần cứng | 187-279 ms | 56-60 MB |
| Direct2D phần mềm | 125-166 ms | 31-37 MB |
| **GDI** | 35-44 ms | 17 MB |

RichEdit còn nạp file khoảng 1 MB mất 1,0-1,4 giây, emoji đen trắng, bảng cột cố định. WebView2 không thử: một app Wails + WebView2 khác trên cùng máy tốn khoảng 222 MB.

## Kết quả

`MDLITE_BENCH=1`, trung vị 5 lần, desktop ẩn, file đã nằm trong cache:

| File | Mở | RAM riêng |
|---|--:|--:|
| Chữ thường 2 KB | 46 ms | 16,0 MB |
| `testdata/mau.md` (emoji, bảng) | 70 ms | 17,8 MB |
| Ảnh 2560x1440 ở đầu file | 42 ms (ảnh hiện sau chữ) | 17,5 MB |
| 1 MB | 144 ms | 34,7 MB |

Mở thêm file vào cửa sổ sẵn có: 25 ms tới lúc tab nạp xong, mỗi tab thêm khoảng 0,3 MB (5 file khác nhau, chữ thường 2 KB).

Mở mã nguồn: gõ được sau 26 ms (file 1,4 MB: 0,2 giây), thêm khoảng 4 MB, chỉ khi dùng tới.

Máy bận (CPU 75-100%) thì trung vị lên 55-100 ms, file 1 MB lên 190-265 ms, và có lần lẻ tới 0,9 giây. Lần mở đầu ngay sau khi build cũng từng mất 0,4-0,6 giây: chưa tìm nguyên nhân, có thể là Defender quét exe mới. Chưa đo trên màn hình thật.

## Cách làm

- `md.go`: goldmark đọc cú pháp, rồi đổi ngay thành danh sách khối phẳng, chữ UTF-16 liền (bảng cũng vậy: tab và xuống dòng). Vị trí nào cũng chỉ là (khối, số ký tự), nên bôi đen, tìm, chép dùng chung một cách tính.
- `layout.go`: `GetTextExtentExPointW` cho bề rộng cộng dồn của cả đoạn trong một lời gọi, ngắt dòng là phép cộng.
- `view.go`: chỉ dàn phần đang nhìn, còn lại dàn dần 8 ms mỗi nhịp. Vị trí cuộn neo vào khối, không phải số điểm ảnh, nên dàn lại không làm nhảy chữ.
- `emoji.go`: GDI chỉ vẽ một màu, nhưng font emoji xếp hình từ nhiều lớp một màu (COLR, CPAL), nên vẽ từng lớp.
- `image.go`: ảnh giải nén ở luồng nền, mỗi lúc một ảnh, thu về cỡ hiển thị rồi trả bộ nhớ. Giải nén ngay lúc vẽ thì một ảnh chụp màn hình đẩy lên 118 ms và 48,5 MB.
- **Bộ gõ (IME) bị tắt ở luồng chính.** Để bật thì tốn thêm 4 MB và lần vẽ đầu chậm hơn. Tắt là tắt cả luồng, nên ô tìm và hộp chọn file nằm trên luồng riêng. Đừng gộp lại.
- `tabs.go`: `view` nhúng tab đang hiện, nên đổi tab là đổi một con trỏ. Tiến trình thứ hai gửi đường dẫn qua `WM_COPYDATA` rồi thoát; khoá có tên lo trường hợp mở nhiều file cùng lúc. Ảnh của tab nằm sau được bỏ đi, quay về mới giải nén lại; file của nó cũng chỉ được xem có đổi không lúc quay về.
- `outline.go`: mục lục lấy từ các khối tiêu đề, vẽ thẳng lên cửa sổ, không phải cửa sổ con. Mục vừa bấm được giữ sáng tới khi cuộn, vì mục ở cuối file không lên tới đầu màn hình được. Lúc sửa thì ngừng gõ 0,4 giây mới dựng lại; bấm sớm hơn thì dựng lại ngay trước khi nhảy.
- Tự nạp lại: xem giờ sửa file mỗi 0,4 giây, đứng yên hai lần mới đọc.

## Sửa mã nguồn

- `edit.go`: mỗi tab một ô RichEdit chữ thuần, chỉ tạo khi bấm `Ctrl+E`, trên luồng gõ riêng (`typist`) vì bộ gõ. Luồng đó phải luôn còn cửa sổ: hết cửa sổ vài lần là mọi lần đưa con trỏ vào sau đó đứng 2 giây. Phím nào cửa sổ chính cần thì luồng đó chuyển sang.
- Mỗi khối nhớ nó bắt đầu ở dòng nào của file (`block.line`), nên đổi qua lại vẫn ở đúng đoạn.
- `file.go`: `merge` so dòng đầu và dòng cuối với bản gốc để trả lại đúng kiểu xuống dòng từng dòng. Ghi ra file tạm rồi `ReplaceFileW`; tráo không được thì ghi đè tại chỗ.
- **Nạp xong là đọc ngược lại ô soạn và so với bản gốc.** Khác một ký tự là từ chối cho sửa. Bước này đã bắt được lỗi thật lúc làm, đừng bỏ.
- Bẫy của RichEdit: `SCF_ALL` và tự đổi font đều chậm theo bình phương số dòng khi chữ có dấu (40.000 dòng thì treo cả phút), nên chỉ đặt định dạng mặc định, và chỉ bật đổi font sau khi nạp. Cascadia Mono bị cắt dấu tầng hai ("Ễ" thành "Ê"), nên ô soạn dùng Consolas.

## An toàn

File markdown có thể do người khác viết, nên:

- Không tải gì từ mạng. Đường dẫn `\\máy\...` bị từ chối vì chỉ cần chạm vào là Windows gửi thông tin đăng nhập sang đó.
- Chỉ mở `http`, `https`, `mailto` và file markdown. File khác chỉ được chỉ chỗ trong Explorer.
- Ảnh quá 64 triệu điểm và file quá 64 MB thì không mở.
