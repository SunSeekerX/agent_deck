package hardwareinfo

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// SMBIOSInfo 保存从 Windows RSMB 原始固件表解析出的静态硬件规格。
type SMBIOSInfo struct {
	MajorVersion uint8
	MinorVersion uint8
	Board        SystemBoardInfo
	CPUSocket    string
	CPUVendor    string
	CPUName      string
	CPUMaxMHz    int
	CPUCurMHz    int
	CPUCores     int
	CPUThreads   int
	TotalSlots   int
	Modules      []MemoryModule
}

// ParseSMBIOSRaw 解析 GetSystemFirmwareTable('RSMB', 0, ...) 返回的 RawSMBIOSData 结构。
// RawSMBIOSData 布局：
//
//	byte[0]: Used20CallingMethod
//	byte[1]: SMBIOSMajorVersion
//	byte[2]: SMBIOSMinorVersion
//	byte[3]: DmiRevision
//	byte[4..7]: Length (uint32 LE)
//	byte[8..8+Length]: SMBIOS structure table
func ParseSMBIOSRaw(raw []byte) SMBIOSInfo {
	var out SMBIOSInfo
	if len(raw) < 8 {
		return out
	}
	out.MajorVersion = raw[1]
	out.MinorVersion = raw[2]
	tableLen := int(binary.LittleEndian.Uint32(raw[4:8]))
	table := raw[8:]
	if tableLen > 0 && tableLen < len(table) {
		table = table[:tableLen]
	}
	return ParseSMBIOSTable(table, out.MajorVersion, out.MinorVersion)
}

// ParseSMBIOSTable 解析纯 SMBIOS 结构表字节流（零系统调用，便于跨平台单测）。
func ParseSMBIOSTable(table []byte, major, minor uint8) SMBIOSInfo {
	out := SMBIOSInfo{
		MajorVersion: major,
		MinorVersion: minor,
	}
	pos := 0
	for pos+4 <= len(table) {
		structType := table[pos]
		structLen := int(table[pos+1])
		if structLen < 4 || pos+structLen > len(table) {
			break
		}
		formatted := table[pos : pos+structLen]
		strStart := pos + structLen
		stringsList, nextPos := readSMBIOSStrings(table, strStart)
		if nextPos <= pos {
			break
		}
		pos = nextPos

		if structType == 127 { // End-of-Table
			break
		}
		strAt := func(idx byte) string {
			if idx == 0 || int(idx) > len(stringsList) {
				return ""
			}
			return cleanSMBIOSPlaceholder(stringsList[idx-1])
		}

		switch structType {
		case 0: // BIOS Information
			if structLen >= 9 {
				if v := strAt(formatted[4]); v != "" {
					out.Board.BIOSVendor = v
				}
				if v := strAt(formatted[5]); v != "" {
					out.Board.BIOSVersion = v
				}
				if v := strAt(formatted[8]); v != "" {
					out.Board.BIOSDate = v
				}
			}
		case 1: // System Information
			if structLen >= 8 {
				if v := strAt(formatted[4]); v != "" {
					out.Board.Manufacturer = v
				}
				if v := strAt(formatted[5]); v != "" {
					out.Board.Model = v
				}
			}
		case 2: // Baseboard Information
			if structLen >= 8 {
				if v := strAt(formatted[4]); v != "" {
					out.Board.BoardVendor = v
				}
				if v := strAt(formatted[5]); v != "" {
					out.Board.BoardModel = v
				}
				if v := strAt(formatted[6]); v != "" {
					out.Board.BoardVersion = v
				}
			}
		case 3: // System Enclosure / Chassis
			if structLen >= 6 {
				out.Board.ChassisType = smbiosChassisName(formatted[5] & 0x7F)
			}
		case 4: // Processor Information
			if structLen >= 26 {
				// 跳过非 CPU 插槽（Processor Type != 3 Central Processor）或空插槽（Status bit6 == 0）
				procType := formatted[5]
				status := byte(0)
				if structLen > 24 {
					status = formatted[24]
				}
				if procType != 3 || (structLen > 24 && (status&0x40) == 0) {
					continue
				}
				if out.CPUSocket == "" {
					out.CPUSocket = strAt(formatted[4])
				}
				if out.CPUVendor == "" {
					out.CPUVendor = strAt(formatted[7])
				}
				if out.CPUName == "" {
					out.CPUName = strAt(formatted[16])
				}
				if structLen >= 24 {
					maxMHz := int(binary.LittleEndian.Uint16(formatted[20:22]))
					curMHz := int(binary.LittleEndian.Uint16(formatted[22:24]))
					if maxMHz > out.CPUMaxMHz && maxMHz < 20000 {
						out.CPUMaxMHz = maxMHz
					}
					if curMHz > out.CPUCurMHz && curMHz < 20000 {
						out.CPUCurMHz = curMHz
					}
				}
				if structLen >= 38 {
					cores := int(formatted[35])
					threads := int(formatted[37])
					if structLen >= 48 {
						if c2 := int(binary.LittleEndian.Uint16(formatted[42:44])); c2 > 0 {
							cores = c2
						}
						if t2 := int(binary.LittleEndian.Uint16(formatted[46:48])); t2 > 0 {
							threads = t2
						}
					}
					out.CPUCores += cores
					out.CPUThreads += threads
				}
			}
		case 16: // Physical Memory Array
			if structLen >= 15 {
				// Use == 0x03 (System Memory)
				if formatted[5] == 0x03 {
					slots := int(binary.LittleEndian.Uint16(formatted[13:15]))
					if slots > 0 && slots <= 64 {
						out.TotalSlots += slots
					}
				}
			}
		case 17: // Memory Device
			if structLen < 21 {
				continue
			}
			sizeRaw := binary.LittleEndian.Uint16(formatted[12:14])
			if sizeRaw == 0 || sizeRaw == 0xFFFF {
				continue // 空插槽或未知容量
			}
			var sizeBytes uint64
			if sizeRaw == 0x7FFF && structLen >= 32 {
				extMB := uint64(binary.LittleEndian.Uint32(formatted[28:32]) & 0x7FFFFFFF)
				sizeBytes = extMB * 1024 * 1024
			} else if (sizeRaw & 0x8000) != 0 {
				kb := uint64(sizeRaw & 0x7FFF)
				sizeBytes = kb * 1024
			} else {
				mb := uint64(sizeRaw)
				sizeBytes = mb * 1024 * 1024
			}
			if sizeBytes == 0 {
				continue
			}

			mod := MemoryModule{
				SizeBytes:  sizeBytes,
				FormFactor: smbiosFormFactorName(formatted[14]),
				Slot:       strAt(formatted[16]),
				Bank:       strAt(formatted[17]),
				Type:       smbiosMemoryTypeName(formatted[18]),
			}
			if mod.Slot == "" {
				mod.Slot = fmt.Sprintf("DIMM %d", len(out.Modules)+1)
			}
			if structLen >= 23 {
				spd := int(binary.LittleEndian.Uint16(formatted[21:23]))
				if spd > 0 && spd < 0xFFFF {
					mod.SpeedMTs = spd
				}
			}
			if structLen >= 27 {
				mod.Manufacturer = normalizeMemoryVendor(strAt(formatted[23]))
				mod.PartNumber = strAt(formatted[26])
			}
			if structLen >= 34 {
				cfgSpd := int(binary.LittleEndian.Uint16(formatted[32:34]))
				if cfgSpd > 0 && cfgSpd < 0xFFFF {
					mod.ConfiguredMTs = cfgSpd
				}
			}
			if structLen >= 40 {
				if v := int(binary.LittleEndian.Uint16(formatted[38:40])); v > 0 && v < 10000 {
					mod.VoltageMV = v
				}
			}
			// SMBIOS 3.2+ 扩展速率字段（>= 65535 MT/s）
			if structLen >= 92 {
				if mod.SpeedMTs == 0 {
					if ext := int(binary.LittleEndian.Uint32(formatted[84:88])); ext > 0 && ext < 50000 {
						mod.SpeedMTs = ext
					}
				}
				if mod.ConfiguredMTs == 0 {
					if ext := int(binary.LittleEndian.Uint32(formatted[88:92])); ext > 0 && ext < 50000 {
						mod.ConfiguredMTs = ext
					}
				}
			}
			if mod.ConfiguredMTs == 0 {
				mod.ConfiguredMTs = mod.SpeedMTs
			}
			out.Modules = append(out.Modules, mod)
		}
	}
	if out.TotalSlots < len(out.Modules) {
		out.TotalSlots = len(out.Modules)
	}
	return out
}

func readSMBIOSStrings(table []byte, start int) ([]string, int) {
	if start >= len(table) {
		return nil, len(table)
	}
	if start+1 < len(table) && table[start] == 0 && table[start+1] == 0 {
		return nil, start + 2
	}
	var out []string
	i := start
	for i < len(table) {
		if table[i] == 0 {
			return out, i + 1
		}
		end := i
		for end < len(table) && table[end] != 0 {
			end++
		}
		out = append(out, string(table[i:end]))
		i = end + 1
		if i < len(table) && table[i] == 0 {
			return out, i + 1
		}
	}
	return out, len(table)
}

func cleanSMBIOSPlaceholder(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	switch low {
	case "to be filled by o.e.m.",
		"default string",
		"system product name",
		"system manufacturer",
		"system version",
		"baseboard manufacturer",
		"baseboard product",
		"not specified",
		"not provided",
		"unknown",
		"none",
		"n/a",
		"00000000",
		"xxxxxxxx":
		return ""
	}
	return s
}

func smbiosChassisName(code byte) string {
	switch code {
	case 3:
		return "Desktop"
	case 4:
		return "Low Profile Desktop"
	case 6:
		return "Mini Tower"
	case 7:
		return "Tower"
	case 8, 9, 10, 14:
		return "Laptop"
	case 13:
		return "All-in-One"
	case 17, 23:
		return "Server"
	case 30:
		return "Tablet"
	case 31, 32:
		return "Convertible"
	case 35:
		return "Mini PC"
	default:
		return ""
	}
}

func smbiosFormFactorName(code byte) string {
	switch code {
	case 0x09:
		return "DIMM"
	case 0x0D:
		return "SODIMM"
	case 0x0F:
		return "FB-DIMM"
	case 0x0C:
		return "RIMM"
	case 0x0B:
		return "Row of chips"
	default:
		return ""
	}
}

func smbiosMemoryTypeName(code byte) string {
	switch code {
	case 0x12:
		return "DDR"
	case 0x13:
		return "DDR2"
	case 0x18:
		return "DDR3"
	case 0x1A:
		return "DDR4"
	case 0x1B:
		return "LPDDR"
	case 0x1C:
		return "LPDDR2"
	case 0x1D:
		return "LPDDR3"
	case 0x1E:
		return "LPDDR4"
	case 0x22:
		return "DDR5"
	case 0x23:
		return "LPDDR5"
	default:
		return ""
	}
}

func normalizeMemoryVendor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	upper := strings.ToUpper(strings.TrimPrefix(s, "0X"))
	switch upper {
	case "80AD", "AD00", "00AD", "01AD", "HYNIX", "HYUNDAI ELECTRONICS":
		return "SK Hynix"
	case "80CE", "CE00", "00CE", "SAMSUNG":
		return "Samsung"
	case "802C", "2C00", "002C", "MICRON", "MICRON TECHNOLOGY":
		return "Micron"
	case "0198", "9801", "KINGSTON":
		return "Kingston"
	case "029E", "9E02", "CORSAIR":
		return "Corsair"
	case "04CD", "CD04", "G.SKILL", "G SKILL":
		return "G.Skill"
	case "859B", "9B85", "CRUCIAL", "CRUCIAL TECHNOLOGY":
		return "Crucial"
	case "04CB", "CB04", "ADATA", "A-DATA TECHNOLOGY":
		return "ADATA"
	case "04EF", "EF04", "TEAM GROUP", "TEAMGROUP":
		return "TeamGroup"
	case "0702", "GLOWAY":
		return "Gloway"
	case "86D5", "CXMT", "CHANGXIN":
		return "CXMT"
	case "017A", "APACER":
		return "Apacer"
	case "02FE", "ELPIDA":
		return "Elpida"
	case "059B", "NETAC":
		return "Netac"
	case "06C1", "ASGARD":
		return "Asgard"
	case "0420", "LEXAR":
		return "Lexar"
	}
	if strings.Contains(upper, "HYNIX") {
		return "SK Hynix"
	}
	if strings.Contains(upper, "SAMSUNG") {
		return "Samsung"
	}
	if strings.Contains(upper, "MICRON") {
		return "Micron"
	}
	if strings.Contains(upper, "KINGSTON") {
		return "Kingston"
	}
	if strings.Contains(upper, "CORSAIR") {
		return "Corsair"
	}
	if strings.Contains(upper, "CRUCIAL") {
		return "Crucial"
	}
	return s
}
