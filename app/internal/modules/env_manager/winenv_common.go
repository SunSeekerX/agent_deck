package envmgr

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// EnvSnapshotKind 标识写入全局变更审计与回滚引擎的 Windows 环境变量快照类型
const EnvSnapshotKind = "win_env_snapshot"

// EnvSnapshotPayload 记录一次 Windows 环境变量/PATH 变更前的精确状态，供一键回退
type EnvSnapshotPayload struct {
	Timestamp time.Time             `json:"timestamp"`
	Summary   string                `json:"summary"`
	Scope     string                `json:"scope"` // user | machine | mixed
	Entries   []EnvSnapshotVarState `json:"entries"`
}

// EnvSnapshotVarState 记录单个注册表键值的变更前原值与存在性
type EnvSnapshotVarState struct {
	Scope   EnvVarScope `json:"scope"`
	Name    string      `json:"name"`
	Existed bool        `json:"existed"`
	Value   string      `json:"value"`
	RegType string      `json:"regType"` // REG_SZ | REG_EXPAND_SZ
}

// PathCleanupPlan 描述对某作用域 PATH 去重和清理失效目录的预览计划
type PathCleanupPlan struct {
	Scope          EnvVarScope `json:"scope"`
	BeforeEntries  []string    `json:"beforeEntries"`
	AfterEntries   []string    `json:"afterEntries"`
	RemovedInvalid []string    `json:"removedInvalid"`
	RemovedDups    []string    `json:"removedDups"`
}

var winEnvPlaceholderRe = regexp.MustCompile(`%([^%]+)%`)

// ExpandWindowsEnvString 使用完整环境字典（大小写不敏感）展开 %VAR% 占位符，最多递归 3 层避免环引用
func ExpandWindowsEnvString(raw string, envMap map[string]string) string {
	if !strings.Contains(raw, "%") || len(envMap) == 0 {
		return raw
	}
	lowerMap := make(map[string]string, len(envMap))
	for k, v := range envMap {
		lowerMap[strings.ToLower(strings.TrimSpace(k))] = v
	}
	cur := raw
	for round := 0; round < 3; round++ {
		changed := false
		next := winEnvPlaceholderRe.ReplaceAllStringFunc(cur, func(m string) string {
			key := strings.ToLower(strings.TrimSpace(m[1 : len(m)-1]))
			if val, ok := lowerMap[key]; ok {
				changed = true
				return val
			}
			return m
		})
		cur = next
		if !changed || !strings.Contains(cur, "%") {
			break
		}
	}
	return cur
}

// IsSensitiveEnvName 判断环境变量名是否属于密钥/令牌类敏感配置，供界面默认脱敏展示
func IsSensitiveEnvName(name string) bool {
	u := strings.ToUpper(strings.TrimSpace(name))
	if u == "" {
		return false
	}
	if u == "SSH_AUTH_SOCK" || u == "PATHEXT" || u == "PROCESSOR_IDENTIFIER" {
		return false
	}
	for _, kw := range []string{"API_KEY", "SECRET", "TOKEN", "PASSWORD", "PASSWD", "CREDENTIAL", "PRIVATE_KEY", "COOKIE", "ACCESS_KEY"} {
		if strings.Contains(u, kw) {
			return true
		}
	}
	return strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_AUTH") || strings.HasSuffix(u, "_PWD")
}

// MaskEnvValue 对敏感环境变量值做安全掩码显示
func MaskEnvValue(val string) string {
	s := strings.TrimSpace(val)
	if len(s) <= 6 {
		return "••••••"
	}
	return s[:3] + "••••••••" + s[len(s)-3:]
}

// IsPathLikeValue 判断单个环境变量值是否形似磁盘路径（用于决定是否展示路径状态与打开目录按钮）
func IsPathLikeValue(expanded string) bool {
	s := strings.TrimSpace(expanded)
	if s == "" || strings.Contains(s, ";") || strings.HasPrefix(strings.ToLower(s), "http://") || strings.HasPrefix(strings.ToLower(s), "https://") {
		return false
	}
	// Windows 盘符路径（C:\... 或 D:/...）或 UNC / POSIX 绝对路径
	if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	if strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, "/") {
		return true
	}
	return false
}

// SplitRawPathEntries 将分号分隔的 Windows PATH 原文切分为去空后的条目切片
func SplitRawPathEntries(raw string) []string {
	var out []string
	for _, seg := range strings.Split(raw, ";") {
		s := strings.TrimSpace(seg)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// NormalizePathKey 规范化 Windows 路径用于去重和比对（不区分大小写、统一分隔符、去除尾部斜杠）
func NormalizePathKey(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "/", `\`)
	// 保留盘符根目录如 C:\
	if len(s) == 3 && s[1] == ':' && s[2] == '\\' {
		return strings.ToLower(s)
	}
	s = strings.TrimRight(s, `\`)
	if len(s) == 2 && s[1] == ':' {
		s += `\`
	}
	return strings.ToLower(s)
}

// DetectPathRuntimeHint 根据路径特征自动识别其所属的开发环境/工具链，提升 PATH 列表可读性
func DetectPathRuntimeHint(expanded string) string {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(expanded), "/", `\`))
	if low == "" {
		return ""
	}
	switch {
	case strings.Contains(low, `\nvm`) || strings.Contains(low, `nvm4w`):
		return "Node.js (nvm)"
	case strings.Contains(low, `\nodejs`) || strings.Contains(low, `\fnm`) || strings.Contains(low, `\volta`):
		return "Node.js"
	case strings.Contains(low, `\node_package\npm`) || strings.HasSuffix(low, `\npm`) || strings.Contains(low, `\pnpm`):
		return "npm / pnpm"
	case strings.Contains(low, `\.bun\bin`):
		return "Bun"
	case strings.Contains(low, `\.deno\bin`):
		return "Deno"
	case strings.Contains(low, `\python\python`):
		// 尝试提取 Python312 -> Python 3.12
		if idx := strings.Index(low, `\python\python`); idx >= 0 {
			rest := low[idx+len(`\python\python`):]
			digits := ""
			for _, ch := range rest {
				if ch >= '0' && ch <= '9' {
					digits += string(ch)
				} else {
					break
				}
			}
			if len(digits) >= 2 {
				return fmt.Sprintf("Python %s.%s", digits[:1], digits[1:])
			}
		}
		return "Python"
	case strings.Contains(low, `\python\launcher`):
		return "Python Launcher"
	case strings.Contains(low, `\uv\`) || strings.Contains(low, `\.pyenv`) || strings.Contains(low, `conda`):
		return "Python"
	case strings.Contains(low, `\java\`) || strings.Contains(low, `\.jdks\`) || strings.Contains(low, `adoptium`) || strings.Contains(low, `\jdk`):
		return "Java (JDK)"
	case strings.Contains(low, `\go\bin`) || strings.Contains(low, `\sdk\go`) || strings.Contains(low, `\runtimes\go\`):
		return "Go"
	case strings.Contains(low, `\.cargo\bin`) || strings.Contains(low, `\.rustup`):
		return "Rust / Cargo"
	case strings.Contains(low, `xampp`) || strings.Contains(low, `\php`):
		return "PHP"
	case strings.Contains(low, `composer`):
		return "Composer"
	case strings.Contains(low, `\dotnet`):
		return ".NET SDK"
	case strings.Contains(low, `\swift\`):
		return "Swift"
	case strings.Contains(low, `mingw`) || strings.Contains(low, `winlibs`) || strings.Contains(low, `msys`):
		return "MinGW / GCC"
	case strings.Contains(low, `\llvm\bin`):
		return "LLVM / Clang"
	case strings.Contains(low, `\android\sdk`):
		return "Android SDK"
	case strings.Contains(low, `\docker\`):
		return "Docker"
	case strings.Contains(low, `\google\cloud sdk`):
		return "Google Cloud SDK"
	case strings.Contains(low, `\git\cmd`) || strings.Contains(low, `\git\bin`):
		return "Git"
	case strings.Contains(low, `\powershell\`):
		return "PowerShell"
	case strings.Contains(low, `\scoop\`):
		return "Scoop"
	case strings.Contains(low, `\windowsapps`):
		return "WindowsApps"
	case strings.Contains(low, `\.local\bin`):
		return "User Local CLI"
	case strings.Contains(low, `\cursor`) || strings.Contains(low, `\kiro`) || strings.Contains(low, `antigravity`) || strings.Contains(low, `\.grok`):
		return "AI Agent / IDE"
	case strings.Contains(low, `\microsoft vs code`):
		return "VS Code"
	case strings.HasPrefix(low, `c:\windows`):
		return "Windows System"
	default:
		return ""
	}
}

// BuildPathItems 解析 Machine 与 User 两级 PATH 原文并生成带存在性、去重与工具链归属标注的完整条目列表
func BuildPathItems(machineRaw, userRaw string, envMap map[string]string, existsFn func(string) bool) (items []PathItem, invalidCnt, dupCnt int) {
	if existsFn == nil {
		existsFn = func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && info.IsDir()
		}
	}
	seen := map[string]EnvVarScope{}

	appendScope := func(scope EnvVarScope, raw string) {
		segs := SplitRawPathEntries(raw)
		for i, seg := range segs {
			expanded := ExpandWindowsEnvString(seg, envMap)
			norm := NormalizePathKey(expanded)
			exists := existsFn(expanded)
			dup := false
			var dupOf EnvVarScope
			if norm != "" {
				if prevScope, ok := seen[norm]; ok {
					dup = true
					dupOf = prevScope
				} else {
					seen[norm] = scope
				}
			}
			if !exists {
				invalidCnt++
			}
			if dup {
				dupCnt++
			}
			items = append(items, PathItem{
				Index:       i,
				Scope:       scope,
				Raw:         seg,
				Expanded:    expanded,
				Exists:      exists,
				Duplicate:   dup,
				DupOfScope:  dupOf,
				RuntimeHint: DetectPathRuntimeHint(expanded),
			})
		}
	}

	// Windows 实际生效顺序为 Machine 在前、User 在后
	appendScope(ScopeMachine, machineRaw)
	appendScope(ScopeUser, userRaw)
	return items, invalidCnt, dupCnt
}

// PlanPathCleanup 计算单个作用域 PATH 的去重与失效目录清理方案（纯函数，便于弹窗确认与测试）
func PlanPathCleanup(scope EnvVarScope, raw string, envMap map[string]string, existsFn func(string) bool, removeInvalid, removeDups bool) PathCleanupPlan {
	if existsFn == nil {
		existsFn = func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && info.IsDir()
		}
	}
	before := SplitRawPathEntries(raw)
	plan := PathCleanupPlan{
		Scope:         scope,
		BeforeEntries: before,
		AfterEntries:  make([]string, 0, len(before)),
	}
	seen := map[string]bool{}
	for _, seg := range before {
		expanded := ExpandWindowsEnvString(seg, envMap)
		norm := NormalizePathKey(expanded)
		if removeDups && norm != "" && seen[norm] {
			plan.RemovedDups = append(plan.RemovedDups, seg)
			continue
		}
		if removeInvalid && !existsFn(expanded) {
			plan.RemovedInvalid = append(plan.RemovedInvalid, seg)
			continue
		}
		if norm != "" {
			seen[norm] = true
		}
		plan.AfterEntries = append(plan.AfterEntries, seg)
	}
	return plan
}

// MovePathEntry 在 PATH 条目切片中移动指定索引（delta = -1 上移，+1 下移，-9999 置顶）
func MovePathEntry(entries []string, index int, delta int) ([]string, bool) {
	if index < 0 || index >= len(entries) || len(entries) <= 1 {
		return entries, false
	}
	target := index + delta
	if delta <= -999 {
		target = 0
	} else if delta >= 999 {
		target = len(entries) - 1
	}
	if target < 0 {
		target = 0
	}
	if target >= len(entries) {
		target = len(entries) - 1
	}
	if target == index {
		return entries, false
	}
	out := make([]string, len(entries))
	copy(out, entries)
	item := out[index]
	out = append(out[:index], out[index+1:]...)
	res := make([]string, 0, len(entries))
	res = append(res, out[:target]...)
	res = append(res, item)
	res = append(res, out[target:]...)
	return res, true
}

// PromoteDirsInPath 将目标目录列表（如 Python 主目录 + Scripts 目录）置顶并去重，同时保留其他既有条目顺序
func PromoteDirsInPath(raw string, dirs []string, envMap map[string]string) string {
	existing := SplitRawPathEntries(raw)
	wantNorm := map[string]bool{}
	cleanedTargets := make([]string, 0, len(dirs))
	for _, d := range dirs {
		t := strings.TrimSpace(d)
		if t == "" {
			continue
		}
		norm := NormalizePathKey(ExpandWindowsEnvString(t, envMap))
		if norm == "" || wantNorm[norm] {
			continue
		}
		wantNorm[norm] = true
		cleanedTargets = append(cleanedTargets, t)
	}
	out := make([]string, 0, len(cleanedTargets)+len(existing))
	out = append(out, cleanedTargets...)
	for _, seg := range existing {
		norm := NormalizePathKey(ExpandWindowsEnvString(seg, envMap))
		if wantNorm[norm] {
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, ";")
}

// ReplaceMatchingDirInPath 用 replacement 替换 PATH 中首个满足 matchFn 的目录（并去除后续同类重复项）；若未命中则置顶插入
func ReplaceMatchingDirInPath(raw string, replacement string, envMap map[string]string, matchFn func(rawSeg, expandedSeg string) bool) (after string, replacedExisting bool) {
	existing := SplitRawPathEntries(raw)
	replNorm := NormalizePathKey(ExpandWindowsEnvString(replacement, envMap))
	out := make([]string, 0, len(existing)+1)
	inserted := false
	for _, seg := range existing {
		exp := ExpandWindowsEnvString(seg, envMap)
		norm := NormalizePathKey(exp)
		if norm == replNorm || (matchFn != nil && matchFn(seg, exp)) {
			if !inserted {
				out = append(out, replacement)
				inserted = true
				replacedExisting = true
			}
			continue
		}
		out = append(out, seg)
	}
	if !inserted {
		out = append([]string{replacement}, out...)
	}
	return strings.Join(out, ";"), replacedExisting
}

// BuildEnvRefreshScripts 返回用于在已打开的 PowerShell / CMD 中立即同步注册表环境变量的命令
func BuildEnvRefreshScripts() (psCmd string, cmdHint string) {
	psCmd = `foreach($s in "Machine","User"){ [Environment]::GetEnvironmentVariables($s).GetEnumerator() | ForEach-Object { if($_.Key -ne "Path"){ Set-Item "Env:$($_.Key)" $_.Value } } }; $env:Path = [Environment]::GetEnvironmentVariable("Path","Machine") + ";" + [Environment]::GetEnvironmentVariable("Path","User")`
	cmdHint = `PowerShell 执行上方同步命令，或新开一个终端窗口自动加载最新注册表环境变量`
	return psCmd, cmdHint
}

// ExportWinEnvAsJSON 将当前 Windows 环境变量与 PATH 导出为格式化 JSON 备份文本
func ExportWinEnvAsJSON(state WinEnvState) string {
	payload := map[string]any{
		"exportedAt":  time.Now().UTC().Format(time.RFC3339),
		"userPath":    SplitRawPathEntries(state.UserPathRaw),
		"machinePath": SplitRawPathEntries(state.MachinePathRaw),
		"userVars":    filterVarsMap(state.Vars, ScopeUser),
		"machineVars": filterVarsMap(state.Vars, ScopeMachine),
	}
	b, _ := json.MarshalIndent(payload, "", "  ")
	return string(b)
}

func filterVarsMap(vars []EnvVarEntry, scope EnvVarScope) map[string]string {
	out := map[string]string{}
	for _, v := range vars {
		if v.Scope == scope && !strings.EqualFold(v.Name, "Path") {
			out[v.Name] = v.Value
		}
	}
	return out
}

// SaveEnvSnapshot 将环境变量变更前状态原子写入 snapshots 目录，返回快照文件绝对路径
func SaveEnvSnapshot(snapDir string, payload EnvSnapshotPayload) (string, error) {
	if strings.TrimSpace(snapDir) == "" {
		return "", nil
	}
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		return "", err
	}
	if payload.Timestamp.IsZero() {
		payload.Timestamp = time.Now().UTC()
	}
	name := fmt.Sprintf("win_env_%s_%03d.envsnap.json",
		payload.Timestamp.Format("20060102_150405"),
		payload.Timestamp.Nanosecond()/1e6,
	)
	full := filepath.Join(snapDir, name)
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		return "", err
	}
	return full, nil
}

// ListEnvSnapshots 列出快照目录中全部环境变量快照（按时间倒序）
func ListEnvSnapshots(snapDir string) []EnvSnapshotSummary {
	if strings.TrimSpace(snapDir) == "" {
		return nil
	}
	entries, err := os.ReadDir(snapDir)
	if err != nil {
		return nil
	}
	var out []EnvSnapshotSummary
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if !strings.HasSuffix(strings.ToLower(n), ".envsnap.json") {
			continue
		}
		full := filepath.Join(snapDir, n)
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		var pl EnvSnapshotPayload
		if json.Unmarshal(b, &pl) != nil {
			continue
		}
		ts := pl.Timestamp
		if ts.IsZero() {
			if info, err := e.Info(); err == nil {
				ts = info.ModTime()
			}
		}
		out = append(out, EnvSnapshotSummary{
			Path:      full,
			FileName:  n,
			Timestamp: ts,
			Summary:   pl.Summary,
			Scope:     pl.Scope,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Timestamp.After(out[j].Timestamp)
	})
	return out
}
