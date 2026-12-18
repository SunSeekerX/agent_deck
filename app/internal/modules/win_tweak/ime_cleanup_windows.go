//go:build windows

package wintweak

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	winreg "golang.org/x/sys/windows/registry"

	"agent_deck/internal/kit/i18n"
)

var (
	procGetUserDefaultUILanguage = kernel32TweakDLL.NewProc("GetUserDefaultUILanguage")
	procGetKeyboardLayoutList    = user32TweakDLL.NewProc("GetKeyboardLayoutList")
	procUnloadKeyboardLayout     = user32TweakDLL.NewProc("UnloadKeyboardLayout")
)

type imeCleanupScope struct {
	UserProfilePath    string
	PreloadPath        string
	CTFTipPath         string
	CTFAssemblyPath    string
	CTFAssembliesPath  string
	CTFSortLangPath    string
	DesktopPath        string
	DesktopMuiPath     string
	UseWinLangCmdlets  bool
	UnloadLiveHKLs     bool
	OverrideActiveUIID uint16
	DisableActiveUIChk bool
	languagePS         func(context.Context, string, any) error
	unloadLayouts      func(map[string]bool) (int, int, error)
}

func defaultIMECleanupScope() imeCleanupScope {
	return imeCleanupScope{
		UserProfilePath:   `Control Panel\International\User Profile`,
		PreloadPath:       `Keyboard Layout\Preload`,
		CTFTipPath:        `Software\Microsoft\CTF\TIP`,
		CTFAssemblyPath:   `Software\Microsoft\CTF\SortOrder\AssemblyItem`,
		CTFAssembliesPath: `Software\Microsoft\CTF\Assemblies`,
		CTFSortLangPath:   `Software\Microsoft\CTF\SortOrder\Language`,
		DesktopPath:       `Control Panel\Desktop`,
		DesktopMuiPath:    `Control Panel\Desktop\MuiCached`,
		UseWinLangCmdlets: true,
		UnloadLiveHKLs:    true,
		unloadLayouts:     unloadTraditionalHKLsNative,
	}
}

// ProbeExtraTraditionalIME 纯 Go 零子进程探测当前登录用户是否安全支持清理多余繁体中文输入语言。
func ProbeExtraTraditionalIME() IMECleanupState {
	return probeExtraTraditionalIMEScoped(defaultIMECleanupScope())
}

// CleanExtraTraditionalIME 在当前登录用户上下文（严禁跨账户 UAC 提权）创建增量快照并清理多余繁体中文输入语言。
func CleanExtraTraditionalIME(ctx context.Context, snapDir string, confirmed IMECleanupState) (IMECleanupResult, error) {
	return cleanExtraTraditionalIMEScoped(ctx, snapDir, defaultIMECleanupScope(), confirmed)
}

// RestoreExtraTraditionalIMEFromSnapshot 按增量差量快照将曾清理的繁体输入语言插回当前配置，不覆盖其间新增的其他键盘与设置。
func RestoreExtraTraditionalIMEFromSnapshot(ctx context.Context, snapPath, snapDir string) (IMECleanupResult, error) {
	return restoreExtraTraditionalIMEScoped(ctx, snapPath, snapDir, defaultIMECleanupScope())
}

func activeUserUILangID(scope imeCleanupScope) uint16 {
	if scope.DisableActiveUIChk {
		return scope.OverrideActiveUIID
	}
	if scope.OverrideActiveUIID != 0 {
		return scope.OverrideActiveUIID
	}
	if procGetUserDefaultUILanguage.Find() == nil {
		r, _, _ := procGetUserDefaultUILanguage.Call()
		return uint16(r & 0xFFFF)
	}
	return 0
}

func readRegMultiOrSingleStrings(root winreg.Key, subPath, valueName string) ([]string, bool) {
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		return nil, false
	}
	defer k.Close()
	if list, _, lerr := k.GetStringsValue(valueName); lerr == nil {
		var cleaned []string
		for _, item := range list {
			if t := strings.TrimSpace(item); t != "" {
				cleaned = append(cleaned, t)
			}
		}
		return cleaned, len(cleaned) > 0
	}
	if single, _, serr := k.GetStringValue(valueName); serr == nil {
		if t := strings.TrimSpace(single); t != "" {
			return []string{t}, true
		}
	}
	return nil, false
}

type namedRegString struct {
	Name  string
	Value string
}

func readSortedNumericRegStrings(root winreg.Key, subPath string) ([]namedRegString, error) {
	k, err := winreg.OpenKey(root, subPath, winreg.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, winreg.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer k.Close()
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, err
	}
	sort.Slice(names, func(i, j int) bool {
		ni, ei := strconv.Atoi(strings.TrimSpace(names[i]))
		nj, ej := strconv.Atoi(strings.TrimSpace(names[j]))
		if ei == nil && ej == nil && ni != nj {
			return ni < nj
		}
		if ei == nil && ej != nil {
			return true
		}
		if ei != nil && ej == nil {
			return false
		}
		return names[i] < names[j]
	})
	out := make([]namedRegString, 0, len(names))
	for _, n := range names {
		if _, err := strconv.ParseUint(n, 10, 32); err != nil {
			continue
		}
		v, kind, verr := k.GetStringValue(n)
		if verr != nil {
			return nil, verr
		}
		if kind != winreg.SZ || !validIMELayout(v) {
			return nil, imeChangedError()
		}
		out = append(out, namedRegString{Name: n, Value: v})
	}
	return out, nil
}

func probeExtraTraditionalIMEScoped(scope imeCleanupScope) IMECleanupState {
	_, st, err := readIMEState(scope)
	if err != nil {
		return IMECleanupState{Error: i18n.FormatError(err)}
	}
	return st
}

func imeChangedError() error {
	return i18n.NewError("t_sysops_ime_changed", "输入语言或键盘设置已变化，请重新检测并确认。", nil, nil)
}

func imeUnsafeError() error {
	return i18n.NewError("t_sysops_ime_invalid", "输入法快照不完整或与当前账户不匹配，已停止回退。", nil, nil)
}

func imeOwner(scope imeCleanupScope) (string, error) {
	current, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	// 另一个管理员账户启动的窗口不能代替桌面用户确认。
	if scope.UseWinLangCmdlets && scope.languagePS == nil {
		var pid uint32
		hwnd := windows.GetShellWindow()
		if hwnd == 0 {
			return "", imeUnsafeError()
		}
		if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
			return "", err
		}
		shell, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			return "", err
		}
		defer windows.CloseHandle(shell)
		var token windows.Token
		if err := windows.OpenProcessToken(shell, windows.TOKEN_QUERY, &token); err != nil {
			return "", err
		}
		defer token.Close()
		user, err := token.GetTokenUser()
		if err != nil {
			return "", err
		}
		if !current.User.Sid.Equals(user.User.Sid) {
			return "", imeUnsafeError()
		}
	}
	return current.User.Sid.String(), nil
}

func readIMEState(scope imeCleanupScope) (imeImage, IMECleanupState, error) {
	img := imeImage{Trees: make(map[string]imeTree), Tips: make(map[string]uint32)}
	var in IMEProbeInput
	in.ActiveUserUILangID = activeUserUILangID(scope)
	in.UserLangs, in.UserLangsReadOK = readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.UserProfilePath, "Languages")
	if !in.UserLangsReadOK {
		return img, IMECleanupState{}, imeChangedError()
	}
	img.Languages = in.UserLangs
	if !validIMELanguages(img.Languages) {
		return img, IMECleanupState{}, imeChangedError()
	}
	in.DesktopPreferredUI, _ = readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.DesktopPath, "PreferredUILanguages")
	in.MachinePreferredUI, _ = readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.DesktopMuiPath, "MachinePreferredUILanguages")
	if !scope.DisableActiveUIChk {
		if k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Nls\Language`, winreg.QUERY_VALUE); err == nil {
			in.SystemDefaultLangID, _, _ = k.GetStringValue("Default")
			_ = k.Close()
		}
	}
	wb := &windowsBackend{}
	for _, v := range []struct {
		name  string
		val   **string
		field *string
	}{
		{"WindowsOverride", &img.WindowsOverride, &in.WindowsOverride},
		{"InputMethodOverride", &img.InputOverride, &in.InputMethodOverride},
	} {
		s, err := wb.ReadRegValue("HKCU", scope.UserProfilePath, v.name)
		if err != nil {
			return img, IMECleanupState{}, err
		}
		if s.ValExisted {
			if s.Kind != RegSZ {
				return img, IMECleanupState{}, imeChangedError()
			}
			*v.val = &s.StringValue
			*v.field = s.StringValue
		}
	}
	for _, v := range []struct {
		path string
		vals *[]string
	}{{scope.PreloadPath, &img.Preload}, {scope.CTFSortLangPath, &img.SortOrder}} {
		items, err := readSortedNumericRegStrings(winreg.CURRENT_USER, v.path)
		if err != nil {
			return img, IMECleanupState{}, err
		}
		for _, item := range items {
			*v.vals = append(*v.vals, item.Value)
		}
	}
	in.PreloadKLIDs = img.Preload
	in.CTFEnabledTradLangIDs = slices.Clone(img.SortOrder)
	for _, parent := range []string{scope.UserProfilePath, scope.CTFAssemblyPath, scope.CTFAssembliesPath} {
		subs, err := imeSubkeys(parent)
		if err != nil {
			return img, IMECleanupState{}, err
		}
		for _, sub := range subs {
			if parent == scope.UserProfilePath {
				if !IsTraditionalChineseLangTag(sub) || !validIMETag(sub) {
					continue
				}
			} else {
				if !IsTraditionalChineseKLID(sub) {
					continue
				}
				in.CTFEnabledTradLangIDs = append(in.CTFEnabledTradLangIDs, sub)
			}
			path := parent + `\` + sub
			tree, err := readIMETree(wb, path)
			if err != nil {
				return img, IMECleanupState{}, err
			}
			if tree.Registry.Existed {
				img.Trees[strings.ToLower(path)] = tree
			}
		}
	}
	ids, err := imeSubkeys(scope.CTFTipPath)
	if err != nil {
		return img, IMECleanupState{}, err
	}
	for _, id := range ids {
		parent := scope.CTFTipPath + `\` + id + `\LanguageProfile`
		langs, err := imeSubkeys(parent)
		if err != nil {
			return img, IMECleanupState{}, err
		}
		for _, lang := range langs {
			if !IsTraditionalChineseKLID(lang) {
				continue
			}
			dir := parent + `\` + lang
			profiles, err := imeSubkeys(dir)
			if err != nil {
				return img, IMECleanupState{}, err
			}
			for _, prof := range profiles {
				path := dir + `\` + prof
				v, err := wb.ReadRegValue("HKCU", path, "Enable")
				if err != nil {
					return img, IMECleanupState{}, err
				}
				if v.ValExisted {
					if v.Kind != RegDWORD {
						return img, IMECleanupState{}, imeChangedError()
					}
					img.Tips[strings.ToLower(path)] = v.DWORDValue
					if v.DWORDValue != 0 {
						in.CTFEnabledTradLangIDs = appendUniqueCI(in.CTFEnabledTradLangIDs, lang)
					}
				}
			}
		}
	}
	st := EvaluateExtraTraditionalIME(in)
	if st.Supported {
		for _, tree := range img.Trees {
			if tag := imeProfileTag(scope, tree.Registry.Path); tag != "" {
				st.DetectedLangTags = appendUniqueCI(st.DetectedLangTags, tag)
				st.HasExtraTraditional = true
			}
		}
	}
	raw, err := json.Marshal([]any{in, img})
	if err != nil {
		return img, IMECleanupState{}, err
	}
	st.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	return img, st, nil
}

func imeSubkeys(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	k, err := winreg.OpenKey(winreg.CURRENT_USER, path, winreg.ENUMERATE_SUB_KEYS)
	if errors.Is(err, winreg.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer k.Close()
	subs, err := k.ReadSubKeyNames(-1)
	sort.Strings(subs)
	return subs, err
}

func resolveNonTraditionalTargetUILang(scope imeCleanupScope) (string, error) {
	if prefs, ok := readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.DesktopPath, "PreferredUILanguages"); ok {
		if tag := firstNonEmptyLang(prefs); validIMETag(tag) && !IsTraditionalChineseLangTag(tag) {
			return tag, nil
		}
	}
	// 显示语言不能从已安装的输入法推断。
	if id := activeUserUILangID(scope); id != 0 {
		var name [85]uint16
		n, _, _ := kernel32TweakDLL.NewProc("LCIDToLocaleName").Call(uintptr(id), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), 0)
		if n > 1 {
			tag := windows.UTF16ToString(name[:])
			if validIMETag(tag) && !IsTraditionalChineseLangTag(tag) {
				return tag, nil
			}
		}
	}
	return "", imeChangedError()
}

func findFirstSimplifiedTipInReg(userProfilePath string) string {
	upKey, err := winreg.OpenKey(winreg.CURRENT_USER, userProfilePath, winreg.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	subs, serr := upKey.ReadSubKeyNames(-1)
	_ = upKey.Close()
	if serr != nil {
		return ""
	}
	sort.Strings(subs)
	for _, sub := range subs {
		if !IsSimplifiedChineseLangTag(sub) {
			continue
		}
		sk, skerr := winreg.OpenKey(winreg.CURRENT_USER, userProfilePath+`\`+sub, winreg.QUERY_VALUE)
		if skerr != nil {
			continue
		}
		vnames, verr := sk.ReadValueNames(-1)
		_ = sk.Close()
		if verr != nil {
			continue
		}
		sort.Strings(vnames)
		for _, vn := range vnames {
			if strings.Contains(vn, ":") && IsSimplifiedChineseKLID(strings.SplitN(vn, ":", 2)[0]) {
				return vn
			}
		}
	}
	return ""
}

func readIMETree(wb *windowsBackend, path string) (imeTree, error) {
	t, err := wb.ReadRegTree("HKCU", path)
	if err != nil {
		return imeTree{}, err
	}
	tree := imeTree{Registry: t, DACL: map[string]string{}}
	sort.Slice(t.Keys, func(i, j int) bool { return t.Keys[i].Path < t.Keys[j].Path })
	for _, key := range t.Keys {
		sort.Slice(key.Values, func(i, j int) bool { return key.Values[i].Name < key.Values[j].Name })
		k, err := winreg.OpenKey(winreg.CURRENT_USER, key.Path, windows.READ_CONTROL)
		if err != nil {
			return imeTree{}, err
		}
		sd, err := windows.GetSecurityInfo(windows.Handle(k), windows.SE_REGISTRY_KEY, windows.DACL_SECURITY_INFORMATION)
		_ = k.Close()
		if err != nil {
			return imeTree{}, err
		}
		if sd == nil {
			return imeTree{}, imeUnsafeError()
		}
		_, dacl, ok := strings.Cut(sd.String(), "D:")
		if !ok {
			return imeTree{}, imeUnsafeError()
		}
		dacl, _, _ = strings.Cut(dacl, "S:")
		tree.DACL[key.Path] = "D:" + dacl
	}
	return tree, nil
}

func restoreIMEDACL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return imeUnsafeError()
	}
	flags, _, err := sd.Control()
	if err != nil {
		return err
	}
	info := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if flags&windows.SE_DACL_PROTECTED != 0 {
		info |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	k, err := winreg.OpenKey(winreg.CURRENT_USER, path, windows.WRITE_DAC)
	if err != nil {
		return err
	}
	defer k.Close()
	return windows.SetSecurityInfo(windows.Handle(k), windows.SE_REGISTRY_KEY, info, nil, nil, dacl, nil)
}

// 系统语言命令可能已经创建目标键。增量补齐原值，绝不删除重建已有子树。
func writeIMETree(wb *windowsBackend, tree imeTree) error {
	ops, err := regTreeRestoreOps(tree.Registry)
	if err != nil {
		return err
	}
	if err := wb.ApplyRegOps(ops[1:]); err != nil {
		return err
	}
	current, err := readIMETree(wb, tree.Registry.Path)
	if err != nil {
		return err
	}
	for _, key := range tree.Registry.Keys {
		if current.DACL[key.Path] != tree.DACL[key.Path] {
			if err := restoreIMEDACL(key.Path, tree.DACL[key.Path]); err != nil {
				return err
			}
		}
	}
	return nil
}

func updateIMENumericList(path string, padded bool, from, to []string) error {
	if slices.Equal(from, to) {
		return nil
	}
	existing, err := readSortedNumericRegStrings(winreg.CURRENT_USER, path)
	if err != nil {
		return err
	}
	values := make([]string, len(existing))
	for i, e := range existing {
		values[i] = e.Value
	}
	if slices.Equal(values, to) {
		return nil
	}
	// WinUserLanguageList 可能已同步部分布局。仅在非目标项保持不变时补齐。
	if !slices.Equal(values, from) {
		if !sameIMETags(nonTraditionalLayouts(values), nonTraditionalLayouts(to)) {
			return imeChangedError()
		}
		// 系统同步期间只允许已经存在或经确认需要恢复的繁体布局。
		for _, v := range values {
			if IsTraditionalChineseKLID(v) && !slices.Contains(from, v) && !slices.Contains(to, v) {
				return imeChangedError()
			}
		}
	}
	return writeNumericRegList(winreg.CURRENT_USER, path, existing, to, padded)
}

func applyIMERegistry(scope imeCleanupScope, before, after imeImage, systemListApplied bool) error {
	wb := &windowsBackend{}
	if !slices.Equal(before.Languages, after.Languages) {
		current, ok := readRegMultiOrSingleStrings(winreg.CURRENT_USER, scope.UserProfilePath, "Languages")
		if !ok {
			return imeChangedError()
		}
		if !sameIMETags(current, after.Languages) {
			if systemListApplied || !sameIMETags(current, before.Languages) {
				return imeChangedError()
			}
			if err := writeRegMultiStringsChecked(winreg.CURRENT_USER, scope.UserProfilePath, "Languages", after.Languages); err != nil {
				return err
			}
		}
	}
	for _, v := range []struct {
		name     string
		src, dst *string
	}{
		{"WindowsOverride", before.WindowsOverride, after.WindowsOverride},
		{"InputMethodOverride", before.InputOverride, after.InputOverride},
	} {
		if reflect.DeepEqual(v.src, v.dst) {
			continue
		}
		cur, err := wb.ReadRegValue("HKCU", scope.UserProfilePath, v.name)
		if err != nil {
			return err
		}
		if (v.dst == nil && !cur.ValExisted) || (v.dst != nil && cur.ValExisted && strings.EqualFold(*v.dst, cur.StringValue)) {
			continue
		}
		if systemListApplied && scope.languagePS == nil {
			return imeChangedError()
		}
		if cur.ValExisted != (v.src != nil) || (v.src != nil && *v.src != cur.StringValue) {
			return imeChangedError()
		}
		op := RegOp{Root: "HKCU", Path: scope.UserProfilePath, Name: v.name, Kind: RegDeleteValue}
		if v.dst != nil {
			op.Kind = RegSZ
			op.StringValue = *v.dst
		}
		if err := wb.ApplyRegOps([]RegOp{op}); err != nil {
			return err
		}
	}
	for key, old := range before.Trees {
		if _, ok := after.Trees[key]; ok {
			continue
		}
		cur, err := readIMETree(wb, old.Registry.Path)
		if err != nil {
			return err
		}
		if !cur.Registry.Existed {
			continue
		}
		if !reflect.DeepEqual(cur, old) {
			return imeChangedError()
		}
		if err := deleteKeyRecursive(winreg.CURRENT_USER, old.Registry.Path); err != nil && !errors.Is(err, winreg.ErrNotExist) {
			return err
		}
	}
	for key, tree := range after.Trees {
		if _, ok := before.Trees[key]; ok {
			continue
		}
		if !systemListApplied {
			if exists, err := wb.RegKeyExists("HKCU", tree.Registry.Path); err != nil {
				return err
			} else if exists {
				return imeChangedError()
			}
		}
		if err := writeIMETree(wb, tree); err != nil {
			return err
		}
	}
	tips := maps.Clone(before.Tips)
	maps.Copy(tips, after.Tips)
	for path := range tips {
		old, had := before.Tips[path]
		value, want := after.Tips[path]
		if old == value && had == want {
			continue
		}
		cur, err := wb.ReadRegValue("HKCU", path, "Enable")
		if err != nil {
			return err
		}
		if cur.ValExisted == want && cur.DWORDValue == value {
			continue
		}
		if (cur.ValExisted || !systemListApplied) && (cur.ValExisted != had || cur.DWORDValue != old) {
			return imeChangedError()
		}
		op := RegOp{Root: "HKCU", Path: path, Name: "Enable", Kind: RegDWORD, DWORDValue: value}
		if !want {
			op.Kind = RegDeleteValue
		}
		if err := wb.ApplyRegOps([]RegOp{op}); err != nil {
			return err
		}
	}
	if err := updateIMENumericList(scope.PreloadPath, false, before.Preload, after.Preload); err != nil {
		return err
	}
	return updateIMENumericList(scope.CTFSortLangPath, true, before.SortOrder, after.SortOrder)
}

func writeRegMultiStringsChecked(root winreg.Key, subPath, name string, vals []string) error {
	k, _, err := winreg.CreateKey(root, subPath, winreg.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringsValue(name, vals)
}

func writeNumericRegList(root winreg.Key, subPath string, oldItems []namedRegString, newVals []string, zeroPadded8 bool) error {
	k, _, err := winreg.CreateKey(root, subPath, winreg.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()

	newNames := make(map[string]bool, len(newVals))
	for i, val := range newVals {
		var name string
		if zeroPadded8 {
			name = fmt.Sprintf("%08d", i)
		} else {
			name = strconv.Itoa(i + 1)
		}
		newNames[strings.ToLower(name)] = true
		if err := k.SetStringValue(name, val); err != nil {
			return err
		}
	}
	for _, old := range oldItems {
		if !newNames[strings.ToLower(old.Name)] {
			if err := k.DeleteValue(old.Name); err != nil && !errors.Is(err, winreg.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func loadedTraditionalHKLs() ([]uintptr, error) {
	if err := procGetKeyboardLayoutList.Find(); err != nil {
		return nil, err
	}
	n, _, _ := procGetKeyboardLayoutList.Call(0, 0)
	if n == 0 || n > 256 {
		return nil, imeChangedError()
	}
	all := make([]uintptr, n)
	got, _, _ := procGetKeyboardLayoutList.Call(n, uintptr(unsafe.Pointer(&all[0])))
	if got == 0 || got > n {
		return nil, imeChangedError()
	}
	var trad []uintptr
	for _, h := range all[:got] {
		switch h & 0xffff {
		case 0x0404, 0x0c04, 0x1404:
			trad = append(trad, h)
		}
	}
	return trad, nil
}

func unloadTraditionalHKLsNative(removed map[string]bool) (int, int, error) {
	if err := procUnloadKeyboardLayout.Find(); err != nil {
		return 0, 0, err
	}
	loaded, err := loadedTraditionalHKLs()
	if err != nil {
		return 0, 0, err
	}
	unloaded := 0
	for _, h := range loaded {
		if !removed[fmt.Sprintf("%04x", h&0xffff)] {
			continue
		}
		if ok, _, _ := procUnloadKeyboardLayout.Call(h); ok != 0 {
			unloaded++
		}
	}
	remaining, err := loadedTraditionalHKLs()
	if err != nil {
		return unloaded, 0, err
	}
	count := 0
	for _, h := range remaining {
		if removed[fmt.Sprintf("%04x", h&0xffff)] {
			count++
		}
	}
	return unloaded, count, nil
}
