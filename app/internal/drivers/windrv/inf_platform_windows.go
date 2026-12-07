//go:build windows

package windrv

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procSetupOpenInfFile         = setupapiDLL.NewProc("SetupOpenInfFileW")
	procSetupCloseInfFile        = setupapiDLL.NewProc("SetupCloseInfFile")
	procSetupFindFirstLine       = setupapiDLL.NewProc("SetupFindFirstLineW")
	procSetupFindNextLine        = setupapiDLL.NewProc("SetupFindNextLine")
	procSetupGetStringField      = setupapiDLL.NewProc("SetupGetStringFieldW")
	procSetupGetFieldCount       = setupapiDLL.NewProc("SetupGetFieldCount")
	procSetupActualModelsSection = setupapiDLL.NewProc("SetupDiGetActualModelsSectionW")
	procSetupGetInfInformation   = setupapiDLL.NewProc("SetupGetInfInformationW")
	procSetupQueryInfOriginal    = setupapiDLL.NewProc("SetupQueryInfOriginalFileInformationW")
)

type infLineContext struct {
	inf, currentInf uintptr
	section, line   uint32
}

type originalInfFileInfo struct {
	size        uint32
	infName     [260]uint16
	catalogName [260]uint16
}

// LoadApplicableInfMetadata 让 Windows SetupAPI 选择当前架构、版本及版本号适用的 Models 和 CatalogFile。
func LoadApplicableInfMetadata(path string) (InfMetadata, error) {
	meta := InfMetadata{CatalogFiles: map[string]string{}, ModelHWIDs: map[string]bool{}}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return meta, err
	}
	h, _, err := procSetupOpenInfFile.Call(uintptr(unsafe.Pointer(pathPtr)), 0, 2, 0)
	if h == uintptr(windows.InvalidHandle) {
		return meta, fmt.Errorf("open driver INF: %w", err)
	}
	defer procSetupCloseInfFile.Call(h)

	manufacturer, _ := windows.UTF16PtrFromString("Manufacturer")
	var manufacturerLine infLineContext
	found, _, _ := procSetupFindFirstLine.Call(h, uintptr(unsafe.Pointer(manufacturer)), 0, uintptr(unsafe.Pointer(&manufacturerLine)))
	for found != 0 {
		sectionBuf := make([]uint16, 4096)
		ok, _, _ := procSetupActualModelsSection.Call(uintptr(unsafe.Pointer(&manufacturerLine)), 0, uintptr(unsafe.Pointer(&sectionBuf[0])), uintptr(len(sectionBuf)), 0, 0)
		if ok != 0 {
			var modelLine infLineContext
			modelFound, _, _ := procSetupFindFirstLine.Call(h, uintptr(unsafe.Pointer(&sectionBuf[0])), 0, uintptr(unsafe.Pointer(&modelLine)))
			for modelFound != 0 {
				count, _, _ := procSetupGetFieldCount.Call(uintptr(unsafe.Pointer(&modelLine)))
				for field := uintptr(2); field <= count; field++ {
					id, fieldErr := infStringField(&modelLine, field)
					if fieldErr != nil {
						return meta, fieldErr
					}
					if id = strings.ToUpper(strings.TrimSpace(id)); id != "" {
						meta.ModelHWIDs[id] = true
					}
				}
				modelFound, _, _ = procSetupFindNextLine.Call(uintptr(unsafe.Pointer(&modelLine)), uintptr(unsafe.Pointer(&modelLine)))
			}
		}
		found, _, _ = procSetupFindNextLine.Call(uintptr(unsafe.Pointer(&manufacturerLine)), uintptr(unsafe.Pointer(&manufacturerLine)))
	}
	if len(meta.ModelHWIDs) == 0 {
		return meta, fmt.Errorf("INF has no device models applicable to this Windows platform")
	}

	var required uint32
	ok, _, err := procSetupGetInfInformation.Call(h, 1, 0, 0, uintptr(unsafe.Pointer(&required)))
	if ok == 0 || required == 0 || required > 1<<20 {
		return meta, fmt.Errorf("query INF information: %v", err)
	}
	info := make([]byte, required)
	ok, _, err = procSetupGetInfInformation.Call(h, 1, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info)), uintptr(unsafe.Pointer(&required)))
	if ok == 0 {
		return meta, fmt.Errorf("read INF information: %w", err)
	}
	original := originalInfFileInfo{size: uint32(unsafe.Sizeof(originalInfFileInfo{}))}
	ok, _, err = procSetupQueryInfOriginal.Call(uintptr(unsafe.Pointer(&info[0])), 0, 0, uintptr(unsafe.Pointer(&original)))
	if ok == 0 {
		return meta, fmt.Errorf("resolve platform catalog: %w", err)
	}
	if cat := strings.TrimSpace(windows.UTF16ToString(original.catalogName[:])); cat != "" {
		meta.CatalogFiles["catalogfile"] = cat
	}
	return meta, nil
}

func infStringField(line *infLineContext, field uintptr) (string, error) {
	buf := make([]uint16, 4096)
	var required uint32
	ok, _, err := procSetupGetStringField.Call(uintptr(unsafe.Pointer(line)), field, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&required)))
	if ok == 0 {
		return "", fmt.Errorf("read INF field: %w", err)
	}
	return windows.UTF16ToString(buf), nil
}
