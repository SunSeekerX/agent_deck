//go:build windows

package termkit

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	winCFBitmap = 2
	winCFDIB    = 8
	winCFHDrop  = 15
	winCFDIBV5  = 17

	winDIBRGBColors    = 0
	winMaxClipReadSize = 64 << 20
)

var (
	clipUser32DLL   = syscall.NewLazyDLL("user32.dll")
	clipKernel32DLL = syscall.NewLazyDLL("kernel32.dll")
	clipGdi32DLL    = syscall.NewLazyDLL("gdi32.dll")
	clipShell32DLL  = syscall.NewLazyDLL("shell32.dll")

	procClipIsFormatAvailable = clipUser32DLL.NewProc("IsClipboardFormatAvailable")
	procClipRegisterFormatW   = clipUser32DLL.NewProc("RegisterClipboardFormatW")
	procClipOpen              = clipUser32DLL.NewProc("OpenClipboard")
	procClipClose             = clipUser32DLL.NewProc("CloseClipboard")
	procClipGetData           = clipUser32DLL.NewProc("GetClipboardData")
	procClipEnumFormats       = clipUser32DLL.NewProc("EnumClipboardFormats")
	procClipGetDC             = clipUser32DLL.NewProc("GetDC")
	procClipReleaseDC         = clipUser32DLL.NewProc("ReleaseDC")

	procClipGlobalLock   = clipKernel32DLL.NewProc("GlobalLock")
	procClipGlobalUnlock = clipKernel32DLL.NewProc("GlobalUnlock")
	procClipGlobalSize   = clipKernel32DLL.NewProc("GlobalSize")

	procClipGetObjectW = clipGdi32DLL.NewProc("GetObjectW")
	procClipGetDIBits  = clipGdi32DLL.NewProc("GetDIBits")

	procClipDragQueryFileW = clipShell32DLL.NewProc("DragQueryFileW")
)

type winClipFormats struct {
	png       uint32
	imagePNG  uint32
	jfif      uint32
	imageJPEG uint32
	gif       uint32
	imageGIF  uint32
	imageWebP uint32
	imageBMP  uint32
	imageSVG  uint32
	html      uint32
}

var (
	winClipFmtOnce sync.Once
	winClipFmt     winClipFormats
)

func registerWinClipFormat(name string) uint32 {
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r, _, _ := procClipRegisterFormatW.Call(uintptr(unsafe.Pointer(ptr)))
	return uint32(r)
}

func getWinClipFormats() winClipFormats {
	winClipFmtOnce.Do(func() {
		winClipFmt = winClipFormats{
			png:       registerWinClipFormat("PNG"),
			imagePNG:  registerWinClipFormat("image/png"),
			jfif:      registerWinClipFormat("JFIF"),
			imageJPEG: registerWinClipFormat("image/jpeg"),
			gif:       registerWinClipFormat("GIF"),
			imageGIF:  registerWinClipFormat("image/gif"),
			imageWebP: registerWinClipFormat("image/webp"),
			imageBMP:  registerWinClipFormat("image/bmp"),
			imageSVG:  registerWinClipFormat("image/svg+xml"),
			html:      registerWinClipFormat("HTML Format"),
		}
	})
	return winClipFmt
}

func isWinClipFormatAvailable(fmtID uint32) bool {
	if fmtID == 0 {
		return false
	}
	r, _, _ := procClipIsFormatAvailable.Call(uintptr(fmtID))
	return r != 0
}

// NativeClipboardHasImage 零锁快速探测 Windows 剪贴板当前是否包含任意图片格式（PNG/DIB/DIBV5/BITMAP/JPEG/GIF/WebP/BMP/SVG）。
func NativeClipboardHasImage() bool {
	fmts := getWinClipFormats()
	for _, id := range []uint32{
		fmts.png, fmts.imagePNG,
		winCFDIBV5, winCFDIB, winCFBitmap,
		fmts.jfif, fmts.imageJPEG,
		fmts.imageWebP, fmts.gif, fmts.imageGIF,
		fmts.imageBMP, fmts.imageSVG,
	} {
		if isWinClipFormatAvailable(id) {
			return true
		}
	}
	return false
}

// NativeClipboardHasFiles 零锁快速探测 Windows 剪贴板当前是否包含 CF_HDROP 本地文件列表。
func NativeClipboardHasFiles() bool {
	return isWinClipFormatAvailable(winCFHDrop)
}

func openWinClipboardWithRetry() bool {
	for i := 0; i < 6; i++ {
		if r, _, _ := procClipOpen.Call(0); r != 0 {
			return true
		}
		if i < 5 {
			time.Sleep(8 * time.Millisecond)
		}
	}
	return false
}

func clipAddrToPtr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func readOpenClipboardHGlobal(fmtID uint32) ([]byte, bool) {
	if fmtID == 0 {
		return nil, false
	}
	h, _, _ := procClipGetData.Call(uintptr(fmtID))
	if h == 0 {
		return nil, false
	}
	sz, _, _ := procClipGlobalSize.Call(h)
	if sz == 0 || sz > winMaxClipReadSize {
		return nil, false
	}
	p, _, _ := procClipGlobalLock.Call(h)
	if p == 0 {
		return nil, false
	}
	defer procClipGlobalUnlock.Call(h)
	return bytes.Clone(unsafe.Slice((*byte)(clipAddrToPtr(p)), sz)), true
}

func firstEnumeratedDIBOrder() []uint32 {
	for f := uintptr(0); ; {
		f, _, _ = procClipEnumFormats.Call(f)
		switch f {
		case 0:
			return []uint32{winCFDIB, winCFDIBV5}
		case winCFDIB:
			return []uint32{winCFDIB, winCFDIBV5}
		case winCFDIBV5:
			return []uint32{winCFDIBV5, winCFDIB}
		}
	}
}

type winGdiBitmap struct {
	BmType       int32
	BmWidth      int32
	BmHeight     int32
	BmWidthBytes int32
	BmPlanes     uint16
	BmBitsPixel  uint16
	BmBits       uintptr
}

type winGdiBitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

func readOpenClipboardHBitmapToPNG() ([]byte, bool) {
	hbm, _, _ := procClipGetData.Call(uintptr(winCFBitmap))
	if hbm == 0 {
		return nil, false
	}
	var bm winGdiBitmap
	if r, _, _ := procClipGetObjectW.Call(hbm, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil, false
	}
	w := int(bm.BmWidth)
	h := int(bm.BmHeight)
	if h < 0 {
		h = -h
	}
	if w <= 0 || h <= 0 || w > maxClipboardPixelMem/4 || h > maxClipboardPixelMem/(4*w) {
		return nil, false
	}
	hdc, _, _ := procClipGetDC.Call(0)
	if hdc == 0 {
		return nil, false
	}
	defer procClipReleaseDC.Call(0, hdc)

	bi := winGdiBitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(winGdiBitmapInfoHeader{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h),
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: dibCompRGB,
	}
	pixels := make([]byte, w*h*4)
	lines, _, _ := procClipGetDIBits.Call(
		hdc,
		hbm,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&pixels[0])),
		uintptr(unsafe.Pointer(&bi)),
		winDIBRGBColors,
	)
	if lines == 0 {
		return nil, false
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	hasAlpha := false
	for y := 0; y < h; y++ {
		rowOff := y * w * 4
		for x := 0; x < w; x++ {
			p := pixels[rowOff+x*4:]
			a := p[3]
			if a != 0 {
				hasAlpha = true
			}
			img.SetNRGBA(x, y, color.NRGBA{R: p[2], G: p[1], B: p[0], A: a})
		}
	}
	if !hasAlpha {
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}

// ReadNativeClipboardImage 从 Windows 原生剪贴板读取图片（支持 PNG/DIBV5/DIB/CF_BITMAP/JPEG/WebP/GIF/BMP/SVG/HTML data-URI），自动重试瞬时剪贴板锁。
func ReadNativeClipboardImage() (ClipboardImagePayload, bool) {
	if !openWinClipboardWithRetry() {
		return ClipboardImagePayload{}, false
	}
	defer procClipClose.Call()

	fmts := getWinClipFormats()

	// 1. 优先读取原生无损 PNG（保留完整 Alpha 通道与原图编码）
	for _, id := range []uint32{fmts.png, fmts.imagePNG} {
		if b, ok := readOpenClipboardHGlobal(id); ok && IsValidPNG(b) {
			return ClipboardImagePayload{Bytes: b, Ext: ".png"}, true
		}
	}

	// 2. 按剪贴板提供者实际放入顺序尝试 CF_DIBV5 / CF_DIB 解码
	for _, id := range firstEnumeratedDIBOrder() {
		if b, ok := readOpenClipboardHGlobal(id); ok {
			if pngBytes, err := DecodeDIBToPNG(b); err == nil && IsValidPNG(pngBytes) {
				return ClipboardImagePayload{Bytes: pngBytes, Ext: ".png"}, true
			}
		}
	}

	// 3. 回退 GDI CF_BITMAP（兼容 PrintScreen、旧版 Win32 截图工具与 RDP）
	if pngBytes, ok := readOpenClipboardHBitmapToPNG(); ok && IsValidPNG(pngBytes) {
		return ClipboardImagePayload{Bytes: pngBytes, Ext: ".png"}, true
	}

	// 4. 尝试其余常见注册图片格式
	for _, cand := range []struct {
		id  uint32
		ext string
	}{
		{fmts.jfif, ".jpg"},
		{fmts.imageJPEG, ".jpg"},
		{fmts.imageWebP, ".webp"},
		{fmts.gif, ".gif"},
		{fmts.imageGIF, ".gif"},
		{fmts.imageBMP, ".bmp"},
		{fmts.imageSVG, ".svg"},
	} {
		if b, ok := readOpenClipboardHGlobal(cand.id); ok {
			if detExt, valid := DetectClipboardImageFormat(b); valid {
				if detExt == ".bmp" {
					if pngBytes, err := BMPBytesToPNG(b); err == nil && IsValidPNG(pngBytes) {
						return ClipboardImagePayload{Bytes: pngBytes, Ext: ".png"}, true
					}
				}
				return ClipboardImagePayload{Bytes: b, Ext: detExt}, true
			}
		}
	}

	// 5. 兜底提取 CF_HTML 中内嵌的 data:image/...;base64,...
	if htmlBytes, ok := readOpenClipboardHGlobal(fmts.html); ok {
		if payload, found := ExtractDataURIImageFromHTML(htmlBytes); found {
			return payload, true
		}
	}
	return ClipboardImagePayload{}, false
}

// ReadNativeClipboardFiles 直接读取 Windows CF_HDROP 文件列表（完整保留本地盘符路径与 \\wsl.localhost UNC 路径）。
func ReadNativeClipboardFiles() ([]string, bool) {
	if !isWinClipFormatAvailable(winCFHDrop) {
		return nil, false
	}
	if !openWinClipboardWithRetry() {
		return nil, false
	}
	defer procClipClose.Call()

	hDrop, _, _ := procClipGetData.Call(uintptr(winCFHDrop))
	if hDrop == 0 {
		return nil, false
	}
	count, _, _ := procClipDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	if count == 0 || count > 4096 {
		return nil, false
	}
	paths := make([]string, 0, count)
	for i := uintptr(0); i < count; i++ {
		n, _, _ := procClipDragQueryFileW.Call(hDrop, i, 0, 0)
		if n == 0 || n > 32768 {
			continue
		}
		buf := make([]uint16, n+1)
		got, _, _ := procClipDragQueryFileW.Call(hDrop, i, uintptr(unsafe.Pointer(&buf[0])), n+1)
		if got == 0 {
			continue
		}
		p := strings.TrimSpace(syscall.UTF16ToString(buf[:got]))
		if p != "" {
			paths = append(paths, filepath.Clean(p))
		}
	}
	return paths, len(paths) > 0
}
