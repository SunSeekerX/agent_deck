package hardwareinfo

import (
	"encoding/binary"
	"math"
	"strings"

	"agent_deck/internal/drivers/hwids"
)

// EDIDInfo 保存从显示器 128 字节标准 EDID 块解析出的真实面板品牌、型号、物理尺寸与出厂年份。
type EDIDInfo struct {
	Valid           bool
	PNPCode         string
	Manufacturer    string
	Model           string
	Serial          string
	ProductCode     uint16
	ManufactureYear int
	WidthCM         int
	HeightCM        int
	DiagonalInch    float64
	PreferredWidth  int
	PreferredHeight int
}

// ParseEDID 解析标准 VESA EDID 1.3/1.4 原始字节块（至少 128 字节）。
func ParseEDID(raw []byte) EDIDInfo {
	var out EDIDInfo
	if len(raw) < 128 {
		return out
	}
	// 校验 8 字节 EDID 固定头: 00 FF FF FF FF FF FF 00
	if raw[0] != 0x00 || raw[7] != 0x00 {
		return out
	}
	for i := 1; i <= 6; i++ {
		if raw[i] != 0xFF {
			return out
		}
	}
	out.Valid = true

	// 字节 8..9 为 Big-Endian 压缩的 3 字母 PNP 厂商码（每字母 5 bits，A=1..Z=26）
	mfgWord := binary.BigEndian.Uint16(raw[8:10])
	c1 := byte(((mfgWord >> 10) & 0x1F) + 'A' - 1)
	c2 := byte(((mfgWord >> 5) & 0x1F) + 'A' - 1)
	c3 := byte((mfgWord & 0x1F) + 'A' - 1)
	if c1 >= 'A' && c1 <= 'Z' && c2 >= 'A' && c2 <= 'Z' && c3 >= 'A' && c3 <= 'Z' {
		out.PNPCode = string([]byte{c1, c2, c3})
		out.Manufacturer = resolveDisplayManufacturer(out.PNPCode)
	}

	out.ProductCode = binary.LittleEndian.Uint16(raw[10:12])
	if raw[17] > 0 && raw[17] < 100 {
		out.ManufactureYear = 1990 + int(raw[17])
	}

	// 字节 21..22：屏幕水平/垂直物理尺寸（cm）
	wcm, hcm := int(raw[21]), int(raw[22])
	if wcm > 0 && hcm > 0 {
		out.WidthCM = wcm
		out.HeightCM = hcm
		diag := math.Hypot(float64(wcm), float64(hcm)) / 2.54
		out.DiagonalInch = math.Round(diag*10) / 10
	}

	// 4 个 18 字节描述符块（偏移 54, 72, 90, 108）
	for off := 54; off <= 108; off += 18 {
		blk := raw[off : off+18]
		if blk[0] == 0 && blk[1] == 0 {
			// Monitor Descriptor
			switch blk[3] {
			case 0xFC: // Monitor Name
				if name := cleanEDIDDescriptorText(blk[5:18]); name != "" && out.Model == "" {
					out.Model = name
				}
			case 0xFF: // Monitor Serial
				if ser := cleanEDIDDescriptorText(blk[5:18]); ser != "" && out.Serial == "" {
					out.Serial = ser
				}
			}
		} else if out.PreferredWidth == 0 {
			// Detailed Timing Descriptor
			hActive := int(blk[2]) | (int(blk[4]&0xF0) << 4)
			vActive := int(blk[5]) | (int(blk[7]&0xF0) << 4)
			if hActive >= 640 && vActive >= 480 {
				out.PreferredWidth = hActive
				out.PreferredHeight = vActive
			}
			// 若全局物理尺寸未填，可用 DTD 中的 mm 尺寸回退计算对角英寸
			if out.DiagonalInch == 0 {
				hMM := int(blk[12]) | (int(blk[14]&0xF0) << 4)
				vMM := int(blk[13]) | (int(blk[14]&0x0F) << 8)
				if hMM > 100 && vMM > 80 {
					diag := math.Hypot(float64(hMM), float64(vMM)) / 25.4
					out.DiagonalInch = math.Round(diag*10) / 10
				}
			}
		}
	}
	return out
}

func cleanEDIDDescriptorText(raw []byte) string {
	var b strings.Builder
	for _, ch := range raw {
		if ch == 0x0A || ch == 0x00 {
			break
		}
		if ch >= 0x20 && ch <= 0x7E {
			b.WriteByte(ch)
		}
	}
	return strings.TrimSpace(b.String())
}

func resolveDisplayManufacturer(pnp string) string {
	code := strings.ToUpper(strings.TrimSpace(pnp))
	if code == "" {
		return ""
	}
	// 优先使用友好简称，回退到离线 pnp.ids.gz 权威库
	switch code {
	case "DEL":
		return "Dell"
	case "GSM", "LGD":
		return "LG"
	case "SAM", "SDC":
		return "Samsung"
	case "AUS", "ACI":
		return "ASUS"
	case "MSI":
		return "MSI"
	case "AOC":
		return "AOC"
	case "BNQ":
		return "BenQ"
	case "ACR":
		return "Acer"
	case "LEN":
		return "Lenovo"
	case "HPN", "HWP":
		return "HP"
	case "PHL":
		return "Philips"
	case "VSC":
		return "ViewSonic"
	case "GBT":
		return "GIGABYTE"
	case "HKC":
		return "HKC"
	case "BOE":
		return "BOE"
	case "CSO", "CSW":
		return "CSOT"
	case "AUO":
		return "AUO"
	case "CMN":
		return "Innolux"
	case "APP":
		return "Apple"
	case "XMI":
		return "Xiaomi"
	case "HUA", "HWV":
		return "Huawei"
	case "KTC":
		return "KTC"
	case "SGT", "SNY":
		return "Sony"
	case "EIZ":
		return "EIZO"
	}
	if name := hwids.LookupPNP(code); name != "" {
		return name
	}
	return code
}
