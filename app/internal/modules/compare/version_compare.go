package compare

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// BinaryVersionInfo holds executable version, header, signature, section, and import metadata (BC Version Compare).
type BinaryVersionInfo struct {
	Format          string            `json:"format"` // PE | ELF | Mach-O | Unknown
	Architecture    string            `json:"architecture"`
	Subsystem       string            `json:"subsystem"`
	Timestamp       string            `json:"timestamp"`
	FileSize        int64             `json:"fileSize"`
	SHA256          string            `json:"sha256"`
	FileVersion     string            `json:"fileVersion"`
	ProductVersion  string            `json:"productVersion"`
	SignatureStatus string            `json:"signatureStatus"`
	HasAuthenticode bool              `json:"hasAuthenticode"`
	StringInfo      map[string]string `json:"stringInfo"`
	Imports         []string          `json:"imports"`
	SectionHashes   map[string]string `json:"sectionHashes"`
}

func isVersionBinary(filename string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filename)))
	switch ext {
	case ".exe", ".dll", ".sys", ".ocx", ".scr", ".cpl", ".so", ".dylib":
		return true
	}
	return false
}

// ParseBinaryVersionBytes extracts PE VS_FIXEDFILEINFO + StringFileInfo, ELF, or Mach-O metadata in pure Go.
func ParseBinaryVersionBytes(filename string, raw []byte) BinaryVersionInfo {
	info := BinaryVersionInfo{
		Format:        "Unknown",
		FileSize:      int64(len(raw)),
		StringInfo:    map[string]string{},
		SectionHashes: map[string]string{},
	}
	if len(raw) == 0 {
		return info
	}
	sum := sha256.Sum256(raw)
	info.SHA256 = strings.ToUpper(hex.EncodeToString(sum[:]))

	if len(raw) >= 2 && raw[0] == 'M' && raw[1] == 'Z' {
		if parsePEVersionInfo(raw, &info) {
			return info
		}
	}
	if len(raw) >= 4 && string(raw[:4]) == "\x7fELF" {
		if parseELFInfo(raw, &info) {
			return info
		}
	}
	if parseMachOInfo(raw, &info) {
		return info
	}
	_ = filename
	return info
}

func parsePEVersionInfo(raw []byte, info *BinaryVersionInfo) bool {
	f, err := pe.NewFile(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer f.Close()
	info.Format = "PE (Windows)"
	switch f.FileHeader.Machine {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		info.Architecture = "x86_64 (AMD64)"
	case pe.IMAGE_FILE_MACHINE_I386:
		info.Architecture = "x86 (i386)"
	case pe.IMAGE_FILE_MACHINE_ARM64:
		info.Architecture = "ARM64"
	default:
		info.Architecture = fmt.Sprintf("0x%04X", f.FileHeader.Machine)
	}
	if f.FileHeader.TimeDateStamp > 0 {
		info.Timestamp = time.Unix(int64(f.FileHeader.TimeDateStamp), 0).UTC().Format("2006-01-02 15:04:05 UTC")
	}

	var dirs [16]pe.DataDirectory
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		info.Subsystem = peSubsystemName(h.Subsystem)
		dirs = h.DataDirectory
	case *pe.OptionalHeader64:
		info.Subsystem = peSubsystemName(h.Subsystem)
		dirs = h.DataDirectory
	}
	info.SignatureStatus = "unsigned"
	cert := dirs[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	if cert.Size > 0 {
		info.SignatureStatus = "invalid certificate directory"
		if cert.Size >= 8 && uint64(cert.VirtualAddress)+uint64(cert.Size) <= uint64(len(raw)) {
			info.SignatureStatus = verifySignature(raw)
			info.HasAuthenticode = info.SignatureStatus == "verified"
		}
	}
	info.Imports = peImports(raw, f, dirs[pe.IMAGE_DIRECTORY_ENTRY_IMPORT])
	for _, sec := range f.Sections {
		if sec == nil {
			continue
		}
		if data, derr := sec.Data(); derr == nil {
			h := sha256.Sum256(data)
			info.SectionHashes[sec.Name] = fmt.Sprintf("%d B · %s", len(data), strings.ToUpper(hex.EncodeToString(h[:6])))
			if sec.Name == ".rsrc" {
				extractVSVersionFromBytes(data, info)
			}
		}
	}
	// Fallback scan if version info lives outside standard .rsrc name.
	if info.FileVersion == "" {
		extractVSVersionFromBytes(raw, info)
	}
	return true
}

func peSubsystemName(sub uint16) string {
	switch sub {
	case 1:
		return "Native"
	case 2:
		return "Windows GUI"
	case 3:
		return "Windows CUI (Console)"
	case 10:
		return "EFI Application"
	default:
		return fmt.Sprintf("Subsystem %d", sub)
	}
}

// extractVSVersionFromBytes locates the Windows VS_FIXEDFILEINFO magic (0xFEEF04BD) and UTF-16 StringFileInfo fields.
func extractVSVersionFromBytes(buf []byte, info *BinaryVersionInfo) {
	magic := []byte{0xBD, 0x04, 0xEF, 0xFE}
	idx := bytes.Index(buf, magic)
	if idx >= 0 && idx+52 <= len(buf) {
		fileMS := binary.LittleEndian.Uint32(buf[idx+8 : idx+12])
		fileLS := binary.LittleEndian.Uint32(buf[idx+12 : idx+16])
		prodMS := binary.LittleEndian.Uint32(buf[idx+16 : idx+20])
		prodLS := binary.LittleEndian.Uint32(buf[idx+20 : idx+24])
		info.FileVersion = fmt.Sprintf("%d.%d.%d.%d", fileMS>>16, fileMS&0xFFFF, fileLS>>16, fileLS&0xFFFF)
		info.ProductVersion = fmt.Sprintf("%d.%d.%d.%d", prodMS>>16, prodMS&0xFFFF, prodLS>>16, prodLS&0xFFFF)
	}

	// Scan well-known StringFileInfo keys encoded in UTF-16LE inside the version resource block.
	windowStart := 0
	windowEnd := len(buf)
	if idx >= 0 {
		windowStart = idx
		windowEnd = min(len(buf), idx+8192)
	}
	region := buf[windowStart:windowEnd]
	for _, key := range []string{
		"CompanyName", "FileDescription", "FileVersion", "InternalName",
		"LegalCopyright", "OriginalFilename", "ProductName", "ProductVersion", "Comments",
	} {
		if val := findUTF16VersionString(region, key); val != "" {
			info.StringInfo[key] = val
		}
	}
}

func findUTF16VersionString(region []byte, key string) string {
	u16 := utf16.Encode([]rune(key))
	needle := make([]byte, len(u16)*2+2)
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(needle[i*2:], v)
	}
	// Trailing null uint16.
	pos := bytes.Index(region, needle)
	if pos < 0 {
		return ""
	}
	valPos := pos + len(needle)
	// Align to 4-byte boundary per VS_VERSION_INFO spec.
	for valPos < len(region) && valPos%4 != 0 && region[valPos] == 0 {
		valPos++
	}
	// Skip extra zero padding uint16s (up to 4 bytes).
	for skipped := 0; skipped < 4 && valPos+2 <= len(region) && region[valPos] == 0 && region[valPos+1] == 0; skipped += 2 {
		valPos += 2
	}
	var chars []uint16
	for valPos+2 <= len(region) && len(chars) < 256 {
		ch := binary.LittleEndian.Uint16(region[valPos : valPos+2])
		if ch == 0 {
			break
		}
		chars = append(chars, ch)
		valPos += 2
	}
	if len(chars) == 0 {
		return ""
	}
	return strings.TrimSpace(string(utf16.Decode(chars)))
}

func parseELFInfo(raw []byte, info *BinaryVersionInfo) bool {
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer f.Close()
	info.Format = "ELF (Linux/Unix)"
	info.Architecture = f.Machine.String()
	info.Subsystem = f.Type.String()
	if libs, err := f.ImportedLibraries(); err == nil {
		sort.Strings(libs)
		info.Imports = libs
	}
	for _, sec := range f.Sections {
		if sec == nil || sec.Name == "" || sec.Type == elf.SHT_NOBITS {
			continue
		}
		if data, derr := sec.Data(); derr == nil {
			h := sha256.Sum256(data)
			info.SectionHashes[sec.Name] = fmt.Sprintf("%d B · %s", len(data), strings.ToUpper(hex.EncodeToString(h[:6])))
		}
	}
	return true
}

func parseMachOInfo(raw []byte, info *BinaryVersionInfo) bool {
	f, err := macho.NewFile(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	defer f.Close()
	info.Format = "Mach-O (macOS)"
	info.Architecture = f.Cpu.String()
	info.Subsystem = f.Type.String()
	if libs, err := f.ImportedLibraries(); err == nil {
		sort.Strings(libs)
		info.Imports = libs
	}
	return true
}

// CompareBinaryVersions compares two executable/library BinaryVersionInfo profiles into structured rows.
func CompareBinaryVersions(leftLabel, rightLabel string, l, r BinaryVersionInfo) *StructuredCompareResult {
	rows := []StructuredRow{
		makeStructRow("Fixed Version", "File Version", l.FileVersion, r.FileVersion, false),
		makeStructRow("Fixed Version", "Product Version", l.ProductVersion, r.ProductVersion, false),
		makeStructRow("Header", "Format", l.Format, r.Format, false),
		makeStructRow("Header", "Architecture", l.Architecture, r.Architecture, false),
		makeStructRow("Header", "Subsystem / Type", l.Subsystem, r.Subsystem, false),
		makeStructRow("Header", "Link Timestamp", l.Timestamp, r.Timestamp, false),
		makeStructRow("Header", "File Size", fmt.Sprintf("%d B", l.FileSize), fmt.Sprintf("%d B", r.FileSize), false),
		makeStructRow("Header", "Authenticode", l.SignatureStatus, r.SignatureStatus, false),
		makeStructRow("Header", "SHA256", l.SHA256, r.SHA256, false),
	}

	strKeys := map[string]bool{}
	for k := range l.StringInfo {
		strKeys[k] = true
	}
	for k := range r.StringInfo {
		strKeys[k] = true
	}
	var sortedStr []string
	for k := range strKeys {
		sortedStr = append(sortedStr, k)
	}
	sort.Strings(sortedStr)
	for _, k := range sortedStr {
		rows = append(rows, makeStructRow("StringFileInfo", k, l.StringInfo[k], r.StringInfo[k], false))
	}

	// Imported DLLs / Shared libraries
	impSet := map[string]bool{}
	lImp, rImp := map[string]bool{}, map[string]bool{}
	for _, lib := range l.Imports {
		impSet[lib] = true
		lImp[lib] = true
	}
	for _, lib := range r.Imports {
		impSet[lib] = true
		rImp[lib] = true
	}
	var sortedImps []string
	for k := range impSet {
		sortedImps = append(sortedImps, k)
	}
	sort.Strings(sortedImps)
	for _, lib := range sortedImps {
		lv, rv := "", ""
		if lImp[lib] {
			lv = "imported"
		}
		if rImp[lib] {
			rv = "imported"
		}
		rows = append(rows, makeStructRow("Imports", lib, lv, rv, false))
	}

	// Binary sections
	secSet := map[string]bool{}
	for k := range l.SectionHashes {
		secSet[k] = true
	}
	for k := range r.SectionHashes {
		secSet[k] = true
	}
	var sortedSecs []string
	for k := range secSet {
		sortedSecs = append(sortedSecs, k)
	}
	sort.Strings(sortedSecs)
	for _, sec := range sortedSecs {
		rows = append(rows, makeStructRow("Sections", sec, l.SectionHashes[sec], r.SectionHashes[sec], false))
	}

	return finalizeStructuredResult(SessionVersion, leftLabel, rightLabel, rows)
}

func peImports(data []byte, f *pe.File, dir pe.DataDirectory) []string {
	if dir.VirtualAddress == 0 || dir.Size == 0 {
		return nil
	}
	at := func(rva uint32) []byte {
		for _, s := range f.Sections {
			if s == nil || rva < s.VirtualAddress || rva-s.VirtualAddress >= s.Size {
				continue
			}
			pos := uint64(s.Offset) + uint64(rva-s.VirtualAddress)
			end := min(uint64(len(data)), uint64(s.Offset)+uint64(s.Size))
			if pos >= end {
				return nil
			}
			return data[pos:end]
		}
		return nil
	}
	b := at(dir.VirtualAddress)
	b = b[:min(len(b), int(dir.Size))]
	var libs []string
	seen := map[string]bool{}
	for len(b) >= 20 {
		name := binary.LittleEndian.Uint32(b[12:16])
		if name == 0 {
			break
		}
		raw := at(name)
		end := bytes.IndexByte(raw[:min(len(raw), 4096)], 0)
		if end > 0 {
			lib := string(raw[:end])
			if !seen[lib] {
				libs = append(libs, lib)
				seen[lib] = true
			}
		}
		b = b[20:]
	}
	sort.Strings(libs)
	return libs
}
