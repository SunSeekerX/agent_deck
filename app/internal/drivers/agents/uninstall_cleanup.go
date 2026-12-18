package registry

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/kit/winfs"
)

// AgentCleanupResult 汇总可选专属配置/缓存清理的执行结果（全部先快照再移入系统回收站或 WSL XDG Trash，绝不静默永久删除）。
type AgentCleanupResult struct {
	BackupPaths  []string `json:"backupPaths,omitempty"`
	CleanedPaths []string `json:"cleanedPaths,omitempty"`
	SkippedPaths []string `json:"skippedPaths,omitempty"`
	Error        string   `json:"error,omitempty"`
}

const (
	cleanupSizeWalkMaxEntries = 2000
	cleanupDirSnapMaxFiles    = 32
	cleanupDirSnapMaxBytes    = 2 * 1024 * 1024
)

// ScanAgentCleanupTargets 扫描当前 Agent 在目标环境下的可选专属配置/缓存项（单副本默认入口）。
func ScanAgentCleanupTargets(ag DiscoveredAgent, allAgents []DiscoveredAgent) []CleanupTarget {
	return ScanAgentCleanupTargetsWithLocations(ag, allAgents, nil, "")
}

// ScanAgentCleanupTargetsWithLocations 扫描可选专属配置/缓存项，并在存在同 Agent 剩余安装副本或同环境已安装兄弟 Agent 时强制硬锁保护。
// 当 allLocations 中除 removingLocationID 外仍有其他副本时，所有清理目标一律硬锁，防止卸载一个副本误删另一副本的配置或原生程序目录。
func ScanAgentCleanupTargetsWithLocations(
	ag DiscoveredAgent,
	allAgents []DiscoveredAgent,
	allLocations []AgentInstallLocation,
	removingLocationID string,
) []CleanupTarget {
	if ag.Env.Kind == envscan.KindSSH || strings.HasPrefix(ag.Spec.ID, "custom:") {
		return nil
	}
	remainingCopies := remainingSameAgentCopies(allLocations, removingLocationID)
	sameAgentLocker := formatRemainingSameAgentLocker(ag.Spec.Name, remainingCopies)

	us, _ := UninstallSpecForAgent(ag.Spec.ID)
	caseInsensitive := ag.Env.Kind == envscan.KindWindows || (hostIsWindows() && !envscan.IsWSLPath(ag.Env.HomeDir) && ag.Env.Kind != envscan.KindWSL)
	siblings := collectInstalledSiblings(ag, us, allAgents)
	otherInstalled := collectOtherInstalledAgents(ag, allAgents)

	var out []CleanupTarget
	seen := map[string]bool{}
	var addedDirs []CleanupTarget

	applyLocks := func(locked bool, lockedBy string) (bool, string) {
		if sameAgentLocker == "" {
			return locked, lockedBy
		}
		if !locked || strings.TrimSpace(lockedBy) == "" {
			return true, sameAgentLocker
		}
		if !strings.Contains(lockedBy, sameAgentLocker) {
			return true, sameAgentLocker + " / " + lockedBy
		}
		return true, lockedBy
	}

	addTarget := func(t CleanupTarget) {
		clean := filepath.Clean(strings.TrimSpace(t.Path))
		if clean == "" || isProtectedCleanupPath(ag.Env, clean) {
			return
		}
		key := normCleanupKey(clean, caseInsensitive)
		if seen[key] {
			return
		}
		fi, err := os.Lstat(clean)
		if err != nil {
			return
		}
		// 拒绝将符号链接/重解析点作为递归目录清理目标，防止越界删除真实目录
		if fi.Mode()&os.ModeSymlink != 0 {
			return
		}
		if fi.IsDir() {
			t.Kind = "config_dir"
			t.SizeBytes = calcBoundedPathSize(clean, cleanupSizeWalkMaxEntries)
		} else {
			if t.Kind == "" {
				t.Kind = "config_file"
			}
			t.SizeBytes = fi.Size()
		}
		t.Path = clean
		t.Exists = true
		t.Selected = false
		if t.ID == "" {
			t.ID = key
		}
		seen[key] = true
		out = append(out, t)
		if t.Kind == "config_dir" {
			addedDirs = append(addedDirs, t)
		}
	}

	// 1. 驱动显式声明的专属配置/数据目录
	for _, tagged := range us.ExclusiveConfigDirs {
		resolved, label := resolveTaggedCleanupDir(ag.Env, tagged)
		if resolved == "" || isProtectedCleanupPath(ag.Env, resolved) {
			continue
		}
		locked, lockedBy := checkSiblingLockForPath(ag, us, resolved, true, false, siblings, otherInstalled, allAgents == nil, caseInsensitive)
		locked, lockedBy = applyLocks(locked, lockedBy)
		addTarget(CleanupTarget{
			Label:               label,
			Path:                resolved,
			Kind:                "config_dir",
			SharedWithSibling:   locked,
			LockedBySiblingName: lockedBy,
		})
	}

	// 2. 已发现的配置文件（若已在某个已添加目录内部且锁状态一致，则不重复平铺展示）
	for _, f := range ag.Files {
		if !f.Exists || strings.TrimSpace(f.AbsPath) == "" || f.Spec.PreserveOnUninstall {
			continue
		}
		clean := filepath.Clean(f.AbsPath)
		if isProtectedCleanupPath(ag.Env, clean) {
			continue
		}
		locked, lockedBy := checkSiblingLockForPath(ag, us, clean, false, f.Spec.SharedWithSibling, siblings, otherInstalled, allAgents == nil, caseInsensitive)
		locked, lockedBy = applyLocks(locked, lockedBy)
		if coveredByCleanupDir(clean, locked, addedDirs, caseInsensitive) {
			continue
		}
		label := strings.TrimSpace(f.Spec.Label)
		if label == "" {
			label = filepath.Base(clean)
		}
		addTarget(CleanupTarget{
			Label:               label,
			Path:                clean,
			Kind:                "config_file",
			SharedWithSibling:   locked,
			LockedBySiblingName: lockedBy,
		})
	}

	// 3. OAuth 凭据槽位文件（若独立于专属目录之外，如 ~/.claude.json、~/.gemini/oauth_creds.json）
	if oauthDrv, ok := contract.DefaultRegistry.LookupOAuthAccount(ag.Spec.ID); ok {
		for _, slot := range oauthDrv.ProfileOAuthSlots() {
			p := resolveOAuthSlotPath(ag.Env, slot)
			if p == "" || isProtectedCleanupPath(ag.Env, p) {
				continue
			}
			locked, lockedBy := checkSiblingLockForPath(ag, us, p, false, false, siblings, otherInstalled, allAgents == nil, caseInsensitive)
			locked, lockedBy = applyLocks(locked, lockedBy)
			if coveredByCleanupDir(p, locked, addedDirs, caseInsensitive) {
				continue
			}
			label := strings.TrimSpace(slot.Label)
			if label == "" {
				label = filepath.Base(p)
			}
			addTarget(CleanupTarget{
				Label:               label,
				Path:                p,
				Kind:                "oauth_file",
				SharedWithSibling:   locked,
				LockedBySiblingName: lockedBy,
			})
		}
	}

	// 稳定排序：未锁定项优先、目录优先、再按路径排序
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SharedWithSibling != out[j].SharedWithSibling {
			return !out[i].SharedWithSibling
		}
		if (out[i].Kind == "config_dir") != (out[j].Kind == "config_dir") {
			return out[i].Kind == "config_dir"
		}
		return strings.ToLower(out[i].Path) < strings.ToLower(out[j].Path)
	})

	return out
}

func remainingSameAgentCopies(allLocations []AgentInstallLocation, removingLocationID string) []AgentInstallLocation {
	if len(allLocations) == 0 {
		return nil
	}
	if strings.TrimSpace(removingLocationID) == "" {
		return allLocations
	}
	var rem []AgentInstallLocation
	for _, loc := range allLocations {
		if loc.ID != removingLocationID {
			rem = append(rem, loc)
		}
	}
	return rem
}

func formatRemainingSameAgentLocker(agentName string, remaining []AgentInstallLocation) string {
	if len(remaining) == 0 {
		return ""
	}
	var labels []string
	seen := map[string]bool{}
	for _, loc := range remaining {
		lbl := strings.TrimSpace(loc.SourceLabel)
		if lbl == "" {
			lbl = loc.Channel
		}
		if lbl == "" || seen[lbl] {
			continue
		}
		seen[lbl] = true
		labels = append(labels, lbl)
		if len(labels) >= 2 {
			break
		}
	}
	if len(labels) == 0 {
		return agentName
	}
	return fmt.Sprintf("%s (%s)", agentName, strings.Join(labels, " / "))
}

// ExecuteAgentCleanupTargets 对用户显式勾选的专属配置/缓存项执行「二次核验 -> 强制快照备份 -> 回收站 / WSL Trash 安全移出」。
func ExecuteAgentCleanupTargets(
	ag DiscoveredAgent,
	allAgents []DiscoveredAgent,
	selectedPaths []string,
	snapDir string,
	maxSnaps int,
	useRecycleBin bool,
) AgentCleanupResult {
	return ExecuteAgentCleanupTargetsWithLocations(ag, allAgents, nil, "", selectedPaths, snapDir, maxSnaps, useRecycleBin)
}

// ExecuteAgentCleanupTargetsWithLocations 在执行清理前同时校验同 Agent 剩余副本与兄弟共享锁，
// Windows 本地卷移入系统回收站，WSL/Unix 路径完整原子移入 ~/.local/share/Trash（含 .trashinfo，零永久删除）。
func ExecuteAgentCleanupTargetsWithLocations(
	ag DiscoveredAgent,
	allAgents []DiscoveredAgent,
	remainingLocations []AgentInstallLocation,
	removingLocationID string,
	selectedPaths []string,
	snapDir string,
	maxSnaps int,
	useRecycleBin bool,
) AgentCleanupResult {
	res := AgentCleanupResult{}
	if len(selectedPaths) == 0 {
		return res
	}
	if maxSnaps <= 0 {
		maxSnaps = 30
	}

	// 二次重扫核验权限、兄弟锁与同 Agent 剩余副本锁，绝不信任调用方传入的任意路径
	caseInsensitive := ag.Env.Kind == envscan.KindWindows || (hostIsWindows() && !envscan.IsWSLPath(ag.Env.HomeDir) && ag.Env.Kind != envscan.KindWSL)
	allowed := map[string]CleanupTarget{}
	for _, t := range ScanAgentCleanupTargetsWithLocations(ag, allAgents, remainingLocations, removingLocationID) {
		allowed[normCleanupKey(t.Path, caseInsensitive)] = t
	}

	var errs []string
	processed := map[string]bool{}
	for _, rawPath := range selectedPaths {
		clean := filepath.Clean(strings.TrimSpace(rawPath))
		if clean == "" {
			continue
		}
		key := normCleanupKey(clean, caseInsensitive)
		if processed[key] {
			continue
		}
		processed[key] = true

		target, ok := allowed[key]
		if !ok || target.SharedWithSibling || isProtectedCleanupPath(ag.Env, clean) {
			res.SkippedPaths = append(res.SkippedPaths, clean)
			continue
		}

		fi, err := os.Lstat(target.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			res.SkippedPaths = append(res.SkippedPaths, target.Path)
			errs = append(errs, fmt.Sprintf("%s: %v", target.Path, err))
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			res.SkippedPaths = append(res.SkippedPaths, target.Path)
			errs = append(errs, fmt.Sprintf("%s: refusing to delete symlink", target.Path))
			continue
		}
		isWSLTarget := ag.Env.Kind == envscan.KindWSL || envscan.IsWSLPath(target.Path)
		if hostIsWindows() && !isWSLTarget {
			if rep, rerr := winfs.IsReparsePoint(target.Path); rerr == nil && rep {
				res.SkippedPaths = append(res.SkippedPaths, target.Path)
				errs = append(errs, fmt.Sprintf("%s: refusing to delete reparse point", target.Path))
				continue
			}
		}

		// 1. 删除前强制快照备份（任一配置快照失败则中止移除该项，保障可恢复性）
		if fi.IsDir() {
			snaps, snapErr := snapshotConfigFilesInDir(ag, target.Path, snapDir, maxSnaps, caseInsensitive)
			if snapErr != nil {
				res.SkippedPaths = append(res.SkippedPaths, target.Path)
				errs = append(errs, fmt.Sprintf("%s: snapshot aborted deletion: %v", target.Path, snapErr))
				continue
			}
			res.BackupPaths = append(res.BackupPaths, snaps...)
		} else {
			meta, snapErr := appcfg.CreateSnapshot(snapDir, ag.Spec.ID, target.Path, maxSnaps)
			if snapErr != nil {
				res.SkippedPaths = append(res.SkippedPaths, target.Path)
				errs = append(errs, fmt.Sprintf("%s: snapshot aborted deletion: %v", target.Path, snapErr))
				continue
			}
			if meta.SnapPath != "" {
				res.BackupPaths = append(res.BackupPaths, meta.SnapPath)
			}
		}

		// 2. 安全可恢复移出：
		// - Windows 本地固定卷：经 COM IFileOperation + FOFX_RECYCLEONDELETE 移入系统回收站；
		// - WSL / Unix 路径：原子移入 ~/.local/share/Trash/files（含标准 .trashinfo），完整保留全部子目录、会话历史、Skills 与数据库，绝不降级为永久 os.RemoveAll！
		var delErr error
		if useRecycleBin {
			if isWSLTarget || !hostIsWindows() {
				trashDest, terr := moveToXDGTrash(ag.Env, ag.Spec.ID, target.Path)
				if terr != nil {
					delErr = fmt.Errorf("move to recoverable Trash failed (refusing permanent delete): %w", terr)
				} else if trashDest != "" {
					res.BackupPaths = append(res.BackupPaths, trashDest)
				}
			} else {
				delErr = winfs.MoveToRecycleBin(target.Path)
			}
		} else {
			delErr = os.RemoveAll(target.Path)
		}
		if delErr != nil {
			res.SkippedPaths = append(res.SkippedPaths, target.Path)
			errs = append(errs, fmt.Sprintf("%s: %v", target.Path, delErr))
			continue
		}
		res.CleanedPaths = append(res.CleanedPaths, target.Path)
	}

	if len(errs) > 0 {
		res.Error = strings.Join(errs, "; ")
	}
	return res
}

// resolveXDGTrashRoot 按 FreeDesktop Trash 规范解析目标环境的回收站根目录：
// 1) 优先采用 env.XDGDataDir（$XDG_DATA_HOME）；
// 2) WSL 环境下若 env.XDGDataDir 未显式覆盖且存在自定义绝对 $XDG_DATA_HOME，将其映射到同一 WSL 发行版路径；
// 3) 非 Windows 宿主检查当前进程 $XDG_DATA_HOME（按规范忽略相对路径）；
// 4) 否则回落至默认 ~/.local/share/Trash。
func resolveXDGTrashRoot(env envscan.Environment) string {
	defaultData := env.JoinHome(".local", "share")
	if custom := strings.TrimSpace(env.XDGDataDir); custom != "" && filepath.IsAbs(custom) {
		if defaultData == "" || !strings.EqualFold(filepath.Clean(custom), filepath.Clean(defaultData)) {
			return filepath.Join(filepath.Clean(custom), "Trash")
		}
	}
	if env.Kind == envscan.KindWSL && strings.TrimSpace(env.Distro) != "" && envscan.IsWSLPath(env.HomeDir) {
		if lookup := buildWSLEnvLookup(env); lookup != nil {
			if rawXDG := strings.TrimSpace(lookup("XDG_DATA_HOME")); strings.HasPrefix(rawXDG, "/") {
				rel := strings.TrimLeft(rawXDG, "/")
				if rel != "" && !strings.Contains(rel, "..") {
					uncPrefix := `\\wsl.localhost\` + strings.TrimSpace(env.Distro)
					if strings.HasPrefix(strings.ToLower(env.HomeDir), `\\wsl$\`) {
						uncPrefix = `\\wsl$\` + strings.TrimSpace(env.Distro)
					}
					return filepath.Join(uncPrefix, filepath.FromSlash(rel), "Trash")
				}
			}
		}
	}
	if !hostIsWindows() && env.Kind != envscan.KindWSL {
		if rawXDG := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); rawXDG != "" && filepath.IsAbs(rawXDG) {
			return filepath.Join(filepath.Clean(rawXDG), "Trash")
		}
	}
	if base := env.JoinXDGData("Trash"); base != "" {
		return base
	}
	return env.JoinHome(".local", "share", "Trash")
}

// moveToXDGTrash 将 WSL 或 Unix 文件/目录按 FreeDesktop Trash 规范完整原子移入 $XDG_DATA_HOME/Trash（默认 ~/.local/share/Trash），
// 保留全部子目录、会话历史、Skills、数据库与权限；失败时直接报错，绝不静默永久删除。
func moveToXDGTrash(env envscan.Environment, agentID, targetPath string) (string, error) {
	trashRoot := resolveXDGTrashRoot(env)
	if strings.TrimSpace(trashRoot) == "" {
		return "", errors.New("cannot resolve XDG Trash directory")
	}
	trashFilesDir := filepath.Join(trashRoot, "files")
	trashInfoDir := filepath.Join(trashRoot, "info")
	if err := os.MkdirAll(trashFilesDir, 0o700); err != nil {
		return "", fmt.Errorf("create Trash/files dir: %w", err)
	}
	if err := os.MkdirAll(trashInfoDir, 0o700); err != nil {
		return "", fmt.Errorf("create Trash/info dir: %w", err)
	}

	safeAgent := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, strings.TrimSpace(agentID))
	if safeAgent == "" {
		safeAgent = "agent"
	}
	baseName := filepath.Base(filepath.Clean(targetPath))
	ts := time.Now().UTC().Format("20060102_150405")

	var destPath, infoPath string
	for seq := 0; seq < 100; seq++ {
		name := fmt.Sprintf("agentdeck_%s_%s_%s", safeAgent, ts, baseName)
		if seq > 0 {
			name = fmt.Sprintf("agentdeck_%s_%s_%d_%s", safeAgent, ts, seq, baseName)
		}
		candDest := filepath.Join(trashFilesDir, name)
		candInfo := filepath.Join(trashInfoDir, name+".trashinfo")
		if _, err := os.Lstat(candDest); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if _, err := os.Lstat(candInfo); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		destPath = candDest
		infoPath = candInfo
		break
	}
	if destPath == "" || infoPath == "" {
		return "", errors.New("could not allocate unique Trash entry name")
	}

	origUnixPath := targetPath
	if _, uPath, ok := envscan.ToWSLUnixPath(targetPath); ok {
		origUnixPath = uPath
	} else {
		origUnixPath = filepath.ToSlash(targetPath)
	}
	escapedOrig := encodeTrashInfoPath(origUnixPath)
	infoBody := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", escapedOrig, time.Now().Format("2006-01-02T15:04:05"))
	f, err := os.OpenFile(infoPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("write .trashinfo: %w", err)
	}
	if _, werr := f.WriteString(infoBody); werr != nil {
		_ = f.Close()
		_ = os.Remove(infoPath)
		return "", fmt.Errorf("write .trashinfo body: %w", werr)
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(infoPath)
		return "", cerr
	}

	if err := os.Rename(targetPath, destPath); err != nil {
		_ = os.Remove(infoPath)
		return "", fmt.Errorf("atomic rename to Trash failed: %w", err)
	}
	return destPath, nil
}

func encodeTrashInfoPath(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}

func snapshotConfigFilesInDir(ag DiscoveredAgent, dirPath, snapDir string, maxSnaps int, caseInsensitive bool) ([]string, error) {
	candidates := map[string]string{}
	addFile := func(p string) {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" || !pathStartsWithDir(clean, dirPath, caseInsensitive) {
			return
		}
		fi, err := os.Lstat(clean)
		if err != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || fi.Size() > cleanupDirSnapMaxBytes {
			return
		}
		candidates[normCleanupKey(clean, caseInsensitive)] = clean
	}

	// 优先备份该 Agent 已知配置文件与 OAuth 槽位
	for _, f := range ag.Files {
		if f.Exists {
			addFile(f.AbsPath)
		}
	}
	if oauthDrv, ok := contract.DefaultRegistry.LookupOAuthAccount(ag.Spec.ID); ok {
		for _, slot := range oauthDrv.ProfileOAuthSlots() {
			addFile(resolveOAuthSlotPath(ag.Env, slot))
		}
	}

	// 再补充目录顶层中小型文本配置（完整目录本身将整体原子移入回收站或 WSL Trash）
	entries, err := os.ReadDir(dirPath)
	if err == nil {
		for _, ent := range entries {
			if len(candidates) >= cleanupDirSnapMaxFiles {
				break
			}
			if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			switch ext {
			case ".json", ".jsonc", ".toml", ".yaml", ".yml", ".env", ".md", ".ini", ".conf", ".cfg":
				addFile(filepath.Join(dirPath, ent.Name()))
			}
		}
	}

	ordered := make([]string, 0, len(candidates))
	for _, p := range candidates {
		ordered = append(ordered, p)
	}
	sort.Strings(ordered)

	var backups []string
	for _, p := range ordered {
		meta, snapErr := appcfg.CreateSnapshot(snapDir, ag.Spec.ID, p, maxSnaps)
		if snapErr != nil {
			return backups, snapErr
		}
		if meta.SnapPath != "" {
			backups = append(backups, meta.SnapPath)
		}
	}
	return backups, nil
}

func collectInstalledSiblings(ag DiscoveredAgent, us contract.UninstallSpec, allAgents []DiscoveredAgent) []DiscoveredAgent {
	siblingSet := map[string]bool{}
	for _, id := range us.SiblingAgentIDs {
		siblingSet[strings.ToLower(strings.TrimSpace(id))] = true
	}
	var out []DiscoveredAgent
	for _, other := range allAgents {
		if other.Env.ID != ag.Env.ID || !other.Installed || strings.EqualFold(other.Spec.ID, ag.Spec.ID) {
			continue
		}
		otherID := strings.ToLower(strings.TrimSpace(other.Spec.ID))
		if siblingSet[otherID] {
			out = append(out, other)
			continue
		}
		// 双向对称核验：若对方声明了自己是兄弟也同样纳入
		if ous, ok := UninstallSpecForAgent(other.Spec.ID); ok {
			for _, sid := range ous.SiblingAgentIDs {
				if strings.EqualFold(strings.TrimSpace(sid), ag.Spec.ID) {
					out = append(out, other)
					break
				}
			}
		}
	}
	return out
}

func collectOtherInstalledAgents(ag DiscoveredAgent, allAgents []DiscoveredAgent) []DiscoveredAgent {
	var out []DiscoveredAgent
	for _, other := range allAgents {
		if other.Env.ID != ag.Env.ID || !other.Installed || strings.EqualFold(other.Spec.ID, ag.Spec.ID) {
			continue
		}
		out = append(out, other)
	}
	return out
}

func checkSiblingLockForPath(
	ag DiscoveredAgent,
	us contract.UninstallSpec,
	candidatePath string,
	isDir bool,
	declaredShared bool,
	siblings []DiscoveredAgent,
	otherInstalled []DiscoveredAgent,
	noInventory bool,
	caseInsensitive bool,
) (bool, string) {
	// 若调用方未提供环境内其他 Agent 清单（allAgents == nil），对声明共享项采取保守硬锁
	if noInventory {
		if declaredShared {
			return true, strings.Join(us.SiblingAgentIDs, " / ")
		}
		if isDir && len(us.SiblingAgentIDs) > 0 {
			for _, f := range ag.Files {
				if f.Spec.SharedWithSibling && pathStartsWithDir(f.AbsPath, candidatePath, caseInsensitive) {
					return true, strings.Join(us.SiblingAgentIDs, " / ")
				}
			}
		}
		return false, ""
	}

	var lockerNames []string
	seenLocker := map[string]bool{}
	addLocker := func(name string) {
		n := strings.TrimSpace(name)
		if n == "" || seenLocker[n] {
			return
		}
		seenLocker[n] = true
		lockerNames = append(lockerNames, n)
	}

	// 1. 任意同环境已安装兄弟 Agent：检查其配置路径、专属目录、OAuth 槽位与 SharedWithSibling 标记
	for _, sib := range siblings {
		if declaredShared {
			addLocker(sib.Spec.Name)
			continue
		}
		if agentTouchesPath(sib, candidatePath, isDir, caseInsensitive) {
			addLocker(sib.Spec.Name)
			continue
		}
		if isDir {
			for _, f := range ag.Files {
				if f.Spec.SharedWithSibling && pathStartsWithDir(f.AbsPath, candidatePath, caseInsensitive) {
					addLocker(sib.Spec.Name)
					break
				}
			}
		}
	}

	// 2. 广义兜底：即使未列入 SiblingAgentIDs，只要同环境存在任意已安装 Agent 实际引用该路径或其子文件，同样锁定防误删
	for _, other := range otherInstalled {
		if seenLocker[other.Spec.Name] {
			continue
		}
		if agentTouchesPath(other, candidatePath, isDir, caseInsensitive) {
			addLocker(other.Spec.Name)
		}
	}

	if len(lockerNames) == 0 {
		return false, ""
	}
	sort.Strings(lockerNames)
	return true, strings.Join(lockerNames, " / ")
}

func agentTouchesPath(other DiscoveredAgent, candidatePath string, candidateIsDir, caseInsensitive bool) bool {
	overlaps := func(p string) bool {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" {
			return false
		}
		if normCleanupKey(clean, caseInsensitive) == normCleanupKey(candidatePath, caseInsensitive) {
			return true
		}
		if candidateIsDir && pathStartsWithDir(clean, candidatePath, caseInsensitive) {
			return true
		}
		return false
	}

	for _, f := range other.Files {
		if overlaps(f.AbsPath) {
			return true
		}
	}
	for _, cf := range other.Spec.ConfigFiles {
		if p := resolveConfigFileSpecPath(other.Env, cf); p != "" && overlaps(p) {
			return true
		}
	}
	if ous, ok := UninstallSpecForAgent(other.Spec.ID); ok {
		for _, tagged := range ous.ExclusiveConfigDirs {
			if p, _ := resolveTaggedCleanupDir(other.Env, tagged); p != "" {
				if overlaps(p) || pathStartsWithDir(candidatePath, p, caseInsensitive) {
					return true
				}
			}
		}
	}
	if oauthDrv, ok := contract.DefaultRegistry.LookupOAuthAccount(other.Spec.ID); ok {
		for _, slot := range oauthDrv.ProfileOAuthSlots() {
			if p := resolveOAuthSlotPath(other.Env, slot); p != "" && overlaps(p) {
				return true
			}
		}
		for _, rel := range oauthDrv.OAuthCredentialFiles() {
			for _, p := range resolveOAuthRelCandidates(other.Env, rel) {
				if overlaps(p) {
					return true
				}
			}
		}
	}
	return false
}

func resolveConfigFileSpecPath(env envscan.Environment, cf ConfigFileSpec) string {
	return joinSpecPath(env, cf.BaseDir, cf.RelPath)
}

func resolveOAuthSlotPath(env envscan.Environment, slot contract.OAuthProfileSlot) string {
	rel := strings.TrimSpace(slot.Path)
	if rel == "" {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch strings.ToLower(strings.TrimSpace(slot.BaseDir)) {
	case "xdg_data":
		return env.JoinXDGData(parts...)
	case "xdg_config":
		return env.JoinXDGConfig(parts...)
	case "appdata":
		return env.JoinAppData(parts...)
	case "local_appdata":
		return env.JoinLocalAppData(parts...)
	case "localappdata":
		return joinLocalAppData(env, parts...)
	default:
		return env.JoinHome(parts...)
	}
}

func resolveOAuthRelCandidates(env envscan.Environment, rel string) []string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return nil
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	var out []string
	add := func(p string) {
		if strings.TrimSpace(p) != "" {
			out = append(out, filepath.Clean(p))
		}
	}
	add(env.JoinHome(parts...))
	add(env.JoinXDGData(parts...))
	add(env.JoinXDGConfig(parts...))
	add(env.JoinAppData(parts...))
	return out
}

func resolveTaggedCleanupDir(env envscan.Environment, tagged string) (absPath string, displayLabel string) {
	scope, rel, ok := strings.Cut(strings.TrimSpace(tagged), ":")
	if !ok {
		return "", ""
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	rel = strings.Trim(strings.TrimSpace(rel), `/\`)
	if rel == "" || strings.Contains(rel, "..") {
		return "", ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	switch scope {
	case "home":
		return env.JoinHome(parts...), "~/" + rel
	case "appdata":
		p := env.JoinAppData(parts...)
		if env.Kind == envscan.KindWindows {
			return p, `%APPDATA%\` + filepath.FromSlash(rel)
		}
		return p, "~/.config/" + rel
	case "local_appdata":
		p := env.JoinLocalAppData(parts...)
		if p == "" {
			return "", ""
		}
		if env.Kind == envscan.KindWindows {
			return p, `%LOCALAPPDATA%\` + filepath.FromSlash(rel)
		}
		return p, "~/.local/share/" + rel
	case "localappdata":
		p := joinLocalAppData(env, parts...)
		if p == "" {
			return "", ""
		}
		return p, `%LOCALAPPDATA%\` + filepath.FromSlash(rel)
	case "xdg_config":
		return env.JoinXDGConfig(parts...), "~/.config/" + rel
	case "xdg_data":
		return env.JoinXDGData(parts...), "~/.local/share/" + rel
	default:
		return "", ""
	}
}

func joinLocalAppData(env envscan.Environment, elem ...string) string {
	base := strings.TrimSpace(env.LocalAppDataDir)
	if base == "" && env.Kind == envscan.KindWindows && strings.TrimSpace(env.HomeDir) != "" {
		base = filepath.Join(env.HomeDir, "AppData", "Local")
	}
	if base == "" {
		return ""
	}
	parts := append([]string{base}, elem...)
	return filepath.Join(parts...)
}

func coveredByCleanupDir(filePath string, locked bool, dirs []CleanupTarget, caseInsensitive bool) bool {
	for _, d := range dirs {
		if pathStartsWithDir(filePath, d.Path, caseInsensitive) {
			if d.SharedWithSibling == locked || !d.SharedWithSibling {
				return true
			}
		}
	}
	return false
}

// isProtectedCleanupPath 严格拦截一切系统根目录、用户主目录、共享父目录及包含用户主目录的祖先路径，杜绝误删。
func isProtectedCleanupPath(env envscan.Environment, candidate string) bool {
	clean := filepath.Clean(strings.TrimSpace(candidate))
	if clean == "" || clean == "." || clean == "/" || clean == `\` {
		return true
	}
	normSlash := strings.ToLower(strings.ReplaceAll(clean, `\`, "/"))
	trimmed := strings.TrimRight(normSlash, "/")
	if trimmed == "" {
		return true
	}
	// Windows 盘符根目录（如 C: 或 C:/）
	if len(trimmed) == 2 && trimmed[1] == ':' {
		return true
	}
	// UNC 根路径（如 //wsl.localhost/ubuntu）
	if strings.HasPrefix(trimmed, "//") {
		segs := strings.Split(strings.TrimPrefix(trimmed, "//"), "/")
		if len(segs) <= 2 {
			return true
		}
		if len(segs) >= 3 {
			unixTail := "/" + strings.Join(segs[2:], "/")
			if isProtectedUnixSystemPath(unixTail) {
				return true
			}
		}
	}
	if isProtectedUnixSystemPath(trimmed) {
		return true
	}
	// Windows 系统根路径（禁止删除其自身、祖先，以及 System/Program 目录下的任何子路径）
	for _, winSysDir := range []string{
		"c:/windows",
		"c:/program files",
		"c:/program files (x86)",
		"c:/programdata",
	} {
		if trimmed == winSysDir || strings.HasPrefix(trimmed, winSysDir+"/") || strings.HasPrefix(winSysDir, trimmed+"/") {
			return true
		}
	}
	if trimmed == "c:/users" {
		return true
	}

	caseInsensitive := env.Kind == envscan.KindWindows || (hostIsWindows() && !envscan.IsWSLPath(clean) && env.Kind != envscan.KindWSL)
	envRoots := []string{
		env.HomeDir,
		env.AppDataDir,
		env.LocalAppDataDir,
		env.XDGConfigDir,
		env.XDGDataDir,
		env.JoinHome(".config"),
		env.JoinHome(".local"),
		env.JoinHome(".local", "share"),
		env.JoinHome(".local", "share", "Trash"),
		env.JoinXDGData("Trash"),
		env.JoinHome(".local", "bin"),
		env.JoinHome(".aws"),
		env.JoinHome(".aws", "sso"),
		env.JoinHome(".aws", "sso", "cache"),
		env.JoinHome(".gemini"),
		env.JoinHome("AppData"),
		env.JoinHome("AppData", "Roaming"),
		env.JoinHome("AppData", "Local"),
		env.JoinAppData("Code", "User", "settings.json"),
		env.JoinAppData("Code - Insiders", "User", "settings.json"),
		env.JoinHome("Documents"),
		env.JoinHome("Desktop"),
		env.JoinHome("Downloads"),
	}
	for _, root := range envRoots {
		r := filepath.Clean(strings.TrimSpace(root))
		if r == "" || r == "." {
			continue
		}
		if normCleanupKey(clean, caseInsensitive) == normCleanupKey(r, caseInsensitive) {
			return true
		}
		if pathStartsWithDir(r, clean, caseInsensitive) {
			return true
		}
	}
	return false
}

func isProtectedUnixSystemPath(unixLower string) bool {
	switch unixLower {
	case "/", "/home", "/root", "/etc", "/usr", "/usr/local", "/var", "/opt", "/bin", "/sbin", "/lib", "/lib64", "/tmp", "/dev", "/proc", "/sys":
		return true
	}
	return false
}

func normCleanupKey(p string, caseInsensitive bool) string {
	c := filepath.Clean(strings.TrimSpace(p))
	if caseInsensitive {
		return strings.ToLower(c)
	}
	return c
}

func calcBoundedPathSize(root string, maxEntries int) int64 {
	var total int64
	seen := 0
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		seen++
		if seen > maxEntries {
			return filepath.SkipAll
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
