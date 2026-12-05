package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"agent_deck/internal/kit/appicon"
)

// 生成 app/assets 正式/开发双套超采样图标，并按需生成带 RT_VERSION 与 DPI 清单的 Windows .syso
func main() {
	var (
		writeSyso bool
		sysoOnly  bool
		devSyso   bool
		version   string
	)
	flag.BoolVar(&writeSyso, "syso", false, "同时生成 app/rsrc_windows_amd64.syso（仅建议正式构建期临时使用，避免覆盖 mygo dev 自动资源）")
	flag.BoolVar(&sysoOnly, "syso-only", false, "仅生成 .syso，不重写 assets 目录下的 PNG 图标")
	flag.BoolVar(&devSyso, "dev-syso", false, "生成带 DEV 徽章图标与 AgentDeck Dev 描述的 .syso")
	flag.StringVar(&version, "version", "1", "写入 Windows RT_VERSION 资源的应用版本号")
	flag.Parse()

	appDir, err := os.Getwd()
	if err != nil {
		panic(err)
	}

	assetsDir := filepath.Join(appDir, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		panic(err)
	}

	var png256, png32 []byte
	if !sysoOnly {
		png256 = appicon.RenderAppIconPNG(256)
		iconPNGPath := filepath.Join(assetsDir, "icon.png")
		if err := os.WriteFile(iconPNGPath, png256, 0o644); err != nil {
			panic(err)
		}

		png32 = appicon.RenderAppIconPNG(32)
		trayPNGPath := filepath.Join(assetsDir, "tray_icon.png")
		if err := os.WriteFile(trayPNGPath, png32, 0o644); err != nil {
			panic(err)
		}

		// icon-dev.png 为 MyGo CLI devIcon() 固定识别文件名；托盘开发图标沿用下划线命名
		dev256 := appicon.RenderDevAppIconPNG(256)
		devIconPath := filepath.Join(assetsDir, "icon-dev.png")
		if err := os.WriteFile(devIconPath, dev256, 0o644); err != nil {
			panic(err)
		}

		dev32 := appicon.RenderDevAppIconPNG(32)
		devTrayPath := filepath.Join(assetsDir, "tray_icon_dev.png")
		if err := os.WriteFile(devTrayPath, dev32, 0o644); err != nil {
			panic(err)
		}

		fmt.Printf("已生成 AgentDeck 正式与开发版图标资源:\n  PNG:      %s (%d bytes)\n  TRAY:     %s (%d bytes)\n  DEV PNG:  %s (%d bytes)\n  DEV TRAY: %s (%d bytes)\n",
			iconPNGPath, len(png256), trayPNGPath, len(png32), devIconPath, len(dev256), devTrayPath, len(dev32))
	}

	if writeSyso || sysoOnly {
		sizes := []int{16, 24, 32, 48, 64, 128, 256}
		images := make([][]byte, len(sizes))
		renderFn := appicon.RenderAppIconPNG
		productName := "AgentDeck"
		originalFile := "agent_deck.exe"
		if devSyso {
			renderFn = appicon.RenderDevAppIconPNG
			productName = "AgentDeck Dev"
			originalFile = "AgentDeck Dev.exe"
		}
		for i, sz := range sizes {
			if !devSyso && sz == 256 && len(png256) > 0 {
				images[i] = png256
				continue
			}
			if !devSyso && sz == 32 && len(png32) > 0 {
				images[i] = png32
				continue
			}
			images[i] = renderFn(sz)
		}
		verBlock := buildVersionInfo(productName, originalFile, strings.TrimSpace(version))
		syso, err := buildWindowsSysoAMD64(sizes, images, verBlock)
		if err != nil {
			panic(err)
		}
		sysoPath := filepath.Join(appDir, "rsrc_windows_amd64.syso")
		if err := os.WriteFile(sysoPath, syso, 0o644); err != nil {
			panic(err)
		}
		fmt.Printf("  SYSO:     %s (%d bytes, product=%s, version=%s)\n", sysoPath, len(syso), productName, version)
	}
}

func buildWindowsSysoAMD64(sizes []int, pngImages [][]byte, versionInfo []byte) ([]byte, error) {
	const (
		machineAMD64     uint16 = 0x8664
		relocAMD64Addr32 uint16 = 0x0003
		rtIcon           uint16 = 3
		rtGroupIcon      uint16 = 14
		rtVersion        uint16 = 16
		rtManifest       uint16 = 24
		langZHCN         uint32 = 0x0804
	)

	res := map[uint16]map[uint16][]byte{
		rtIcon:      {},
		rtGroupIcon: {},
		rtManifest:  {1: []byte(windowsManifestXML)},
	}
	if len(versionInfo) > 0 {
		res[rtVersion] = map[uint16][]byte{1: versionInfo}
	}

	var group bytes.Buffer
	_ = binary.Write(&group, binary.LittleEndian, [3]uint16{0, 1, uint16(len(pngImages))})
	for i, img := range pngImages {
		id := uint16(i + 1)
		res[rtIcon][id] = img
		dim := byte(sizes[i])
		if sizes[i] >= 256 {
			dim = 0
		}
		group.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&group, binary.LittleEndian, [2]uint16{1, 32})
		_ = binary.Write(&group, binary.LittleEndian, uint32(len(img)))
		_ = binary.Write(&group, binary.LittleEndian, id)
	}
	res[rtGroupIcon][1] = group.Bytes()

	types := sortedKeys(res)
	dirSize := func(n int) int { return 16 + 8*n }
	size := dirSize(len(types))
	count := 0
	for _, t := range types {
		size += dirSize(len(res[t])) + len(res[t])*dirSize(1)
		count += len(res[t])
	}
	entriesAt := size
	dataAt := entriesAt + 16*count

	raw := make([]byte, dataAt)
	le := binary.LittleEndian
	setDirCount := func(at, n int) {
		le.PutUint16(raw[at+14:], uint16(n))
	}

	var relocs []uint32
	var data bytes.Buffer
	setDirCount(0, len(types))
	next := dirSize(len(types))
	entry := entriesAt

	for i, t := range types {
		le.PutUint32(raw[16+8*i:], uint32(t))
		le.PutUint32(raw[16+8*i+4:], uint32(next)|0x80000000)
		ids := sortedKeys(res[t])
		idDir := next
		setDirCount(idDir, len(ids))
		next += dirSize(len(ids))
		for j, id := range ids {
			le.PutUint32(raw[idDir+16+8*j:], uint32(id))
			le.PutUint32(raw[idDir+16+8*j+4:], uint32(next)|0x80000000)
			setDirCount(next, 1)
			le.PutUint32(raw[next+16:], langZHCN)
			le.PutUint32(raw[next+20:], uint32(entry))
			next += dirSize(1)

			for data.Len()%8 != 0 {
				data.WriteByte(0)
			}
			le.PutUint32(raw[entry:], uint32(dataAt+data.Len()))
			le.PutUint32(raw[entry+4:], uint32(len(res[t][id])))
			relocs = append(relocs, uint32(entry))
			entry += 16
			data.Write(res[t][id])
		}
	}

	raw = append(raw, data.Bytes()...)
	for len(raw)%4 != 0 {
		raw = append(raw, 0)
	}

	var out bytes.Buffer
	const headerSize, sectionHeaderSize = 20, 40
	rawAt := headerSize + sectionHeaderSize
	relocAt := rawAt + len(raw)
	symbolsAt := relocAt + 10*len(relocs)

	_ = binary.Write(&out, le, struct {
		Machine, Sections                   uint16
		Time, Symbols, SymbolCount          uint32
		OptionalHeaderSize, Characteristics uint16
	}{machineAMD64, 1, 0, uint32(symbolsAt), 1, 0, 0})

	_ = binary.Write(&out, le, struct {
		Name                                        [8]byte
		VirtualSize, VirtualAddress, RawSize, RawAt uint32
		RelocAt, LineNumbersAt                      uint32
		Relocs, LineNumbers                         uint16
		Characteristics                             uint32
	}{[8]byte{'.', 'r', 's', 'r', 'c'}, 0, 0, uint32(len(raw)), uint32(rawAt), uint32(relocAt), 0, uint16(len(relocs)), 0, 0x40000040})

	out.Write(raw)
	for _, r := range relocs {
		_ = binary.Write(&out, le, r)
		_ = binary.Write(&out, le, uint32(0))
		_ = binary.Write(&out, le, relocAMD64Addr32)
	}
	out.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(&out, le, uint32(0))
	_ = binary.Write(&out, le, uint16(1))
	_ = binary.Write(&out, le, uint16(0))
	out.Write([]byte{3, 0})
	_ = binary.Write(&out, le, uint32(4))
	return out.Bytes(), nil
}

// buildVersionInfo 构造标准 Windows VS_VERSION_INFO 二进制块（含 FileDescription/ProductName，严格按节点起始 4 字节对齐）
func buildVersionInfo(productName, originalFile, verStr string) []byte {
	verStr = strings.TrimPrefix(strings.TrimSpace(verStr), "v")
	if verStr == "" {
		verStr = "1"
	}
	v := parseVersionQuad(verStr)
	verFull := fmt.Sprintf("%d.%d.%d.%d", v[0], v[1], v[2], v[3])

	fixed := make([]byte, 52)
	le := binary.LittleEndian
	le.PutUint32(fixed[0:], 0xFEEF04BD)                    // dwSignature
	le.PutUint32(fixed[4:], 0x00010000)                    // dwStrucVersion
	le.PutUint32(fixed[8:], uint32(v[0])<<16|uint32(v[1])) // dwFileVersionMS
	le.PutUint32(fixed[12:], uint32(v[2])<<16|uint32(v[3]))
	copy(fixed[16:24], fixed[8:16])      // dwProductVersion
	le.PutUint32(fixed[24:], 0x3F)       // dwFileFlagsMask
	le.PutUint32(fixed[32:], 0x00040004) // dwFileOS: VOS_NT_WINDOWS32
	le.PutUint32(fixed[36:], 1)          // dwFileType: VFT_APP

	entries := [][2]string{
		{"CompanyName", "AgentDeck"},
		{"FileDescription", productName},
		{"FileVersion", verFull},
		{"InternalName", originalFile},
		{"LegalCopyright", "Copyright (c) 2026 AgentDeck"},
		{"OriginalFilename", originalFile},
		{"ProductName", productName},
		{"ProductVersion", verStr},
	}

	makeTable := func(langHex string) verNode {
		children := make([]verNode, 0, len(entries))
		for _, kv := range entries {
			units := utf16.Encode([]rune(kv[1] + "\x00"))
			val := make([]byte, 2*len(units))
			for i, u := range units {
				le.PutUint16(val[2*i:], u)
			}
			children = append(children, verNode{
				key:      kv[0],
				text:     true,
				value:    val,
				valueLen: len(units),
			})
		}
		return verNode{key: langHex, text: true, children: children}
	}

	// 080404b0 = zh-CN Unicode; 040904b0 = en-US Unicode
	translation := []byte{0x04, 0x08, 0xB0, 0x04, 0x09, 0x04, 0xB0, 0x04}
	root := verNode{
		key:      "VS_VERSION_INFO",
		value:    fixed,
		valueLen: len(fixed),
		children: []verNode{
			{
				key:      "StringFileInfo",
				text:     true,
				children: []verNode{makeTable("080404b0"), makeTable("040904b0")},
			},
			{
				key:  "VarFileInfo",
				text: true,
				children: []verNode{
					{key: "Translation", value: translation, valueLen: len(translation)},
				},
			},
		},
	}
	return root.encode()
}

type verNode struct {
	key      string
	text     bool
	value    []byte
	valueLen int
	children []verNode
}

func (n verNode) encode() []byte {
	b := make([]byte, 6)
	for _, u := range utf16.Encode([]rune(n.key + "\x00")) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	pad := func() {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
	}
	pad()
	b = append(b, n.value...)
	for _, child := range n.children {
		pad()
		b = append(b, child.encode()...)
	}
	binary.LittleEndian.PutUint16(b[0:], uint16(len(b)))
	binary.LittleEndian.PutUint16(b[2:], uint16(n.valueLen))
	if n.text {
		binary.LittleEndian.PutUint16(b[4:], 1)
	}
	return b
}

func parseVersionQuad(v string) [4]uint16 {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [4]uint16
	parts := strings.Split(v, ".")
	for i := 0; i < len(parts) && i < 4; i++ {
		if n, err := strconv.Atoi(parts[i]); err == nil && n >= 0 && n <= 65535 {
			out[i] = uint16(n)
		}
	}
	if out == [4]uint16{} {
		out[0] = 1
	}
	return out
}

func sortedKeys[V any](m map[uint16]V) []uint16 {
	keys := make([]uint16, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

const windowsManifestXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="1.0.0.0" processorArchitecture="amd64" name="ssx.AgentDeck" type="win32"/>
  <description>AgentDeck</description>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </windowsSettings>
  </application>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
</assembly>
`
