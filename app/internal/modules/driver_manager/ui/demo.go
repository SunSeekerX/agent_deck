package ui

import (
	"time"

	"agent_deck/internal/drivers/hwids"
	"agent_deck/internal/drivers/windrv"
	drivermgr "agent_deck/internal/modules/driver_manager"
)

// LoadDemoData 加载演示模式下的拟真驱动管理数据（不触碰真实系统）。
func (m *Module) LoadDemoData() {
	now := time.Now()
	nvMatch := &hwids.Match{
		Bus:             "PCI",
		VendorID:        "10DE",
		DeviceID:        "2684",
		SubVendorID:     "1458",
		SubDeviceID:     "4090",
		VendorName:      "NVIDIA Corporation",
		DeviceName:      "AD102 [GeForce RTX 4090]",
		SubVendorName:   "Gigabyte Technology Co., Ltd",
		OfficialSupport: hwids.ResolveOfficialSupport("10DE", "1458", "NVIDIA"),
	}
	intelMatch := &hwids.Match{
		Bus:             "PCI",
		VendorID:        "8086",
		DeviceID:        "272B",
		VendorName:      "Intel Corporation",
		DeviceName:      "Wi-Fi 7 BE200",
		OfficialSupport: hwids.ResolveOfficialSupport("8086", "", "Intel"),
	}
	rtkMatch := &hwids.Match{
		Bus:             "PCI",
		VendorID:        "10EC",
		DeviceID:        "8126",
		VendorName:      "Realtek Semiconductor Co., Ltd.",
		DeviceName:      "RTL8126 5GbE Controller",
		OfficialSupport: hwids.ResolveOfficialSupport("10EC", "", "Realtek"),
	}

	devs := []windrv.DeviceInfo{
		{
			InstanceID:    `PCI\VEN_10DE&DEV_2684&SUBSYS_40901458&REV_A1\4&1A2B3C&0&0008`,
			FriendlyName:  "NVIDIA GeForce RTX 4090",
			Class:         "Display",
			Category:      "gpu",
			Manufacturer:  "NVIDIA",
			Provider:      "NVIDIA",
			DriverInf:     "oem58.inf",
			DriverVersion: "32.0.15.7242",
			FriendlyVer:   "572.42",
			DriverDate:    now.AddDate(0, -1, 0),
			HardwareIDs:   []string{`PCI\VEN_10DE&DEV_2684&SUBSYS_40901458&REV_A1`},
			Present:       true,
			SignerLabel:   "WHQL",
			SignerName:    "Microsoft Windows Hardware Compatibility Publisher",
			HWMatch:       nvMatch,
		},
		{
			InstanceID:    `PCI\VEN_8086&DEV_272B&SUBSYS_00F48086&REV_1A\4&2B3C4D&0&00E0`,
			FriendlyName:  "Intel(R) Wi-Fi 7 BE200 320MHz",
			Class:         "Net",
			Category:      "network",
			Manufacturer:  "Intel Corporation",
			Provider:      "Intel",
			DriverInf:     "oem42.inf",
			DriverVersion: "23.110.0.5",
			DriverDate:    now.AddDate(0, -2, 0),
			HardwareIDs:   []string{`PCI\VEN_8086&DEV_272B&SUBSYS_00F48086&REV_1A`},
			Present:       true,
			SignerLabel:   "WHQL",
			HWMatch:       intelMatch,
		},
		{
			InstanceID:    `PCI\VEN_10EC&DEV_8126&SUBSYS_E0001458&REV_01\4&9C1D2E&0&00E4`,
			FriendlyName:  "Realtek Gaming 5GbE Family Controller",
			Class:         "Net",
			Category:      "network",
			Manufacturer:  "Realtek",
			Provider:      "Realtek",
			DriverInf:     "oem31.inf",
			DriverVersion: "10.72.524.2024",
			DriverDate:    now.AddDate(0, -5, 0),
			HardwareIDs:   []string{`PCI\VEN_10EC&DEV_8126&SUBSYS_E0001458&REV_01`},
			Present:       true,
			ProblemCode:   43,
			SignerLabel:   "WHQL",
			HWMatch:       rtkMatch,
		},
		{
			InstanceID:   `USB\VID_046D&PID_C548\6&1A2B3C4D&0&2`,
			FriendlyName: "Logitech Bolt Receiver (Disconnected)",
			Class:        "HIDClass",
			Category:     "usb",
			Manufacturer: "Logitech",
			Provider:     "Logitech",
			DriverInf:    "oem19.inf",
			Present:      false,
		},
	}

	pkgs := []windrv.DriverPackage{
		{
			PublishedName: "oem58.inf",
			OriginalName:  "nv_dispig.inf",
			StoreFolder:   `C:\Windows\System32\DriverStore\FileRepository\nv_dispig.inf_amd64_demo58`,
			Class:         "Display",
			Provider:      "NVIDIA",
			SignerLabel:   "WHQL",
			SignerName:    "Microsoft Windows Hardware Compatibility Publisher",
			Version:       windrv.DriverVersion{Major: 32, Minor: 0, Build: 15, Revision: 7242},
			Date:          now.AddDate(0, -1, 0),
			SizeBytes:     958 * (1 << 20),
			SizeExact:     true,
			Devices:       []windrv.DeviceRef{{InstanceID: devs[0].InstanceID, Name: devs[0].FriendlyName, Present: true}},
		},
		{
			PublishedName: "oem41.inf",
			OriginalName:  "nv_dispig.inf",
			StoreFolder:   `C:\Windows\System32\DriverStore\FileRepository\nv_dispig.inf_amd64_demo41`,
			Class:         "Display",
			Provider:      "NVIDIA",
			SignerLabel:   "WHQL",
			Version:       windrv.DriverVersion{Major: 32, Minor: 0, Build: 15, Revision: 6614},
			Date:          now.AddDate(0, -4, 0),
			SizeBytes:     912 * (1 << 20),
			SizeExact:     true,
		},
		{
			PublishedName: "oem35.inf",
			OriginalName:  "nv_dispig.inf",
			StoreFolder:   `C:\Windows\System32\DriverStore\FileRepository\nv_dispig.inf_amd64_demo35`,
			Class:         "Display",
			Provider:      "NVIDIA",
			SignerLabel:   "WHQL",
			Version:       windrv.DriverVersion{Major: 32, Minor: 0, Build: 15, Revision: 6094},
			Date:          now.AddDate(0, -7, 0),
			SizeBytes:     884 * (1 << 20),
			SizeExact:     true,
		},
		{
			PublishedName: "oem42.inf",
			OriginalName:  "netwtw6e.inf",
			StoreFolder:   `C:\Windows\System32\DriverStore\FileRepository\netwtw6e.inf_amd64_demo42`,
			Class:         "Net",
			Provider:      "Intel",
			SignerLabel:   "WHQL",
			Version:       windrv.DriverVersion{Major: 23, Minor: 110, Build: 0, Revision: 5},
			Date:          now.AddDate(0, -2, 0),
			SizeBytes:     76 * (1 << 20),
			SizeExact:     true,
			Devices:       []windrv.DeviceRef{{InstanceID: devs[1].InstanceID, Name: devs[1].FriendlyName, Present: true}},
		},
	}

	windrv.ClassifyPackages(pkgs, m.ws.Cfg.ProtectedKeySet())

	var totalBytes, oldBytes int64
	oldCnt := 0
	for _, p := range pkgs {
		totalBytes += p.SizeBytes
		if p.Status == windrv.StatusOldSuperseded || p.Status == windrv.StatusOldDuplicate {
			oldCnt++
			oldBytes += p.SizeBytes
		}
	}

	m.ws.Snapshot = windrv.Snapshot{
		Devices:            devs,
		Packages:           pkgs,
		LayoutVerified:     true,
		TotalPackagesBytes: totalBytes,
		OldPackagesCount:   oldCnt,
		OldPackagesBytes:   oldBytes,
		ProblemDeviceCount: 1,
		GhostDeviceCount:   1,
		ScannedAt:          now,
		ElapsedMs:          142,
	}
	m.ws.Updates = drivermgr.UpdateCheckReport{
		WUACandidates: []windrv.UpdateCandidate{
			{
				Source:       "wua",
				ID:           "wua:demo-intel-wifi",
				Title:        "Intel Corporation - Net - 23.120.0.3",
				Version:      "23.120.0.3",
				Date:         now.AddDate(0, 0, -10),
				SizeBytes:    28 * (1 << 20),
				Class:        "Net",
				Manufacturer: "Intel Corporation",
				DeviceName:   "Intel(R) Wi-Fi 7 BE200 320MHz",
				TrustLevel:   "official_wua",
			},
		},
		OfficialVendors: drivermgr.CollectOfficialVendors(devs),
		CheckedAt:       now,
	}
	m.ws.Backups = []windrv.BackupSummary{
		{
			ID:           "backup_20261205_140000",
			Dir:          `dev_data\driver_backups\backup_20261205_140000`,
			CreatedAt:    now.Add(-24 * time.Hour),
			PackageCount: 18,
			TotalBytes:   1620 * (1 << 20),
			Verified:     true,
		},
	}
	m.ws.Loaded = true
	m.ws.UpdatesLoaded = true
	m.ws.rev.Bump()
	m.bumpAll()
}

// RefreshDemoLocalizedData 在语言热切换时触发视图重绘。
func (m *Module) RefreshDemoLocalizedData() {
	m.ws.rev.Bump()
	m.bumpAll()
}
