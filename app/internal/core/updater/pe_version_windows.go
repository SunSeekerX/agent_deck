//go:build windows

package updater

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// skipMissingPEVersionInTest 仅限同包多进程测试在复用无 .syso 资源的 go test 真实 PE 二进制时临时放行无版本资源；
// 生产构建恒为 false，且非 PE / 空文件 / 不可读文件在任何模式下均被严格拒绝。
var skipMissingPEVersionInTest bool

type vsFixedFileInfo struct {
	Signature        uint32
	StrucVersion     uint32
	FileVersionMS    uint32
	FileVersionLS    uint32
	ProductVersionMS uint32
	ProductVersionLS uint32
	FileFlagsMask    uint32
	FileFlags        uint32
	FileOS           uint32
	FileType         uint32
	FileSubtype      uint32
	FileDateMS       uint32
	FileDateLS       uint32
}

// validateWindowsPEHeader 严格核验目标文件为可读且格式合法的 Windows PE 可执行映像（DOS MZ 头 + 合法 e_lfanew + PE\0\0 签名）。
func validateWindowsPEHeader(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open executable for PE validation: %w", err)
	}
	defer f.Close()
	var dos [64]byte
	if _, err := io.ReadFull(f, dos[:]); err != nil {
		return fmt.Errorf("invalid Windows PE executable (too short or unreadable): %w", err)
	}
	if dos[0] != 'M' || dos[1] != 'Z' {
		return fmt.Errorf("invalid Windows PE executable: missing MZ header")
	}
	peOffset := int64(binary.LittleEndian.Uint32(dos[60:64]))
	if peOffset < 64 {
		return fmt.Errorf("invalid Windows PE executable: corrupt e_lfanew offset %d", peOffset)
	}
	if _, err := f.Seek(peOffset, io.SeekStart); err != nil {
		return fmt.Errorf("invalid Windows PE executable: seek PE signature failed: %w", err)
	}
	var sig [4]byte
	if _, err := io.ReadFull(f, sig[:]); err != nil {
		return fmt.Errorf("invalid Windows PE executable: truncated PE header: %w", err)
	}
	if sig[0] != 'P' || sig[1] != 'E' || sig[2] != 0 || sig[3] != 0 {
		return fmt.Errorf("invalid Windows PE executable: missing PE\\0\\0 signature")
	}
	return nil
}

// ReadPEFileVersionMajor 读取 Windows PE 文件的 VS_FIXEDFILEINFO 主版本号（如 6.0.0.0 返回 6, true）。
// 若目标文件非 Windows PE 或未嵌入版本资源，返回 (0, false)。
func ReadPEFileVersionMajor(exePath string) (int, bool) {
	p, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, false
	}
	verDLL := syscall.NewLazyDLL("version.dll")
	getSize := verDLL.NewProc("GetFileVersionInfoSizeW")
	getInfo := verDLL.NewProc("GetFileVersionInfoW")
	verQuery := verDLL.NewProc("VerQueryValueW")

	var handle uint32
	sz, _, _ := getSize.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&handle)))
	if sz == 0 {
		return 0, false
	}
	buf := make([]byte, sz)
	ok, _, _ := getInfo.Call(uintptr(unsafe.Pointer(p)), 0, sz, uintptr(unsafe.Pointer(&buf[0])))
	if ok == 0 {
		return 0, false
	}
	root, _ := syscall.UTF16PtrFromString(`\`)
	var fi *vsFixedFileInfo
	var infoLen uint32
	qok, _, _ := verQuery.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(root)),
		uintptr(unsafe.Pointer(&fi)),
		uintptr(unsafe.Pointer(&infoLen)),
	)
	if qok == 0 || fi == nil || uintptr(infoLen) < unsafe.Sizeof(vsFixedFileInfo{}) {
		return 0, false
	}
	if fi.Signature != 0xFEEF04BD {
		return 0, false
	}
	major := int(fi.FileVersionMS >> 16)
	if major <= 0 {
		return 0, false
	}
	return major, true
}

// VerifyExtractedBinaryVersion 对解压/还原出的目标可执行文件执行严格 PE 与版本核验：
//   - 必须可读且具备完整 DOS MZ + PE\0\0 可执行映像头（普通文本、空文件、截断文件一律拒绝）；
//   - 若声明了数字主版本号，必须嵌入合法 VS_FIXEDFILEINFO 且主版本号与声明目标版本一致。
func VerifyExtractedBinaryVersion(exePath, expectedVersion string) error {
	if err := validateWindowsPEHeader(exePath); err != nil {
		return err
	}
	wantNorm := strings.TrimPrefix(strings.TrimSpace(expectedVersion), "v")
	if wantNorm == "" {
		return nil
	}
	wantMajorStr := wantNorm
	if dot := strings.IndexByte(wantMajorStr, '.'); dot > 0 {
		wantMajorStr = wantMajorStr[:dot]
	}
	wantMajor, err := strconv.Atoi(wantMajorStr)
	if err != nil || wantMajor <= 0 {
		return nil
	}
	gotMajor, ok := ReadPEFileVersionMajor(exePath)
	if !ok {
		if skipMissingPEVersionInTest {
			return nil
		}
		return fmt.Errorf("binary PE version resource missing: manifest declares v%s (major %d), refusing unversioned executable", wantNorm, wantMajor)
	}
	if gotMajor != wantMajor {
		return fmt.Errorf("binary PE version mismatch: manifest declares v%s (major %d), but executable reports v%d", wantNorm, wantMajor, gotMajor)
	}
	return nil
}
