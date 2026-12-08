package hardwareinfo

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	giB = uint64(1024 * 1024 * 1024)
	miB = uint64(1024 * 1024)
)

// EvaluateAIReadiness 基于扫描到的独显显存、系统内存、CPU 与磁盘剩余空间，给出本地大模型运行能力评估。
func EvaluateAIReadiness(snap HardwareSnapshot) AIReadinessReport {
	var totalDiscreteVRAM uint64
	var maxGPUVRAM uint64
	hasNVIDIA := false
	hasAMDOrIntelDiscrete := false

	for _, g := range snap.GPUs {
		if g.Discrete && g.VRAMBytes > 0 {
			totalDiscreteVRAM += g.VRAMBytes
			if g.VRAMBytes > maxGPUVRAM {
				maxGPUVRAM = g.VRAMBytes
			}
			if g.IsNVIDIA {
				hasNVIDIA = true
			} else {
				hasAMDOrIntelDiscrete = true
			}
		}
	}

	var maxDiskFree uint64
	for _, v := range snap.Volumes {
		if !v.Removable && v.FreeBytes > maxDiskFree {
			maxDiskFree = v.FreeBytes
		}
	}
	for _, d := range snap.Disks {
		for _, v := range d.Volumes {
			if !v.Removable && v.FreeBytes > maxDiskFree {
				maxDiskFree = v.FreeBytes
			}
		}
	}

	vramGB := float64(totalDiscreteVRAM) / float64(giB)
	ramGB := float64(snap.Memory.TotalBytes) / float64(giB)

	backend := "CPU (llama.cpp)"
	switch {
	case hasNVIDIA:
		backend = "CUDA / Ollama / llama.cpp"
	case hasAMDOrIntelDiscrete:
		backend = "Vulkan / DirectML / Ollama"
	case len(snap.GPUs) > 0:
		backend = "Vulkan iGPU + CPU (llama.cpp)"
	}

	// 计算综合算力评分 (0..100) 与档位
	score := 20
	if hasNVIDIA {
		score += 18
	} else if hasAMDOrIntelDiscrete {
		score += 12
	}
	switch {
	case vramGB >= 40:
		score += 44
	case vramGB >= 22:
		score += 38
	case vramGB >= 14:
		score += 30
	case vramGB >= 10:
		score += 24
	case vramGB >= 7:
		score += 18
	case vramGB >= 4:
		score += 10
	}
	switch {
	case ramGB >= 60:
		score += 14
	case ramGB >= 30:
		score += 10
	case ramGB >= 15:
		score += 6
	}
	if snap.CPU.LogicalCores >= 16 {
		score += 4
	} else if snap.CPU.LogicalCores >= 8 {
		score += 2
	}
	if score > 100 {
		score = 100
	}

	tier := "cpu_only"
	maxParams := "3B–7B Q4 (CPU)"
	quant := "Q4_K_M"
	summaryKey := "t_hw_ai_summary_cpu_only"
	switch {
	case vramGB >= 22:
		tier = "flagship"
		if vramGB >= 44 {
			maxParams = "70B Q4 / 32B Q8"
			quant = "Q4_K_M / Q8_0"
		} else {
			maxParams = "32B Q4 / 14B Q8"
			quant = "Q4_K_M / Q6_K"
		}
		summaryKey = "t_hw_ai_summary_flagship"
	case vramGB >= 14:
		tier = "workstation"
		maxParams = "14B–24B Q4 / 8B Q8"
		quant = "Q4_K_M / Q6_K"
		summaryKey = "t_hw_ai_summary_workstation"
	case vramGB >= 7:
		tier = "capable"
		maxParams = "7B–14B Q4"
		quant = "Q4_K_M"
		summaryKey = "t_hw_ai_summary_capable"
	case vramGB >= 4:
		tier = "entry"
		maxParams = "3B–7B Q4"
		quant = "Q4_K_M / IQ4_XS"
		summaryKey = "t_hw_ai_summary_entry"
	default:
		if ramGB >= 30 {
			maxParams = "7B–14B Q4 (CPU)"
		}
	}

	evalFit := func(scale string, needVRAM, needRAM int, examples string) AIModelFit {
		fit := AIModelFit{
			Scale:        scale,
			NeedVRAMGB:   needVRAM,
			NeedRAMGB:    needRAM,
			ExampleNames: examples,
		}
		switch {
		case vramGB >= float64(needVRAM)+1.5:
			fit.Status = "optimal"
			fit.BackendHint = "gpu"
			fit.DetailKey = "t_hw_ai_fit_optimal"
		case vramGB >= float64(needVRAM)*0.85:
			fit.Status = "tight"
			fit.BackendHint = "gpu"
			fit.DetailKey = "t_hw_ai_fit_tight"
		case vramGB >= float64(needVRAM)*0.45 && ramGB >= float64(needRAM):
			fit.Status = "ram_offload"
			fit.BackendHint = "hybrid"
			fit.DetailKey = "t_hw_ai_fit_hybrid"
		case ramGB >= float64(needRAM)+4:
			fit.Status = "ram_offload"
			fit.BackendHint = "cpu"
			fit.DetailKey = "t_hw_ai_fit_cpu"
		default:
			fit.Status = "insufficient"
			fit.BackendHint = "none"
			fit.DetailKey = "t_hw_ai_fit_insufficient"
		}
		return fit
	}

	tiers := []AIModelFit{
		evalFit("7B–8B (Q4_K_M)", 6, 12, "Qwen3-8B / Llama-3.1-8B / DeepSeek-R1-8B"),
		evalFit("14B (Q4_K_M)", 10, 20, "Qwen3-14B / Qwen2.5-Coder-14B / Phi-4"),
		evalFit("32B (Q4_K_M)", 21, 36, "Qwen3-32B / Qwen2.5-Coder-32B / DeepSeek-R1-32B"),
		evalFit("70B (Q4_K_M)", 42, 64, "Llama-3.3-70B / Qwen2.5-72B"),
	}

	return AIReadinessReport{
		Tier:                   tier,
		Score:                  score,
		TotalDiscreteVRAMBytes: totalDiscreteVRAM,
		TotalSystemRAMBytes:    snap.Memory.TotalBytes,
		MaxDiskFreeBytes:       maxDiskFree,
		RecommendedBackend:     backend,
		RecommendedMaxParams:   maxParams,
		RecommendedQuant:       quant,
		SummaryKey:             summaryKey,
		ModelTiers:             tiers,
	}
}

// FormatBytesIEC 将字节数格式化为易读的 GiB/TiB/MiB 字符串。
func FormatBytesIEC(b uint64) string {
	if b == 0 {
		return "0 B"
	}
	const (
		k = 1024.0
		m = k * 1024
		g = m * 1024
		t = g * 1024
	)
	fv := float64(b)
	switch {
	case fv >= t:
		return fmt.Sprintf("%.2f TB", fv/t)
	case fv >= g:
		gb := fv / g
		if math.Abs(gb-math.Round(gb)) < 0.05 && gb >= 4 {
			return fmt.Sprintf("%.0f GB", math.Round(gb))
		}
		return fmt.Sprintf("%.1f GB", gb)
	case fv >= m:
		return fmt.Sprintf("%.0f MB", fv/m)
	case fv >= k:
		return fmt.Sprintf("%.0f KB", fv/k)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// FormatStorageCapacity 将磁盘物理容量按存储行业习惯（SI 十进制 GB/TB）格式化。
func FormatStorageCapacity(b uint64) string {
	if b == 0 {
		return "-"
	}
	const (
		gb = 1000.0 * 1000 * 1000
		tb = gb * 1000
	)
	fv := float64(b)
	if fv >= tb*0.95 {
		v := fv / tb
		if math.Abs(v-math.Round(v)) < 0.04 {
			return fmt.Sprintf("%.0f TB", math.Round(v))
		}
		return fmt.Sprintf("%.2f TB", v)
	}
	return fmt.Sprintf("%.0f GB", fv/gb)
}

// FormatLinkSpeedMbps 将网卡链路速率（Mbps）格式化为 Gbps/Mbps。
func FormatLinkSpeedMbps(mbps uint64) string {
	if mbps == 0 {
		return "-"
	}
	if mbps >= 1000 {
		g := float64(mbps) / 1000.0
		if math.Abs(g-math.Round(g)) < 0.05 {
			return fmt.Sprintf("%.0f Gbps", math.Round(g))
		}
		return fmt.Sprintf("%.1f Gbps", g)
	}
	return fmt.Sprintf("%d Mbps", mbps)
}

// FormatSpecSheetText 生成适合一键复制到剪贴板的精简「配置单」纯文本。
func FormatSpecSheetText(snap HardwareSnapshot, locale string) string {
	isZH := strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh")
	lbl := func(zh, en string) string {
		if isZH {
			return zh
		}
		return en
	}
	var b strings.Builder
	fmt.Fprintf(&b, "=== AgentDeck %s (%s) ===\n", lbl("本机硬件配置单", "Hardware Spec Sheet"), firstNonEmpty(snap.HostName, snap.Platform))
	// OS
	osLine := strings.TrimSpace(snap.OS.ProductName + " " + snap.OS.DisplayVersion)
	if snap.OS.Build != "" {
		osLine += " (Build " + snap.OS.Build + ")"
	}
	fmt.Fprintf(&b, "%s: %s\n", lbl("操作系统", "OS"), firstNonEmpty(osLine, snap.Platform))

	// CPU
	cpuLine := firstNonEmpty(snap.CPU.Name, "-")
	if snap.CPU.PhysicalCores > 0 || snap.CPU.LogicalCores > 0 {
		cpuLine += fmt.Sprintf(" (%dC / %dT)", snap.CPU.PhysicalCores, snap.CPU.LogicalCores)
	}
	fmt.Fprintf(&b, "%s: %s\n", lbl("处理器", "CPU"), cpuLine)

	// Board
	boardLine := strings.TrimSpace(snap.System.BoardVendor + " " + snap.System.BoardModel)
	if boardLine == "" {
		boardLine = strings.TrimSpace(snap.System.Manufacturer + " " + snap.System.Model)
	}
	if snap.System.BIOSVersion != "" {
		if boardLine != "" {
			boardLine += " | "
		}
		boardLine += "BIOS " + snap.System.BIOSVersion
	}
	fmt.Fprintf(&b, "%s: %s\n", lbl("主板", "Motherboard"), firstNonEmpty(boardLine, "-"))

	// Memory
	memLine := FormatBytesIEC(snap.Memory.TotalBytes)
	if snap.Memory.MemoryType != "" {
		memLine += " " + snap.Memory.MemoryType
	}
	if snap.Memory.MaxSpeedMTs > 0 {
		memLine += fmt.Sprintf(" %d MT/s", snap.Memory.MaxSpeedMTs)
	}
	if len(snap.Memory.Modules) > 0 {
		var parts []string
		for _, m := range snap.Memory.Modules {
			item := FormatBytesIEC(m.SizeBytes)
			if m.Manufacturer != "" {
				item = m.Manufacturer + " " + item
			}
			if m.ConfiguredMTs > 0 {
				item += fmt.Sprintf(" %dMT/s", m.ConfiguredMTs)
			}
			parts = append(parts, item)
		}
		memLine += " [" + strings.Join(parts, " + ") + "]"
	}
	fmt.Fprintf(&b, "%s: %s\n", lbl("内存", "Memory"), memLine)

	// GPUs
	if len(snap.GPUs) == 0 {
		fmt.Fprintf(&b, "%s: -\n", lbl("显卡", "GPU"))
	} else {
		for i, g := range snap.GPUs {
			line := g.Name
			if g.VRAMBytes > 0 {
				line += " (" + FormatBytesIEC(g.VRAMBytes) + ")"
			}
			if g.DriverVersion != "" {
				line += " · Driver " + g.DriverVersion
			}
			tag := lbl("显卡", "GPU")
			if len(snap.GPUs) > 1 {
				tag = fmt.Sprintf("%s %d", tag, i+1)
			}
			fmt.Fprintf(&b, "%s: %s\n", tag, line)
		}
	}

	// Disks
	if len(snap.Disks) > 0 {
		var ds []string
		for _, d := range snap.Disks {
			item := d.Model
			if d.SizeBytes > 0 {
				item += " " + FormatStorageCapacity(d.SizeBytes)
			}
			if d.MediaType != "" {
				item += " (" + d.MediaType + ")"
			}
			ds = append(ds, item)
		}
		fmt.Fprintf(&b, "%s: %s\n", lbl("硬盘", "Storage"), strings.Join(ds, " / "))
	}

	// Displays
	if len(snap.Displays) > 0 {
		var mons []string
		for _, disp := range snap.Displays {
			name := strings.TrimSpace(disp.Manufacturer + " " + disp.Model)
			if name == "" {
				name = disp.DeviceName
			}
			spec := fmt.Sprintf("%dx%d", disp.Width, disp.Height)
			if disp.RefreshHz > 0 {
				spec += fmt.Sprintf("@%dHz", disp.RefreshHz)
			}
			if disp.DiagonalInch > 0 {
				spec += fmt.Sprintf(" %.1f\"", disp.DiagonalInch)
			}
			mons = append(mons, fmt.Sprintf("%s (%s)", name, spec))
		}
		fmt.Fprintf(&b, "%s: %s\n", lbl("显示器", "Display"), strings.Join(mons, " / "))
	}

	// Physical NICs
	var nics []string
	for _, n := range snap.Networks {
		if !n.Physical {
			continue
		}
		item := firstNonEmpty(n.Description, n.Name)
		if n.SpeedMbps > 0 && n.Status == "up" {
			item += " (" + FormatLinkSpeedMbps(n.SpeedMbps) + ")"
		}
		nics = append(nics, item)
	}
	if len(nics) > 0 {
		fmt.Fprintf(&b, "%s: %s\n", lbl("网卡", "Network"), strings.Join(nics, " / "))
	}

	// AI Readiness
	if snap.AIReadiness.RecommendedMaxParams != "" {
		fmt.Fprintf(&b, "%s: %d/100 · %s (%s)\n", lbl("本地 AI 算力", "Local AI Readiness"), snap.AIReadiness.Score, snap.AIReadiness.RecommendedMaxParams, snap.AIReadiness.RecommendedBackend)
	}
	return b.String()
}

// FormatSpecSheetMarkdown 生成详细 Markdown 硬件配置报告，适合归档与 Issue 诊断附件。
func FormatSpecSheetMarkdown(snap HardwareSnapshot, locale string) string {
	isZH := strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh")
	lbl := func(zh, en string) string {
		if isZH {
			return zh
		}
		return en
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# AgentDeck %s\n\n", lbl("硬件配置详细报告", "Hardware Specification Report"))
	fmt.Fprintf(&b, "- **%s**: %s\n", lbl("主机名", "Host"), firstNonEmpty(snap.HostName, "-"))
	fmt.Fprintf(&b, "- **%s**: %s\n", lbl("扫描时间", "Scanned At"), snap.ScannedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- **%s**: %s %s (Build %s · %s)\n\n", lbl("系统", "OS"), snap.OS.ProductName, snap.OS.DisplayVersion, firstNonEmpty(snap.OS.Build, "-"), snap.OS.Arch)

	fmt.Fprintf(&b, "## %s\n\n", lbl("核心硬件概览", "Core Hardware"))
	fmt.Fprintf(&b, "| %s | %s |\n|---|---|\n", lbl("组件", "Component"), lbl("规格", "Specification"))
	fmt.Fprintf(&b, "| CPU | %s (%dC / %dT, L3 %d KB) |\n", firstNonEmpty(snap.CPU.Name, "-"), snap.CPU.PhysicalCores, snap.CPU.LogicalCores, snap.CPU.L3CacheKB)
	fmt.Fprintf(&b, "| %s | %s %s (BIOS %s) |\n", lbl("主板", "Motherboard"), snap.System.BoardVendor, snap.System.BoardModel, firstNonEmpty(snap.System.BIOSVersion, "-"))
	fmt.Fprintf(&b, "| %s | %s %s %d MT/s (%d/%d slots) |\n", lbl("内存", "Memory"), FormatBytesIEC(snap.Memory.TotalBytes), snap.Memory.MemoryType, snap.Memory.MaxSpeedMTs, snap.Memory.PopulatedSlots, snap.Memory.TotalSlots)
	for i, g := range snap.GPUs {
		fmt.Fprintf(&b, "| GPU %d | %s (%s · Driver %s) |\n", i+1, g.Name, FormatBytesIEC(g.VRAMBytes), firstNonEmpty(g.DriverVersion, "-"))
	}
	b.WriteByte('\n')

	if len(snap.Memory.Modules) > 0 {
		fmt.Fprintf(&b, "## %s\n\n", lbl("内存插槽明细", "Memory Modules"))
		fmt.Fprintf(&b, "| Slot | Size | Type | Speed | Vendor | Part Number |\n|---|---|---|---|---|---|\n")
		for _, m := range snap.Memory.Modules {
			fmt.Fprintf(&b, "| %s | %s | %s | %d MT/s | %s | %s |\n",
				m.Slot, FormatBytesIEC(m.SizeBytes), firstNonEmpty(m.Type, "-"), m.ConfiguredMTs, firstNonEmpty(m.Manufacturer, "-"), firstNonEmpty(m.PartNumber, "-"))
		}
		b.WriteByte('\n')
	}

	if len(snap.Disks) > 0 {
		fmt.Fprintf(&b, "## %s\n\n", lbl("存储设备", "Storage Drives"))
		fmt.Fprintf(&b, "| Model | Type | Bus | Capacity | Firmware |\n|---|---|---|---|---|\n")
		for _, d := range snap.Disks {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
				d.Model, firstNonEmpty(d.MediaType, "-"), firstNonEmpty(d.BusType, "-"), FormatStorageCapacity(d.SizeBytes), firstNonEmpty(d.Firmware, "-"))
		}
		b.WriteByte('\n')
	}

	if len(snap.Displays) > 0 {
		fmt.Fprintf(&b, "## %s\n\n", lbl("显示器", "Displays"))
		for _, d := range snap.Displays {
			fmt.Fprintf(&b, "- **%s %s** — %dx%d @ %dHz (%.1f\")\n", d.Manufacturer, firstNonEmpty(d.Model, d.DeviceName), d.Width, d.Height, d.RefreshHz, d.DiagonalInch)
		}
		b.WriteByte('\n')
	}

	fmt.Fprintf(&b, "## %s\n\n", lbl("本地 AI 算力评估", "Local AI Readiness"))
	fmt.Fprintf(&b, "- **Score**: %d / 100 (%s)\n", snap.AIReadiness.Score, snap.AIReadiness.Tier)
	fmt.Fprintf(&b, "- **Backend**: %s\n", snap.AIReadiness.RecommendedBackend)
	fmt.Fprintf(&b, "- **Recommended Scale**: %s (%s)\n", snap.AIReadiness.RecommendedMaxParams, snap.AIReadiness.RecommendedQuant)
	return b.String()
}

// FormatSpecSheetJSON 导出格式化 JSON 硬件快照。
func FormatSpecSheetJSON(snap HardwareSnapshot) ([]byte, error) {
	return json.MarshalIndent(snap, "", "  ")
}

// BuildDemoSnapshot 生成用于 --demo 演示模式与无头渲染测试的完整高端工作站硬件快照。
func BuildDemoSnapshot() HardwareSnapshot {
	snap := HardwareSnapshot{
		ScannedAt: time.Now(),
		ElapsedMs: 14,
		HostName:  "AGENTDECK-WORKSTATION",
		Platform:  "windows/amd64",
		OS: OSInfo{
			ProductName:    "Windows 11 Pro",
			DisplayVersion: "24H2",
			Build:          "26100.3775",
			Arch:           "amd64",
			UptimeSec:      3*86400 + 7*3600 + 42*60,
			BootMode:       "UEFI",
			SecureBoot:     "enabled",
			Virtualization: true,
			IsAdmin:        false,
		},
		System: SystemBoardInfo{
			Manufacturer: "ASUS",
			Model:        "ROG STRIX Z790-E GAMING WIFI II",
			ChassisType:  "Tower",
			BoardVendor:  "ASUSTeK COMPUTER INC.",
			BoardModel:   "ROG STRIX Z790-E GAMING WIFI II",
			BoardVersion: "Rev 1.xx",
			BIOSVendor:   "American Megatrends Inc.",
			BIOSVersion:  "1801",
			BIOSDate:     "11/12/2025",
		},
		CPU: CPUInfo{
			Name:          "Intel(R) Core(TM) i9-14900K",
			Vendor:        "GenuineIntel",
			Socket:        "LGA1700",
			Architecture:  "x86_64",
			PhysicalCores: 24,
			LogicalCores:  32,
			PerfCores:     8,
			EffCores:      16,
			BaseClockMHz:  3200,
			MaxClockMHz:   6000,
			L1CacheKB:     1792,
			L2CacheKB:     32768,
			L3CacheKB:     36864,
			Features:      []string{"AVX2", "FMA", "AES-NI", "VMX / VT-x"},
		},
		Memory: MemoryInfo{
			TotalBytes:     64 * giB,
			AvailBytes:     41 * giB,
			UsedBytes:      23 * giB,
			UsagePercent:   35.9,
			TotalSlots:     4,
			PopulatedSlots: 2,
			MemoryType:     "DDR5",
			MaxSpeedMTs:    6000,
			Modules: []MemoryModule{
				{
					Slot:          "DIMM_A2",
					Bank:          "BANK 0",
					SizeBytes:     32 * giB,
					Type:          "DDR5",
					SpeedMTs:      6000,
					ConfiguredMTs: 6000,
					Manufacturer:  "SK Hynix",
					PartNumber:    "F5-6000J3040G32G",
					FormFactor:    "DIMM",
					VoltageMV:     1350,
				},
				{
					Slot:          "DIMM_B2",
					Bank:          "BANK 1",
					SizeBytes:     32 * giB,
					Type:          "DDR5",
					SpeedMTs:      6000,
					ConfiguredMTs: 6000,
					Manufacturer:  "SK Hynix",
					PartNumber:    "F5-6000J3040G32G",
					FormFactor:    "DIMM",
					VoltageMV:     1350,
				},
			},
		},
		GPUs: []GPUInfo{
			{
				Index:              0,
				Name:               "NVIDIA GeForce RTX 4090",
				Vendor:             "NVIDIA Corporation",
				VendorID:           "10DE",
				DeviceID:           "2684",
				SubVendor:          "ASUSTeK Computer Inc.",
				VRAMBytes:          24 * giB,
				DriverVersion:      "572.60",
				DriverDate:         "2026-02-20",
				HardwareID:         `PCI\VEN_10DE&DEV_2684`,
				Discrete:           true,
				IsNVIDIA:           true,
				CUDAVersion:        "12.8",
				TelemetryAvailable: true,
				UtilizationPct:     28,
				VRAMUsedBytes:      6*giB + 400*miB,
				TempC:              44,
				PowerW:             92.5,
				PowerLimitW:        450.0,
				FanPct:             34,
				GraphicsClockMHz:   2520,
				MemoryClockMHz:     10501,
			},
			{
				Index:         1,
				Name:          "Intel(R) UHD Graphics 770",
				Vendor:        "Intel Corporation",
				VendorID:      "8086",
				DeviceID:      "A780",
				VRAMBytes:     128 * miB,
				DriverVersion: "32.0.101.6647",
				DriverDate:    "2026-01-18",
				HardwareID:    `PCI\VEN_8086&DEV_A780`,
				Discrete:      false,
			},
		},
		Disks: []DiskInfo{
			{
				Index:     0,
				Model:     "Samsung SSD 990 PRO 2TB",
				Vendor:    "Samsung",
				Serial:    "S73VNJ0W901234A",
				Firmware:  "4B2QJXD7",
				BusType:   "NVMe",
				MediaType: "NVMe SSD",
				SizeBytes: 2000398934016,
				Volumes: []VolumeInfo{
					{Drive: `C:\`, Label: "System", FileSystem: "NTFS", TotalBytes: 931 * giB, UsedBytes: 412 * giB, FreeBytes: 519 * giB},
				},
			},
			{
				Index:     1,
				Model:     "WD_BLACK SN850X 4TB",
				Vendor:    "Western Digital",
				Serial:    "24183K800912",
				Firmware:  "624361WD",
				BusType:   "NVMe",
				MediaType: "NVMe SSD",
				SizeBytes: 4000787030016,
				Volumes: []VolumeInfo{
					{Drive: `D:\`, Label: "Code & Models", FileSystem: "NTFS", TotalBytes: 3725 * giB, UsedBytes: 1480 * giB, FreeBytes: 2245 * giB},
				},
			},
		},
		Volumes: []VolumeInfo{
			{Drive: `C:\`, Label: "System", FileSystem: "NTFS", TotalBytes: 931 * giB, UsedBytes: 412 * giB, FreeBytes: 519 * giB},
			{Drive: `D:\`, Label: "Code & Models", FileSystem: "NTFS", TotalBytes: 3725 * giB, UsedBytes: 1480 * giB, FreeBytes: 2245 * giB},
		},
		Displays: []DisplayInfo{
			{
				DeviceName:      `\\.\DISPLAY1`,
				Manufacturer:    "LG",
				PNPCode:         "GSM",
				Model:           "LG ULTRAGEAR 27GP950",
				Width:           3840,
				Height:          2160,
				RefreshHz:       144,
				DiagonalInch:    27.0,
				Primary:         true,
				ManufactureYear: 2024,
			},
			{
				DeviceName:      `\\.\DISPLAY2`,
				Manufacturer:    "Dell",
				PNPCode:         "DEL",
				Model:           "DELL U2723QE",
				Width:           3840,
				Height:          2160,
				RefreshHz:       60,
				DiagonalInch:    27.0,
				Primary:         false,
				ManufactureYear: 2024,
			},
		},
		Networks: []NetworkAdapterInfo{
			{
				Name:        "Ethernet",
				Description: "Intel(R) Ethernet Controller I226-V",
				Type:        "ethernet",
				Status:      "up",
				MAC:         "D8:43:AE:12:34:56",
				SpeedMbps:   2500,
				IPv4:        []string{"192.168.1.88"},
				Physical:    true,
			},
			{
				Name:        "Wi-Fi",
				Description: "Intel(R) Wi-Fi 7 BE200 320MHz",
				Type:        "wifi",
				Status:      "down",
				MAC:         "D8:43:AE:12:34:57",
				SpeedMbps:   0,
				Physical:    true,
			},
		},
		Audio: []AudioDeviceInfo{
			{Name: "Realtek USB Audio", Vendor: "Realtek Semiconductor Corp.", DriverVersion: "6.3.9600.2389"},
			{Name: "NVIDIA High Definition Audio", Vendor: "NVIDIA Corporation", DriverVersion: "1.4.2.6"},
		},
		Battery: BatteryInfo{
			Present:  false,
			ACOnline: true,
		},
	}
	snap.AIReadiness = EvaluateAIReadiness(snap)
	return snap
}

// BuildDemoTelemetry 生成演示模式下的平滑动态实时遥测样本。
func BuildDemoTelemetry(step int) LiveTelemetry {
	phase := float64(step) * 0.45
	cpu := 18.0 + 12.0*(0.5+0.5*math.Sin(phase))
	memUsed := 23*giB + uint64(float64(600*miB)*(0.5+0.5*math.Cos(phase*0.7)))
	memTotal := 64 * giB
	gpuUtil := 24 + int(14*(0.5+0.5*math.Sin(phase*0.8+0.5)))
	gpuTemp := 43 + int(5*(0.5+0.5*math.Sin(phase*0.5)))
	gpuPower := 84.0 + 38.0*(0.5+0.5*math.Sin(phase*0.8+0.5))
	return LiveTelemetry{
		SampledAt:     time.Now(),
		CPUPercent:    math.Round(cpu*10) / 10,
		MemUsedBytes:  memUsed,
		MemTotalBytes: memTotal,
		MemPercent:    math.Round(float64(memUsed)/float64(memTotal)*1000) / 10,
		UptimeSec:     uint64(3*86400 + 7*3600 + 42*60 + step*2),
		Battery:       BatteryInfo{Present: false, ACOnline: true},
		GPUs: []GPULiveSample{
			{
				Index:            0,
				Name:             "NVIDIA GeForce RTX 4090",
				UtilizationPct:   gpuUtil,
				VRAMUsedBytes:    6*giB + 400*miB,
				VRAMTotalBytes:   24 * giB,
				TempC:            gpuTemp,
				PowerW:           math.Round(gpuPower*10) / 10,
				PowerLimitW:      450.0,
				FanPct:           34 + gpuTemp - 43,
				GraphicsClockMHz: 2520,
				MemoryClockMHz:   10501,
				Available:        true,
			},
		},
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
