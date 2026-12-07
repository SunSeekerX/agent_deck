package registry

import (
	"encoding/binary"
	"io"
	"os"
	"strings"
	"sync"
)

const (
	peSubsystemWindowsGUI   uint16 = 2
	peOptionalHeaderMagic32 uint16 = 0x10b
	peOptionalHeaderMagic64 uint16 = 0x20b

	peSubsystemCacheMaxEntries = 256
)

type peSubsystemCacheEntry struct {
	modTimeNano int64
	size        int64
	isGUI       bool
	known       bool
}

var (
	peSubsystemCacheMu sync.RWMutex
	peSubsystemCache   = map[string]peSubsystemCacheEntry{}
)

// parsePESubsystem 仅读取最多 160 字节（64 字节 DOS 头 + 96 字节 PE/COFF/OptionalHeader 前缀）
// 直接提取 IMAGE_OPTIONAL_HEADER{32,64}.Subsystem（在 PE32 与 PE32+ 中均固定位于 OptionalHeader 偏移 68），
// 替代解析完整节表/符号表的 debug/pe.Open。
func parsePESubsystem(r io.ReaderAt) (uint16, bool) {
	if r == nil {
		return 0, false
	}
	var dosHdr [64]byte
	if _, err := r.ReadAt(dosHdr[:], 0); err != nil {
		return 0, false
	}
	if dosHdr[0] != 'M' || dosHdr[1] != 'Z' {
		return 0, false
	}
	peOffset := int64(binary.LittleEndian.Uint32(dosHdr[0x3c:0x40]))
	if peOffset < 64 || peOffset > 16<<20 {
		return 0, false
	}
	// 4 字节 "PE\0\0" + 20 字节 COFF FileHeader + 72 字节 OptionalHeader 前缀（覆盖偏移 68..70 的 Subsystem 字段）
	var peHdr [96]byte
	if _, err := r.ReadAt(peHdr[:], peOffset); err != nil {
		return 0, false
	}
	if peHdr[0] != 'P' || peHdr[1] != 'E' || peHdr[2] != 0 || peHdr[3] != 0 {
		return 0, false
	}
	sizeOfOpt := binary.LittleEndian.Uint16(peHdr[20:22])
	if sizeOfOpt < 70 {
		return 0, false
	}
	opt := peHdr[24:]
	magic := binary.LittleEndian.Uint16(opt[0:2])
	if magic != peOptionalHeaderMagic32 && magic != peOptionalHeaderMagic64 {
		return 0, false
	}
	subsystem := binary.LittleEndian.Uint16(opt[68:70])
	return subsystem, true
}

// isPEWindowsGUIExecutableCached 以 (path, mtime, size) 为键缓存极简 PE Subsystem 探测结果。
func isPEWindowsGUIExecutableCached(exePath string) (isGUI bool, known bool) {
	trimmed := strings.TrimSpace(exePath)
	if trimmed == "" {
		return false, false
	}
	info, err := os.Stat(trimmed)
	if err != nil || info.IsDir() {
		return false, false
	}
	key := cleanComparePath(trimmed)
	mtime := info.ModTime().UnixNano()
	size := info.Size()

	peSubsystemCacheMu.RLock()
	if cached, ok := peSubsystemCache[key]; ok && cached.modTimeNano == mtime && cached.size == size {
		peSubsystemCacheMu.RUnlock()
		return cached.isGUI, cached.known
	}
	peSubsystemCacheMu.RUnlock()

	f, err := os.Open(trimmed)
	if err != nil {
		return false, false
	}
	sub, ok := parsePESubsystem(f)
	_ = f.Close()

	entry := peSubsystemCacheEntry{
		modTimeNano: mtime,
		size:        size,
		isGUI:       ok && sub == peSubsystemWindowsGUI,
		known:       ok,
	}
	peSubsystemCacheMu.Lock()
	if len(peSubsystemCache) >= peSubsystemCacheMaxEntries {
		clear(peSubsystemCache)
	}
	peSubsystemCache[key] = entry
	peSubsystemCacheMu.Unlock()
	return entry.isGUI, entry.known
}
