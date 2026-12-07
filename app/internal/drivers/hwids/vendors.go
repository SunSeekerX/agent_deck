package hwids

import "strings"

// VendorSupport 描述硬件厂商官方驱动下载支持页元数据（绝不包含任何第三方私服）。
type VendorSupport struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Category   string `json:"category"` // gpu | chipset | network | audio | storage | peripheral | oem
	URL        string `json:"url"`
	HelperTool string `json:"helperTool,omitempty"` // 官方助手软件名称（如 NVIDIA App / Intel DSA）
}

var vendorByHexID = map[string]VendorSupport{
	"10DE": {ID: "nvidia", Name: "NVIDIA", Category: "gpu", URL: "https://www.nvidia.com/drivers/", HelperTool: "NVIDIA App"},
	"1002": {ID: "amd", Name: "AMD", Category: "gpu", URL: "https://www.amd.com/en/support/download/drivers.html", HelperTool: "AMD Software: Adrenalin Edition"},
	"1022": {ID: "amd", Name: "AMD", Category: "chipset", URL: "https://www.amd.com/en/support/download/drivers.html", HelperTool: "AMD Chipset Drivers"},
	"8086": {ID: "intel", Name: "Intel", Category: "chipset", URL: "https://www.intel.com/content/www/us/en/download-center/home.html", HelperTool: "Intel Driver & Support Assistant"},
	"8087": {ID: "intel", Name: "Intel", Category: "network", URL: "https://www.intel.com/content/www/us/en/download-center/home.html", HelperTool: "Intel Driver & Support Assistant"},
	"10EC": {ID: "realtek", Name: "Realtek", Category: "network", URL: "https://www.realtek.com/Download/Index?cate_id=193"},
	"0BDA": {ID: "realtek", Name: "Realtek", Category: "network", URL: "https://www.realtek.com/Download/Index?cate_id=193"},
	"17CB": {ID: "qualcomm", Name: "Qualcomm", Category: "network", URL: "https://www.qualcomm.com/support"},
	"168C": {ID: "qualcomm", Name: "Qualcomm Atheros", Category: "network", URL: "https://www.qualcomm.com/support"},
	"14C3": {ID: "mediatek", Name: "MediaTek", Category: "network", URL: "https://www.mediatek.com/products"},
	"14E4": {ID: "broadcom", Name: "Broadcom", Category: "network", URL: "https://www.broadcom.com/support/download-search"},
	"144D": {ID: "samsung", Name: "Samsung", Category: "storage", URL: "https://semiconductor.samsung.com/consumer-storage/support/tools/", HelperTool: "Samsung Magician"},
	"15B7": {ID: "wd", Name: "Western Digital / SanDisk", Category: "storage", URL: "https://support-en.wd.com/app/products/downloads/softwaredownloads"},
	"1344": {ID: "crucial", Name: "Micron / Crucial", Category: "storage", URL: "https://www.crucial.com/support/storage-executive"},
	"1C5C": {ID: "skhynix", Name: "SK hynix", Category: "storage", URL: "https://ssd.skhynix.com/download/"},
	"1E0F": {ID: "kioxia", Name: "KIOXIA", Category: "storage", URL: "https://www.kioxia.com/en-jp/personal/software/ssd-utility.html"},
	"2646": {ID: "kingston", Name: "Kingston", Category: "storage", URL: "https://www.kingston.com/en/support/technical/ssdmanager"},
	"046D": {ID: "logitech", Name: "Logitech", Category: "peripheral", URL: "https://support.logi.com/"},
	"1532": {ID: "razer", Name: "Razer", Category: "peripheral", URL: "https://www.razer.com/downloads"},
	"1B1C": {ID: "corsair", Name: "Corsair", Category: "peripheral", URL: "https://www.corsair.com/downloads"},
	"1043": {ID: "asus", Name: "ASUS", Category: "oem", URL: "https://www.asus.com/support/download-center/"},
	"1462": {ID: "msi", Name: "MSI", Category: "oem", URL: "https://www.msi.com/support/download"},
	"1458": {ID: "gigabyte", Name: "Gigabyte", Category: "oem", URL: "https://www.gigabyte.com/Support"},
	"1849": {ID: "asrock", Name: "ASRock", Category: "oem", URL: "https://www.asrock.com/support/"},
	"1028": {ID: "dell", Name: "Dell", Category: "oem", URL: "https://www.dell.com/support/home/drivers"},
	"17AA": {ID: "lenovo", Name: "Lenovo", Category: "oem", URL: "https://pcsupport.lenovo.com/"},
	"103C": {ID: "hp", Name: "HP", Category: "oem", URL: "https://support.hp.com/drivers"},
	"1025": {ID: "acer", Name: "Acer", Category: "oem", URL: "https://www.acer.com/support/drivers-and-manuals"},
	"1414": {ID: "microsoft", Name: "Microsoft", Category: "oem", URL: "https://www.catalog.update.microsoft.com/"},
	"045E": {ID: "microsoft", Name: "Microsoft", Category: "oem", URL: "https://www.catalog.update.microsoft.com/"},
}

var keywordSupports = []struct {
	needle string
	info   VendorSupport
}{
	{"nvidia", vendorByHexID["10DE"]},
	{"advanced micro devices", vendorByHexID["1002"]},
	{"amd", vendorByHexID["1002"]},
	{"intel", vendorByHexID["8086"]},
	{"realtek", vendorByHexID["10EC"]},
	{"qualcomm", vendorByHexID["17CB"]},
	{"mediatek", vendorByHexID["14C3"]},
	{"broadcom", vendorByHexID["14E4"]},
	{"samsung", vendorByHexID["144D"]},
	{"logitech", vendorByHexID["046D"]},
	{"razer", vendorByHexID["1532"]},
	{"asus", vendorByHexID["1043"]},
	{"micro-star", vendorByHexID["1462"]},
	{"msi", vendorByHexID["1462"]},
	{"gigabyte", vendorByHexID["1458"]},
	{"dell", vendorByHexID["1028"]},
	{"lenovo", vendorByHexID["17AA"]},
	{"hewlett", vendorByHexID["103C"]},
}

// ResolveOfficialSupport 根据厂商 ID、子系统 ID 或供应商字符串定位对应的官方驱动支持页。
func ResolveOfficialSupport(vendorID, subVendorID, providerName string) *VendorSupport {
	if s, ok := vendorByHexID[strings.ToUpper(strings.TrimSpace(vendorID))]; ok {
		cp := s
		return &cp
	}
	if s, ok := vendorByHexID[strings.ToUpper(strings.TrimSpace(subVendorID))]; ok {
		cp := s
		return &cp
	}
	low := strings.ToLower(strings.TrimSpace(providerName))
	if low == "" {
		return nil
	}
	for _, kw := range keywordSupports {
		if strings.Contains(low, kw.needle) {
			cp := kw.info
			return &cp
		}
	}
	return nil
}
