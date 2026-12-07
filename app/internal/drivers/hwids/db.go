package hwids

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"embed"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

//go:embed data/pci.ids.gz data/usb.ids.gz data/pnp.ids.gz
var embeddedDB embed.FS

// Match 描述对一条 Windows 硬件 ID（PCI / USB / HDAUDIO / ACPI / DISPLAY）的离线解析结果。
type Match struct {
	Bus             string `json:"bus"`                       // PCI | USB | HDAUDIO | PNP
	VendorID        string `json:"vendorId,omitempty"`        // 4 位大写十六进制或 3 字母 PNP 码
	DeviceID        string `json:"deviceId,omitempty"`        // 4 位大写十六进制
	SubVendorID     string `json:"subVendorId,omitempty"`     // PCI 子系统厂商 ID
	SubDeviceID     string `json:"subDeviceId,omitempty"`     // PCI 子系统设备 ID
	VendorName      string `json:"vendorName,omitempty"`
	DeviceName      string `json:"deviceName,omitempty"`
	SubVendorName   string `json:"subVendorName,omitempty"`
	SubsystemName   string `json:"subsystemName,omitempty"`
	OfficialSupport *VendorSupport `json:"officialSupport,omitempty"`
}

type pciDeviceRec struct {
	name       string
	subsystems map[uint32]string
}

type pciDatabase struct {
	vendors map[uint16]string
	devices map[uint32]*pciDeviceRec
}

type usbDatabase struct {
	vendors map[uint16]string
	devices map[uint32]string
}

var (
	pciOnce sync.Once
	pciDB   *pciDatabase

	usbOnce sync.Once
	usbDB   *usbDatabase

	pnpOnce sync.Once
	pnpDB   map[string]string
)

var (
	rePCI     = regexp.MustCompile(`(?i)\b(?:PCI|HDAUDIO)\\(?:FUNC_[0-9A-F]+&)?VEN_([0-9A-F]{4})&DEV_([0-9A-F]{4})(?:&SUBSYS_([0-9A-F]{4})([0-9A-F]{4}))?`)
	reUSB     = regexp.MustCompile(`(?i)\bUSB\\VID_([0-9A-F]{4})&PID_([0-9A-F]{4})`)
	rePNPVen  = regexp.MustCompile(`(?i)\b(?:ACPI|DISPLAY|MONITOR|HID)\\(?:VEN_)?([A-Z]{3})([0-9A-F]{4})`)
)

func loadPCI() *pciDatabase {
	pciOnce.Do(func() {
		db := &pciDatabase{
			vendors: make(map[uint16]string, 2800),
			devices: make(map[uint32]*pciDeviceRec, 24000),
		}
		raw, err := embeddedDB.ReadFile("data/pci.ids.gz")
		if err != nil {
			pciDB = db
			return
		}
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			pciDB = db
			return
		}
		defer gz.Close()

		var curVendor uint16
		var hasVendor bool
		var curDev *pciDeviceRec

		sc := bufio.NewScanner(gz)
		sc.Buffer(make([]byte, 0, 64*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			if len(line) == 0 || line[0] == '#' {
				continue
			}
			// PCI 类别段以 "C " 开头，其后均非厂商/设备定义，立即停止扫描节省时间
			if len(line) >= 2 && line[0] == 'C' && line[1] == ' ' {
				break
			}
			if line[0] != '\t' {
				if len(line) < 6 {
					hasVendor = false
					curDev = nil
					continue
				}
				vid, ok := parseHex16(line[:4])
				if !ok {
					hasVendor = false
					curDev = nil
					continue
				}
				curVendor = vid
				hasVendor = true
				curDev = nil
				db.vendors[vid] = strings.TrimSpace(line[4:])
				continue
			}
			if !hasVendor {
				continue
			}
			if len(line) >= 2 && line[1] != '\t' {
				if len(line) < 7 {
					curDev = nil
					continue
				}
				did, ok := parseHex16(line[1:5])
				if !ok {
					curDev = nil
					continue
				}
				rec := &pciDeviceRec{name: strings.TrimSpace(line[5:])}
				db.devices[uint32(curVendor)<<16|uint32(did)] = rec
				curDev = rec
				continue
			}
			if curDev != nil && len(line) >= 13 && line[1] == '\t' && line[6] == ' ' {
				svid, ok1 := parseHex16(line[2:6])
				sdid, ok2 := parseHex16(line[7:11])
				if ok1 && ok2 {
					if curDev.subsystems == nil {
						curDev.subsystems = make(map[uint32]string, 2)
					}
					curDev.subsystems[uint32(svid)<<16|uint32(sdid)] = strings.TrimSpace(line[11:])
				}
			}
		}
		pciDB = db
	})
	return pciDB
}

func loadUSB() *usbDatabase {
	usbOnce.Do(func() {
		db := &usbDatabase{
			vendors: make(map[uint16]string, 3800),
			devices: make(map[uint32]string, 22000),
		}
		raw, err := embeddedDB.ReadFile("data/usb.ids.gz")
		if err != nil {
			usbDB = db
			return
		}
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			usbDB = db
			return
		}
		defer gz.Close()

		var curVendor uint16
		var hasVendor bool
		sc := bufio.NewScanner(gz)
		sc.Buffer(make([]byte, 0, 64*1024), 256*1024)
		for sc.Scan() {
			line := sc.Text()
			if len(line) == 0 || line[0] == '#' {
				continue
			}
			// usb.ids 后段包含 C / AT / HID / R / BIAS / PHY / HUT / L / HCC / VT 等非厂商类别段
			if line[0] != '\t' {
				if len(line) < 6 {
					hasVendor = false
					continue
				}
				vid, ok := parseHex16(line[:4])
				if !ok || line[4] != ' ' {
					// 命中类别段头部（如 "C 00 ..." / "AT ..."），后续不再有厂商记录
					if line[0] >= 'A' && line[0] <= 'Z' && (len(line) >= 2 && (line[1] == ' ' || (line[1] >= 'A' && line[1] <= 'Z'))) {
						break
					}
					hasVendor = false
					continue
				}
				curVendor = vid
				hasVendor = true
				db.vendors[vid] = strings.TrimSpace(line[4:])
				continue
			}
			if !hasVendor || len(line) < 7 || line[1] == '\t' {
				continue
			}
			pid, ok := parseHex16(line[1:5])
			if !ok {
				continue
			}
			db.devices[uint32(curVendor)<<16|uint32(pid)] = strings.TrimSpace(line[5:])
		}
		usbDB = db
	})
	return usbDB
}

func loadPNP() map[string]string {
	pnpOnce.Do(func() {
		m := make(map[string]string, 2800)
		raw, err := embeddedDB.ReadFile("data/pnp.ids.gz")
		if err != nil {
			pnpDB = m
			return
		}
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			pnpDB = m
			return
		}
		defer gz.Close()

		sc := bufio.NewScanner(gz)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) != 2 {
				continue
			}
			code := strings.ToUpper(strings.TrimSpace(parts[0]))
			name := strings.TrimSpace(parts[1])
			if len(code) == 3 && name != "" {
				m[code] = name
			}
		}
		pnpDB = m
	})
	return pnpDB
}

func parseHex16(s string) (uint16, bool) {
	if len(s) != 4 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 16)
	if err != nil {
		return 0, false
	}
	return uint16(v), true
}

// LookupPCIVendor 按 16 位十六进制厂商 ID 查询 PCI 厂商名称。
func LookupPCIVendor(vid uint16) string {
	return loadPCI().vendors[vid]
}

// LookupPCIDevice 按厂商/设备 ID 查询 PCI 厂商与设备名称。
func LookupPCIDevice(vid, did uint16) (vendor, device string) {
	db := loadPCI()
	vendor = db.vendors[vid]
	if rec := db.devices[uint32(vid)<<16|uint32(did)]; rec != nil {
		device = rec.name
	}
	return vendor, device
}

// LookupPCISubsystem 查询指定 PCI 设备下的子系统名称与子系统厂商名。
func LookupPCISubsystem(vid, did, subVid, subDid uint16) (subVendor, subName string) {
	db := loadPCI()
	subVendor = db.vendors[subVid]
	if rec := db.devices[uint32(vid)<<16|uint32(did)]; rec != nil && rec.subsystems != nil {
		subName = rec.subsystems[uint32(subVid)<<16|uint32(subDid)]
	}
	return subVendor, subName
}

// LookupUSB 查询 USB 厂商与产品名称。
func LookupUSB(vid, pid uint16) (vendor, product string) {
	db := loadUSB()
	vendor = db.vendors[vid]
	product = db.devices[uint32(vid)<<16|uint32(pid)]
	return vendor, product
}

// LookupPNP 按 3 字母 UEFI/ACPI PNP 厂商码查询厂商名称。
func LookupPNP(code string) string {
	return loadPNP()[strings.ToUpper(strings.TrimSpace(code))]
}

// LookupHardwareID 解析一条 Windows 硬件 ID 并返回离线厂商、设备型号与官方支持页信息。
// 特别处理 Windows PCI SUBSYS_<SubDevice 4位><SubVendor 4位> 与 pci.ids 顺序相反的字节序。
func LookupHardwareID(hwid string) (Match, bool) {
	s := strings.TrimSpace(hwid)
	if s == "" {
		return Match{}, false
	}
	if m := rePCI.FindStringSubmatch(s); len(m) >= 3 {
		vid, ok1 := parseHex16(m[1])
		did, ok2 := parseHex16(m[2])
		if ok1 && ok2 {
			bus := "PCI"
			if strings.HasPrefix(strings.ToUpper(m[0]), "HDAUDIO") {
				bus = "HDAUDIO"
			}
			vName, dName := LookupPCIDevice(vid, did)
			res := Match{
				Bus:        bus,
				VendorID:   strings.ToUpper(m[1]),
				DeviceID:   strings.ToUpper(m[2]),
				VendorName: vName,
				DeviceName: dName,
			}
			if len(m) >= 5 && m[3] != "" && m[4] != "" {
				// Windows SUBSYS 前 4 位为 SubDevice，后 4 位为 SubVendor！
				subDid, okSD := parseHex16(m[3])
				subVid, okSV := parseHex16(m[4])
				if okSD && okSV {
					res.SubDeviceID = strings.ToUpper(m[3])
					res.SubVendorID = strings.ToUpper(m[4])
					res.SubVendorName, res.SubsystemName = LookupPCISubsystem(vid, did, subVid, subDid)
				}
			}
			res.OfficialSupport = ResolveOfficialSupport(res.VendorID, res.SubVendorID, res.VendorName)
			return res, true
		}
	}
	if m := reUSB.FindStringSubmatch(s); len(m) >= 3 {
		vid, ok1 := parseHex16(m[1])
		pid, ok2 := parseHex16(m[2])
		if ok1 && ok2 {
			vName, pName := LookupUSB(vid, pid)
			res := Match{
				Bus:        "USB",
				VendorID:   strings.ToUpper(m[1]),
				DeviceID:   strings.ToUpper(m[2]),
				VendorName: vName,
				DeviceName: pName,
			}
			res.OfficialSupport = ResolveOfficialSupport(res.VendorID, "", res.VendorName)
			return res, true
		}
	}
	if m := rePNPVen.FindStringSubmatch(s); len(m) >= 3 {
		code := strings.ToUpper(m[1])
		if vName := LookupPNP(code); vName != "" {
			res := Match{
				Bus:        "PNP",
				VendorID:   code,
				DeviceID:   strings.ToUpper(m[2]),
				VendorName: vName,
			}
			res.OfficialSupport = ResolveOfficialSupport(code, "", vName)
			return res, true
		}
	}
	return Match{}, false
}

// LookupFirstHardwareID 在设备的多条 HardwareIDs 列表中依次尝试解析，返回信息最完整的一条。
func LookupFirstHardwareID(hwids []string) (Match, bool) {
	var best Match
	var found bool
	for _, id := range hwids {
		m, ok := LookupHardwareID(id)
		if !ok {
			continue
		}
		if !found || (m.SubVendorID != "" && best.SubVendorID == "") || (m.DeviceName != "" && best.DeviceName == "") {
			best = m
			found = true
		}
		if best.VendorName != "" && best.DeviceName != "" && best.SubVendorID != "" {
			return best, true
		}
	}
	return best, found
}
