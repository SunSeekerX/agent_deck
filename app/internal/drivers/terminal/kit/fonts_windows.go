//go:build windows

package termkit

import (
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	defaultCharset         = 1 // DEFAULT_CHARSET：枚举全部字符集下的已安装字体
	fixedPitchMask         = 0x03
	fixedPitchVal          = 0x01 // FIXED_PITCH
	lfFaceSize             = 32
	dwriteFactoryTypeShare = 0
)

type logFontW struct {
	Height         int32
	Width          int32
	Escapement     int32
	Orientation    int32
	Weight         int32
	Italic         byte
	Underline      byte
	StrikeOut      byte
	CharSet        byte
	OutPrecision   byte
	ClipPrecision  byte
	Quality        byte
	PitchAndFamily byte
	FaceName       [lfFaceSize]uint16
}

var (
	fontUser32               = windows.NewLazySystemDLL("user32.dll")
	fontGdi32                = windows.NewLazySystemDLL("gdi32.dll")
	fontKernel32             = windows.NewLazySystemDLL("kernel32.dll")
	fontDWrite               = windows.NewLazySystemDLL("dwrite.dll")
	procFontGetDC            = fontUser32.NewProc("GetDC")
	procFontReleaseDC        = fontUser32.NewProc("ReleaseDC")
	procEnumFontFamiliesExW  = fontGdi32.NewProc("EnumFontFamiliesExW")
	procGetUserDefaultLocale = fontKernel32.NewProc("GetUserDefaultLocaleName")
	procDWriteCreateFactory  = fontDWrite.NewProc("DWriteCreateFactory")
	fontEnumMu               sync.Mutex
	fontEnumOnce             sync.Once
	fontEnumCallback         uintptr
	fontEnumCollector        []SystemFont

	iidIDWriteFactory = windows.GUID{
		Data1: 0xb859ee5a, Data2: 0xd838, Data3: 0x4b5b,
		Data4: [8]byte{0xa2, 0xe8, 0x1a, 0xdc, 0x7d, 0x93, 0xdb, 0x48},
	}
	iidIDWriteFont1 = windows.GUID{
		Data1: 0xacd16696, Data2: 0x8c14, Data3: 0x4f5d,
		Data4: [8]byte{0x87, 0x7e, 0xfe, 0x3f, 0xc1, 0xd3, 0x27, 0x37},
	}
)

// listSystemFontsOS 优先使用 DirectWrite GetSystemFontCollection 枚举 Windows 系统与当前用户安装的
// 全部字体（完整无 31 字符截断，同时保留英文规范族名与本地化中文展示名），并辅以 GDI 回退。
func listSystemFontsOS() []SystemFont {
	if dw := listSystemFontsDirectWrite(); len(dw) > 0 {
		return NormalizeFontList(dw)
	}
	if gdi := listSystemFontsGDI(); len(gdi) > 0 {
		return NormalizeFontList(gdi)
	}
	return fallbackSystemFonts()
}

type comVtbl [32]uintptr

type comObject struct {
	vtbl *comVtbl
}

//go:uintptrescapes
func vtblCall(obj *comObject, index int, args ...uintptr) uintptr {
	fn := obj.vtbl[index]
	callArgs := make([]uintptr, 0, len(args)+1)
	callArgs = append(callArgs, uintptr(unsafe.Pointer(obj)))
	callArgs = append(callArgs, args...)
	r1, _, _ := syscall.SyscallN(fn, callArgs...)
	return r1
}

func comRelease(obj *comObject) {
	if obj != nil {
		vtblCall(obj, 2) // IUnknown::Release
	}
}

func currentWindowsLocaleName() string {
	if procGetUserDefaultLocale.Find() != nil {
		return "zh-CN"
	}
	var buf [85]uint16
	r1, _, _ := procGetUserDefaultLocale.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if r1 > 0 {
		if loc := strings.TrimSpace(windows.UTF16ToString(buf[:])); loc != "" {
			return loc
		}
	}
	return "zh-CN"
}

func readDWriteLocalizedString(ls *comObject, locale string) (string, bool) {
	if ls == nil || locale == "" {
		return "", false
	}
	locPtr, err := windows.UTF16PtrFromString(locale)
	if err != nil {
		return "", false
	}
	var idx uint32
	var exists int32
	// IDWriteLocalizedStrings::FindLocaleName (vtbl index 4)
	hr := vtblCall(ls, 4, uintptr(unsafe.Pointer(locPtr)), uintptr(unsafe.Pointer(&idx)), uintptr(unsafe.Pointer(&exists)))
	if int32(hr) < 0 || exists == 0 {
		return "", false
	}
	return readDWriteStringAt(ls, idx)
}

func readDWriteStringAt(ls *comObject, idx uint32) (string, bool) {
	var length uint32
	// IDWriteLocalizedStrings::GetStringLength (vtbl index 7)
	hr := vtblCall(ls, 7, uintptr(idx), uintptr(unsafe.Pointer(&length)))
	if int32(hr) < 0 || length == 0 || length > 512 {
		return "", false
	}
	buf := make([]uint16, length+1)
	// IDWriteLocalizedStrings::GetString (vtbl index 8)
	hr = vtblCall(ls, 8, uintptr(idx), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if int32(hr) < 0 {
		return "", false
	}
	s := strings.TrimSpace(windows.UTF16ToString(buf))
	return s, s != ""
}

func listSystemFontsDirectWrite() []SystemFont {
	if procDWriteCreateFactory.Find() != nil {
		return nil
	}
	var factory *comObject
	hr, _, _ := procDWriteCreateFactory.Call(
		uintptr(dwriteFactoryTypeShare),
		uintptr(unsafe.Pointer(&iidIDWriteFactory)),
		uintptr(unsafe.Pointer(&factory)),
	)
	if int32(hr) < 0 || factory == nil {
		return nil
	}
	defer comRelease(factory)

	var collection *comObject
	// IDWriteFactory::GetSystemFontCollection (vtbl index 3, checkForUpdates=TRUE)
	if int32(vtblCall(factory, 3, uintptr(unsafe.Pointer(&collection)), 1)) < 0 || collection == nil {
		return nil
	}
	defer comRelease(collection)

	// IDWriteFontCollection::GetFontFamilyCount (vtbl index 3)
	count := uint32(vtblCall(collection, 3))
	if count == 0 || count > 16384 {
		return nil
	}

	userLocale := currentWindowsLocaleName()
	out := make([]SystemFont, 0, count)
	for i := uint32(0); i < count; i++ {
		var family *comObject
		// IDWriteFontCollection::GetFontFamily (vtbl index 4)
		if int32(vtblCall(collection, 4, uintptr(i), uintptr(unsafe.Pointer(&family)))) < 0 || family == nil {
			continue
		}

		var names *comObject
		// IDWriteFontFamily::GetFamilyNames (vtbl index 6)
		if int32(vtblCall(family, 6, uintptr(unsafe.Pointer(&names)))) >= 0 && names != nil {
			canonical, okEn := readDWriteLocalizedString(names, "en-us")
			if !okEn {
				canonical, _ = readDWriteStringAt(names, 0)
			}
			display, okDisp := readDWriteLocalizedString(names, userLocale)
			if !okDisp && !strings.EqualFold(userLocale, "zh-cn") {
				display, okDisp = readDWriteLocalizedString(names, "zh-cn")
			}
			if canonical == "" {
				canonical = display
			}
			if strings.EqualFold(display, canonical) {
				display = ""
			}

			mono := false
			if canonical != "" && !strings.HasPrefix(canonical, "@") {
				// 检查 IDWriteFont1::IsMonospacedFont（vtbl index 17）精准识别等宽字体
				var font0 *comObject
				if int32(vtblCall(family, 5, 0, uintptr(unsafe.Pointer(&font0)))) >= 0 && font0 != nil {
					var font1 *comObject
					if int32(vtblCall(font0, 0, uintptr(unsafe.Pointer(&iidIDWriteFont1)), uintptr(unsafe.Pointer(&font1)))) >= 0 && font1 != nil {
						mono = vtblCall(font1, 17) != 0
						comRelease(font1)
					}
					comRelease(font0)
				}
				out = append(out, SystemFont{
					Family:      canonical,
					DisplayName: display,
					Monospace:   mono,
				})
			}
			comRelease(names)
		}
		comRelease(family)
	}
	return out
}

// listSystemFontsGDI 通过 Win32 GDI EnumFontFamiliesExW 纯 Go 零 CGO 枚举本机字体作为回退通道
func listSystemFontsGDI() []SystemFont {
	fontEnumOnce.Do(func() {
		fontEnumCallback = syscall.NewCallback(func(lf *logFontW, _ uintptr, _ uint32, _ uintptr) uintptr {
			if lf == nil {
				return 1
			}
			name := windows.UTF16ToString(lf.FaceName[:])
			if name == "" || name[0] == '@' {
				return 1
			}
			mono := (lf.PitchAndFamily & fixedPitchMask) == fixedPitchVal
			fontEnumCollector = append(fontEnumCollector, SystemFont{
				Family:    name,
				Monospace: mono,
			})
			return 1
		})
	})

	fontEnumMu.Lock()
	defer fontEnumMu.Unlock()

	fontEnumCollector = make([]SystemFont, 0, 256)
	hdc, _, _ := procFontGetDC.Call(0)
	if hdc == 0 {
		return nil
	}
	defer procFontReleaseDC.Call(0, hdc)

	var lf logFontW
	lf.CharSet = defaultCharset
	_, _, _ = procEnumFontFamiliesExW.Call(hdc, uintptr(unsafe.Pointer(&lf)), fontEnumCallback, 0, 0)

	collected := fontEnumCollector
	fontEnumCollector = nil
	return collected
}

func fallbackSystemFonts() []SystemFont {
	return NormalizeFontList([]SystemFont{
		{Family: "Maple Mono NF CN", Monospace: true},
		{Family: "Sarasa Term SC Nerd", Monospace: true},
		{Family: "Cascadia Code", Monospace: true},
		{Family: "Cascadia Mono", Monospace: true},
		{Family: "JetBrains Mono", Monospace: true},
		{Family: "Consolas", Monospace: true},
		{Family: "Courier New", Monospace: true},
		{Family: "Microsoft YaHei UI", Monospace: false},
	})
}
