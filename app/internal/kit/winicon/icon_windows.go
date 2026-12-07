//go:build windows

package winicon

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	shell32IconDLL     = windows.NewLazySystemDLL("shell32.dll")
	user32IconDLL      = windows.NewLazySystemDLL("user32.dll")
	gdi32IconDLL       = windows.NewLazySystemDLL("gdi32.dll")
	procExtractIconExW = shell32IconDLL.NewProc("ExtractIconExW")
	procSHGetFileInfoW = shell32IconDLL.NewProc("SHGetFileInfoW")
	procGetIconInfo    = user32IconDLL.NewProc("GetIconInfo")
	procDestroyIcon    = user32IconDLL.NewProc("DestroyIcon")
	procGetDC          = user32IconDLL.NewProc("GetDC")
	procReleaseDC      = user32IconDLL.NewProc("ReleaseDC")
	procGetObjectW     = gdi32IconDLL.NewProc("GetObjectW")
	procGetDIBits      = gdi32IconDLL.NewProc("GetDIBits")
	procDeleteObject   = gdi32IconDLL.NewProc("DeleteObject")
)

const (
	shgfiIcon      = 0x000000100
	shgfiLargeIcon = 0x000000000
	biRGB          = 0
	dibRGBColors   = 0
	maxDirectPNG   = 2 << 20 // 2 MB 上限保护，防止误读超大图像
)

type shFileInfoW struct {
	HIcon         uintptr
	IIcon         int32
	DwAttributes  uint32
	SzDisplayName [260]uint16
	SzTypeName    [80]uint16
}

type iconInfoWin struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type bitmapHeaderWin struct {
	BmType       int32
	BmWidth      int32
	BmHeight     int32
	BmWidthBytes int32
	BmPlanes     uint16
	BmBitsPixel  uint16
	BmBits       uintptr
}

type bitmapInfoHeaderWin struct {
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

// ExtractIconPNG 纯 Go 零 CGO 从 Windows .exe / .ico / .dll,index 或 AppX Logo .png 提取 RGBA 图标并编码为 PNG。
func ExtractIconPNG(pathSpec string) ([]byte, error) {
	filePath, iconIdx := splitIconPathIndex(pathSpec)
	if filePath == "" {
		return nil, errors.New("empty icon path")
	}

	// 支持直接加载 AppX/MSIX 解析出的 .png Logo 资产
	if strings.EqualFold(filepath.Ext(filePath), ".png") {
		info, err := os.Stat(filePath)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > maxDirectPNG {
			return nil, errors.New("invalid png logo file")
		}
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return nil, err
		}
		if len(raw) < 8 || !bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			return nil, errors.New("not a png file")
		}
		return raw, nil
	}

	var hIcon uintptr
	pPtr, err := windows.UTF16PtrFromString(filePath)
	if err != nil {
		return nil, err
	}

	// 优先按 DisplayIcon 指定索引提取，未命中则回退 SHGetFileInfoW
	var largeIcon uintptr
	cnt, _, _ := procExtractIconExW.Call(
		uintptr(unsafe.Pointer(pPtr)),
		uintptr(iconIdx),
		uintptr(unsafe.Pointer(&largeIcon)),
		0,
		1,
	)
	if cnt > 0 && largeIcon != 0 {
		hIcon = largeIcon
	} else {
		var sfi shFileInfoW
		r, _, _ := procSHGetFileInfoW.Call(
			uintptr(unsafe.Pointer(pPtr)),
			0,
			uintptr(unsafe.Pointer(&sfi)),
			unsafe.Sizeof(sfi),
			shgfiIcon|shgfiLargeIcon,
		)
		if r != 0 && sfi.HIcon != 0 {
			hIcon = sfi.HIcon
		}
	}
	if hIcon == 0 {
		return nil, errors.New("no icon found")
	}
	defer procDestroyIcon.Call(hIcon)

	return hiconToPNG(hIcon)
}

func hiconToPNG(hIcon uintptr) ([]byte, error) {
	var ii iconInfoWin
	ok, _, _ := procGetIconInfo.Call(hIcon, uintptr(unsafe.Pointer(&ii)))
	if ok == 0 {
		return nil, errors.New("GetIconInfo failed")
	}
	if ii.HbmMask != 0 {
		defer procDeleteObject.Call(ii.HbmMask)
	}
	if ii.HbmColor != 0 {
		defer procDeleteObject.Call(ii.HbmColor)
	}
	if ii.HbmColor == 0 {
		return nil, errors.New("monochrome icon without color bitmap")
	}

	var bm bitmapHeaderWin
	if r, _, _ := procGetObjectW.Call(ii.HbmColor, unsafe.Sizeof(bm), uintptr(unsafe.Pointer(&bm))); r == 0 {
		return nil, errors.New("GetObjectW failed")
	}
	w := int(bm.BmWidth)
	h := int(bm.BmHeight)
	if w <= 0 || h <= 0 || w > 256 || h > 256 {
		return nil, errors.New("invalid icon bitmap size")
	}

	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return nil, errors.New("GetDC failed")
	}
	defer procReleaseDC.Call(0, hdc)

	bi := bitmapInfoHeaderWin{
		BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeaderWin{})),
		BiWidth:       int32(w),
		BiHeight:      -int32(h), // top-down DIB
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}
	pixels := make([]byte, w*h*4)
	lines, _, _ := procGetDIBits.Call(
		hdc,
		ii.HbmColor,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&pixels[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
	)
	if lines == 0 {
		return nil, errors.New("GetDIBits color failed")
	}

	// 检查是否存在有效 Alpha 通道（老旧 24 位图标 Alpha 全 0 时回退 AND 掩码还原透明度）
	hasAlpha := false
	for i := 3; i < len(pixels); i += 4 {
		if pixels[i] != 0 {
			hasAlpha = true
			break
		}
	}
	var maskPixels []byte
	if !hasAlpha && ii.HbmMask != 0 {
		maskPixels = make([]byte, w*h*4)
		_, _, _ = procGetDIBits.Call(
			hdc,
			ii.HbmMask,
			0,
			uintptr(h),
			uintptr(unsafe.Pointer(&maskPixels[0])),
			uintptr(unsafe.Pointer(&bi)),
			dibRGBColors,
		)
	}

	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix
	for off := 0; off < len(pixels); off += 4 {
		b, g, r, a := pixels[off], pixels[off+1], pixels[off+2], pixels[off+3]
		if !hasAlpha {
			if len(maskPixels) == len(pixels) && maskPixels[off] > 127 {
				a = 0
			} else {
				a = 255
			}
		}
		pix[off] = r
		pix[off+1] = g
		pix[off+2] = b
		pix[off+3] = a
	}

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func splitIconPathIndex(spec string) (string, int) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", 0
	}
	s = strings.Trim(s, `"`)
	idx := 0
	if comma := strings.LastIndexByte(s, ','); comma > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(s[comma+1:])); err == nil {
			idx = n
			s = strings.Trim(strings.TrimSpace(s[:comma]), `"`)
		}
	}
	return s, idx
}

const iconWorkerCount = 4

type iconExtractJob struct {
	key     string
	onReady func(pathSpec string, pngBytes []byte)
}

// IconPNGCache 为可视行按需异步提取的 Windows 本机图标提供并发安全有界内存缓存与有界工作协程池。
type IconPNGCache struct {
	mu       sync.RWMutex
	entries  map[string][]byte
	failed   map[string]bool
	inflight map[string]bool
	queue    []iconExtractJob
	workers  int
	maxItems int
}

// NewIconPNGCache 创建有界本机图标缓存。
func NewIconPNGCache(maxItems int) *IconPNGCache {
	if maxItems <= 0 {
		maxItems = 256
	}
	return &IconPNGCache{
		entries:  make(map[string][]byte, 64),
		failed:   make(map[string]bool, 64),
		inflight: make(map[string]bool, 16),
		queue:    make([]iconExtractJob, 0, 32),
		maxItems: maxItems,
	}
}

// GetOrSchedule 非阻塞查询已缓存图标 PNG；未命中时投递至有界后台工作池提取并在完成后触发 onReady 回调。
func (c *IconPNGCache) GetOrSchedule(pathSpec string, onReady func(pathSpec string, pngBytes []byte)) ([]byte, bool) {
	key := strings.TrimSpace(pathSpec)
	if key == "" {
		return nil, false
	}
	c.mu.RLock()
	if b, ok := c.entries[key]; ok {
		c.mu.RUnlock()
		return b, true
	}
	if c.failed[key] || c.inflight[key] || len(c.entries) >= c.maxItems {
		c.mu.RUnlock()
		return nil, false
	}
	c.mu.RUnlock()

	c.mu.Lock()
	if b, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return b, true
	}
	maxQueue := max(c.maxItems, 64)
	if c.failed[key] || c.inflight[key] || len(c.entries) >= c.maxItems || len(c.queue) >= maxQueue {
		c.mu.Unlock()
		return nil, false
	}
	c.inflight[key] = true
	c.queue = append(c.queue, iconExtractJob{key: key, onReady: onReady})
	if c.workers < iconWorkerCount {
		c.workers++
		go c.runWorker()
	}
	c.mu.Unlock()
	return nil, false
}

func (c *IconPNGCache) runWorker() {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.workers--
			c.mu.Unlock()
			return
		}
		job := c.queue[0]
		c.queue[0] = iconExtractJob{}
		c.queue = c.queue[1:]
		if len(c.queue) == 0 {
			c.queue = c.queue[:0]
		}
		c.mu.Unlock()

		pngBytes, err := ExtractIconPNG(job.key)
		c.mu.Lock()
		delete(c.inflight, job.key)
		if err != nil || len(pngBytes) == 0 {
			c.failed[job.key] = true
			c.mu.Unlock()
			continue
		}
		if len(c.entries) < c.maxItems {
			c.entries[job.key] = pngBytes
		}
		c.mu.Unlock()
		if job.onReady != nil {
			job.onReady(job.key, pngBytes)
		}
	}
}
