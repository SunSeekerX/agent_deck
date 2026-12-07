package ui

import (
	"time"

	"agent_deck/internal/kit/i18n"
	disklens "agent_deck/internal/modules/disk_lens"
)

func buildDemoDiskTargets() []disklens.ScanTarget {
	return []disklens.ScanTarget{
		{
			ID:            "drive:c:",
			Kind:          disklens.TargetDrive,
			Label:         "C: (System)",
			Path:          `C:\`,
			OSFamily:      "windows11",
			FileSystem:    "NTFS",
			TotalBytes:    512 << 30,
			UsedBytes:     346 << 30,
			FreeBytes:     166 << 30,
			SupportsMFT:   true,
			IsSystemDrive: true,
		},
		{
			ID:          "drive:d:",
			Kind:        disklens.TargetDrive,
			Label:       "D: (Workspace)",
			Path:        `D:\`,
			OSFamily:    "windows11",
			FileSystem:  "NTFS",
			TotalBytes:  1024 << 30,
			UsedBytes:   418 << 30,
			FreeBytes:   606 << 30,
			SupportsMFT: true,
		},
		{
			ID:           "wsl:ubuntu-24.04",
			Kind:         disklens.TargetWSL,
			Label:        "WSL · Ubuntu-24.04",
			Path:         "/",
			Distro:       "Ubuntu-24.04",
			OSFamily:     "ubuntu",
			FileSystem:   "ext4",
			TotalBytes:   256 << 30,
			UsedBytes:    38 << 30,
			FreeBytes:    218 << 30,
			VHDXPath:     `C:\Users\demo\AppData\Local\Packages\CanonicalGroupLimited.Ubuntu24.04LTS\LocalState\ext4.vhdx`,
			VHDXPhysical: 54 << 30,
		},
	}
}

func buildDemoDiskTree(target disklens.ScanTarget, rm *disklens.RuleManager) *disklens.ScanTree {
	now := time.Now().Unix()
	if target.Kind == disklens.TargetWSL {
		tree := disklens.NewScanTree(target, disklens.EngineWSLHelper, 64)
		home := tree.AddChild(0, "home", disklens.FlagDir, now-3600, 0, 0)
		demo := tree.AddChild(home, "demo", disklens.FlagDir, now-1200, 0, 0)

		ollama := tree.AddChild(demo, ".ollama", disklens.FlagDir|disklens.FlagHidden, now-7200, 0, 0)
		models := tree.AddChild(ollama, "models", disklens.FlagDir, now-7200, 0, 0)
		tree.AddChild(models, "qwen2.5-coder-32b.gguf", 0, now-7200, 18<<30, 18<<30)

		cache := tree.AddChild(demo, ".cache", disklens.FlagDir|disklens.FlagHidden, now-600, 0, 0)
		hf := tree.AddChild(cache, "huggingface", disklens.FlagDir, now-86400, 0, 0)
		tree.AddChild(hf, "model-00001.safetensors", 0, now-86400, 6<<30, 6<<30)
		pip := tree.AddChild(cache, "pip", disklens.FlagDir, now-3600, 0, 0)
		tree.AddChild(pip, "torch-2.6.0-cp312.whl", 0, now-3600, 2400<<20, 2400<<20)
		gob := tree.AddChild(cache, "go-build", disklens.FlagDir, now-1800, 0, 0)
		tree.AddChild(gob, "build-cache.pack", 0, now-1800, 1650<<20, 1650<<20)

		vss := tree.AddChild(demo, ".vscode-server", disklens.FlagDir|disklens.FlagHidden, now-4000, 0, 0)
		tree.AddChild(vss, "server-bin.tar", 0, now-4000, 1450<<20, 1450<<20)

		codeDir := tree.AddChild(demo, "projects", disklens.FlagDir, now-900, 0, 0)
		nm := tree.AddChild(codeDir, "node_modules", disklens.FlagDir, now-900, 0, 0)
		tree.AddChild(nm, "vendor-chunks.js", 0, now-900, 2100<<20, 2100<<20)

		varDir := tree.AddChild(0, "var", disklens.FlagDir, now-5000, 0, 0)
		varLib := tree.AddChild(varDir, "lib", disklens.FlagDir, now-5000, 0, 0)
		dkr := tree.AddChild(varLib, "docker", disklens.FlagDir, now-5000, 0, 0)
		tree.AddChild(dkr, "overlay2-layers.img", 0, now-5000, 5200<<20, 5200<<20)
		varCache := tree.AddChild(varDir, "cache", disklens.FlagDir, now-5000, 0, 0)
		apt := tree.AddChild(varCache, "apt", disklens.FlagDir, now-5000, 0, 0)
		tree.AddChild(apt, "archives.deb", 0, now-5000, 620<<20, 620<<20)

		usr := tree.AddChild(0, "usr", disklens.FlagDir, now-864000, 0, 0)
		tree.AddChild(usr, "lib-packages.so", 0, now-864000, 2800<<20, 2800<<20)

		tree.ElapsedMs = 420
		tree.VHDX = &disklens.VHDXSummary{
			Distro:        target.Distro,
			VHDXPath:      target.VHDXPath,
			PhysicalBytes: target.VHDXPhysical,
			WSLTotalBytes: target.TotalBytes,
			WSLFreeBytes:  target.FreeBytes,
		}
		tree.Finalize()
		ae := disklens.CachedAttributionEngine(rm, nil, "wsl")
		ae.ApplyToTree(tree)
		return tree
	}

	tree := disklens.NewScanTree(target, disklens.EngineMFT, 96)
	users := tree.AddChild(0, "Users", disklens.FlagDir, now-300, 0, 0)
	me := tree.AddChild(users, "demo", disklens.FlagDir, now-300, 0, 0)

	docs := tree.AddChild(me, "Documents", disklens.FlagDir, now-300, 0, 0)
	wechat := tree.AddChild(docs, "WeChat Files", disklens.FlagDir, now-300, 0, 0)
	tree.AddChild(wechat, "MsgAttach.db", 0, now-300, 42<<30, 42<<30)

	appData := tree.AddChild(me, "AppData", disklens.FlagDir|disklens.FlagHidden, now-600, 0, 0)
	local := tree.AddChild(appData, "Local", disklens.FlagDir, now-600, 0, 0)
	dkr := tree.AddChild(local, "Docker", disklens.FlagDir, now-1200, 0, 0)
	dkrWSL := tree.AddChild(dkr, "wsl", disklens.FlagDir, now-1200, 0, 0)
	tree.AddChild(dkrWSL, "docker_data.vhdx", 0, now-1200, 38<<30, 38<<30)

	nv := tree.AddChild(local, "NVIDIA", disklens.FlagDir, now-2400, 0, 0)
	dx := tree.AddChild(nv, "DXCache", disklens.FlagDir, now-2400, 0, 0)
	tree.AddChild(dx, "shader_pipeline_cache.bin", 0, now-2400, 4600<<20, 4600<<20)

	jb := tree.AddChild(local, "JetBrains", disklens.FlagDir, now-4800, 0, 0)
	tree.AddChild(jb, "GoLand2025.3-index.dat", 0, now-4800, 8400<<20, 8400<<20)

	npm := tree.AddChild(local, "pnpm", disklens.FlagDir, now-3600, 0, 0)
	pstore := tree.AddChild(npm, "store", disklens.FlagDir, now-3600, 0, 0)
	tree.AddChild(pstore, "v3-content-addressable.tar", 0, now-3600, 7200<<20, 7200<<20)

	tmp := tree.AddChild(local, "Temp", disklens.FlagDir, now-100, 0, 0)
	tree.AddChild(tmp, "installer_unpack_8841.tmp", 0, now-100, 3100<<20, 3100<<20)

	leftoverDir := tree.AddChild(local, "LegacyGameLauncher", disklens.FlagDir, now-86400*90, 0, 0)
	tree.AddChild(leftoverDir, "patch_archive_old.pak", 0, now-86400*90, 6800<<20, 6800<<20)

	roaming := tree.AddChild(appData, "Roaming", disklens.FlagDir, now-1200, 0, 0)
	codeApp := tree.AddChild(roaming, "Code", disklens.FlagDir, now-1200, 0, 0)
	codeCache := tree.AddChild(codeApp, "CachedData", disklens.FlagDir, now-1200, 0, 0)
	tree.AddChild(codeCache, "v8-compile-cache.bin", 0, now-1200, 1900<<20, 1900<<20)

	claudeDir := tree.AddChild(me, ".claude", disklens.FlagDir|disklens.FlagHidden, now-120, 0, 0)
	tree.AddChild(claudeDir, "sessions.jsonl", 0, now-120, 860<<20, 860<<20)

	ollama := tree.AddChild(me, ".ollama", disklens.FlagDir|disklens.FlagHidden, now-9000, 0, 0)
	omodels := tree.AddChild(ollama, "models", disklens.FlagDir, now-9000, 0, 0)
	tree.AddChild(omodels, "deepseek-r1-32b.gguf", 0, now-9000, 21<<30, 21<<30)

	codeRoot := tree.AddChild(me, "code", disklens.FlagDir, now-500, 0, 0)
	nm := tree.AddChild(codeRoot, "node_modules", disklens.FlagDir, now-500, 0, 0)
	tree.AddChild(nm, "monorepo-deps.pack", 0, now-500, 5400<<20, 5400<<20)

	pf86 := tree.AddChild(0, "Program Files (x86)", disklens.FlagDir, now-86400*14, 0, 0)
	steam := tree.AddChild(pf86, "Steam", disklens.FlagDir, now-86400*14, 0, 0)
	tree.AddChild(steam, "cyber_world_assets.pak", 0, now-86400*14, 78<<30, 78<<30)

	winDir := tree.AddChild(0, "Windows", disklens.FlagDir|disklens.FlagSystem, now-86400*2, 0, 0)
	winsxs := tree.AddChild(winDir, "WinSxS", disklens.FlagDir|disklens.FlagSystem, now-86400*2, 0, 0)
	tree.AddChild(winsxs, "components.wim", 0, now-86400*2, 11<<30, 11<<30)
	tree.AddChild(winsxs, "components_link.wim", disklens.FlagHardlink, now-86400*2, 11<<30, 0)
	sd := tree.AddChild(winDir, "SoftwareDistribution", disklens.FlagDir, now-86400*3, 0, 0)
	sdd := tree.AddChild(sd, "Download", disklens.FlagDir, now-86400*3, 0, 0)
	tree.AddChild(sdd, "kb5048667.msu", 0, now-86400*3, 2700<<20, 2700<<20)

	tree.AddChild(0, "hiberfil.sys", disklens.FlagSystem|disklens.FlagHidden, now-60, 13<<30, 13<<30)

	tree.ElapsedMs = 1180
	tree.Finalize()

	demoEnv := map[string]string{
		"USERPROFILE":       `C:\Users\demo`,
		"LOCALAPPDATA":      `C:\Users\demo\AppData\Local`,
		"APPDATA":           `C:\Users\demo\AppData\Roaming`,
		"PROGRAMDATA":       `C:\ProgramData`,
		"PROGRAMFILES":      `C:\Program Files`,
		"PROGRAMFILES(X86)": `C:\Program Files (x86)`,
		"WINDIR":            `C:\Windows`,
		"TEMP":              `C:\Users\demo\AppData\Local\Temp`,
	}
	ae := disklens.NewAttributionEngineWithEnv(rm, nil, "windows", demoEnv)
	ae.ApplyToTree(tree)

	ai := int32(len(tree.Attributions))
	tree.Attributions = append(tree.Attributions, disklens.Attribution{
		AppID:      "demo_legacy_launcher",
		AppName:    i18n.T("t_disk_demo_leftover_app"),
		Vendor:     "LegacySoft",
		Category:   "game",
		IconID:     "game",
		Role:       disklens.RoleCache,
		Safety:     disklens.SafetySafe,
		Note:       i18n.T("t_disk_demo_leftover_note"),
		Source:     "local_app",
		IsLeftover: true,
		Evidence:   "not_in_uninstall_registry",
	})
	tree.Nodes[leftoverDir].AttrIdx = ai
	tree.AttributedNodes = append(tree.AttributedNodes, leftoverDir)
	tree.RefreshDerived(200)
	return tree
}

// buildDemoBrowseEntries 为未分析状态的普通文件管理模式生成单层目录演示列表（带实时软件归属匹配）。
func buildDemoBrowseEntries(target disklens.ScanTarget, dirPath string, rm *disklens.RuleManager) []disklens.BrowseEntry {
	now := time.Now().Unix()
	osKind := "windows"
	if target.Kind == disklens.TargetWSL {
		osKind = "wsl"
	}
	var ae *disklens.AttributionEngine
	if rm != nil {
		if osKind == "windows" {
			demoEnv := map[string]string{
				"USERPROFILE":       `C:\Users\demo`,
				"LOCALAPPDATA":      `C:\Users\demo\AppData\Local`,
				"APPDATA":           `C:\Users\demo\AppData\Roaming`,
				"PROGRAMDATA":       `C:\ProgramData`,
				"PROGRAMFILES":      `C:\Program Files`,
				"PROGRAMFILES(X86)": `C:\Program Files (x86)`,
				"WINDIR":            `C:\Windows`,
				"TEMP":              `C:\Users\demo\AppData\Local\Temp`,
			}
			ae = disklens.NewAttributionEngineWithEnv(rm, nil, "windows", demoEnv)
		} else {
			ae = disklens.CachedAttributionEngine(rm, nil, "wsl")
		}
	}

	makeEntry := func(name, full string, isDir bool, flags uint16, size int64, mtime int64) disklens.BrowseEntry {
		if isDir {
			flags |= disklens.FlagDir
		}
		var attr *disklens.Attribution
		if ae != nil {
			attr = ae.MatchSinglePath(full, isDir, size)
		}
		return disklens.BrowseEntry{
			Name:        name,
			FullPath:    full,
			IsDir:       isDir,
			Flags:       flags,
			LogicalSize: size,
			AllocSize:   size,
			ModTime:     mtime,
			Attr:        attr,
		}
	}

	if target.Kind == disklens.TargetWSL {
		return []disklens.BrowseEntry{
			makeEntry("home", "/home", true, 0, 0, now-600),
			makeEntry("var", "/var", true, 0, 0, now-3600),
			makeEntry("usr", "/usr", true, 0, 0, now-86400),
			makeEntry("etc", "/etc", true, 0, 0, now-7200),
			makeEntry("opt", "/opt", true, 0, 0, now-14400),
			makeEntry("tmp", "/tmp", true, 0, 0, now-120),
		}
	}

	root := disklens.NormalizeBrowsePath(target, dirPath)
	if root == `D:\` {
		return []disklens.BrowseEntry{
			makeEntry("code", `D:\code`, true, 0, 0, now-300),
			makeEntry("node_modules", `D:\node_modules`, true, 0, 0, now-900),
			makeEntry("SteamLibrary", `D:\SteamLibrary`, true, 0, 0, now-86400*4),
			makeEntry(".ollama", `D:\.ollama`, true, disklens.FlagHidden, 0, now-3600),
			makeEntry("DockerData", `D:\DockerData`, true, 0, 0, now-1800),
			makeEntry("Temp", `D:\Temp`, true, 0, 0, now-240),
			makeEntry("backup_2026_12.tar.zst", `D:\backup_2026_12.tar.zst`, false, 0, 4800<<20, now-7200),
			makeEntry("qwen2.5-coder-14b.gguf", `D:\qwen2.5-coder-14b.gguf`, false, 0, 8900<<20, now-14400),
			makeEntry("README.md", `D:\README.md`, false, 0, 12*1024, now-600),
		}
	}

	return []disklens.BrowseEntry{
		makeEntry("Users", `C:\Users`, true, 0, 0, now-300),
		makeEntry("Program Files", `C:\Program Files`, true, 0, 0, now-86400*2),
		makeEntry("Program Files (x86)", `C:\Program Files (x86)`, true, 0, 0, now-86400*5),
		makeEntry("ProgramData", `C:\ProgramData`, true, disklens.FlagHidden, 0, now-3600),
		makeEntry("Windows", `C:\Windows`, true, disklens.FlagSystem, 0, now-86400),
		makeEntry("hiberfil.sys", `C:\hiberfil.sys`, false, disklens.FlagSystem|disklens.FlagHidden, 13<<30, now-60),
	}
}
