package termkit

import (
	"sort"
	"strings"
)

// EnvRegistryEntry 描述单条 Windows 注册表环境变量值。
type EnvRegistryEntry struct {
	Name   string
	Value  string
	Expand bool // true 对应 REG_EXPAND_SZ（Pass 1 展开 %VAR%）；false 对应 REG_SZ（Pass 0 装载）
}

// EnvRegistryLayer 描述单层 Windows 注册表环境键（按系统 -> 用户 -> Volatile -> Volatile\<SessionId> 顺序合并）。
type EnvRegistryLayer struct {
	Name    string
	Entries []EnvRegistryEntry
}

// windowsSessionBaseEnvKeys 是复刻 Windows Terminal til::env::regenerate() 时从当前进程保留的 15 个会话基础变量。
var windowsSessionBaseEnvKeys = []string{
	"SystemRoot",
	"SystemDrive",
	"ALLUSERSPROFILE",
	"PUBLIC",
	"ProgramData",
	"COMPUTERNAME",
	"USERNAME",
	"USERDOMAIN",
	"USERDNSDOMAIN",
	"HOMEDRIVE",
	"HOMESHARE",
	"HOMEPATH",
	"USERPROFILE",
	"APPDATA",
	"LOCALAPPDATA",
}

type ciEnvMap struct {
	keys map[string]string // upper(key) -> display key
	vals map[string]string // upper(key) -> value
}

func newCIEnvMap(capacity int) *ciEnvMap {
	if capacity < 8 {
		capacity = 8
	}
	return &ciEnvMap{
		keys: make(map[string]string, capacity),
		vals: make(map[string]string, capacity),
	}
}

func (m *ciEnvMap) get(name string) (string, bool) {
	v, ok := m.vals[strings.ToUpper(name)]
	return v, ok
}

// setKeepCasing 更新键值，若已存在同名键（忽略大小写）则保留原有键名大小写。
func (m *ciEnvMap) setKeepCasing(name, value string) {
	if name == "" || strings.ContainsRune(name, '=') {
		return
	}
	u := strings.ToUpper(name)
	if _, exists := m.keys[u]; !exists {
		m.keys[u] = name
	}
	m.vals[u] = value
}

// setOverride 更新键值并将显示键名同步为最新显式传入的大小写。
func (m *ciEnvMap) setOverride(name, value string) {
	if name == "" || strings.ContainsRune(name, '=') {
		return
	}
	u := strings.ToUpper(name)
	m.keys[u] = name
	m.vals[u] = value
}

func (m *ciEnvMap) toSortedSlice() []string {
	upperKeys := make([]string, 0, len(m.keys))
	for u := range m.keys {
		upperKeys = append(upperKeys, u)
	}
	sort.Strings(upperKeys)
	out := make([]string, 0, len(upperKeys))
	for _, u := range upperKeys {
		out = append(out, m.keys[u]+"="+m.vals[u])
	}
	return out
}

// MergeEnvLayers 按 Windows Terminal til::env::regenerate() 算法合并基础变量与多层注册表键值：
//   - 单层内执行 2-Pass 遍历：Pass 0 装载普通 REG_SZ；Pass 1 装载 REG_EXPAND_SZ 以及 Path/LibPath/Os2LibPath
//     （即使后者被存为 REG_SZ 也统一纳入 Pass 1，仅针对当前已构建的新 map 展开 %VAR%）；
//   - Path/LibPath/Os2LibPath 按分号拼接并大小写不敏感去重（先系统、后用户，自动清理多余空分号）；
//   - 最终返回按变量名大小写不敏感去重并排序的 KEY=VALUE 列表。
func MergeEnvLayers(base map[string]string, layers []EnvRegistryLayer) []string {
	return mergeEnvLayersWithShortPath(base, layers, nil)
}

func mergeEnvLayersWithShortPath(base map[string]string, layers []EnvRegistryLayer, shortPathFn func(string) string) []string {
	env := newCIEnvMap(len(base) + 32)
	if len(base) > 0 {
		baseKeys := make([]string, 0, len(base))
		for k := range base {
			baseKeys = append(baseKeys, k)
		}
		sort.Strings(baseKeys)
		for _, k := range baseKeys {
			name := strings.TrimSpace(k)
			if name == "" {
				continue
			}
			env.setKeepCasing(name, base[k])
		}
	}

	for _, layer := range layers {
		// Pass 0: 装载全部非路径类 REG_SZ（不展开 %VAR%）
		for _, entry := range layer.Entries {
			name := strings.TrimSpace(entry.Name)
			if name == "" || strings.ContainsRune(name, '=') {
				continue
			}
			if entry.Expand || isAppendableEnvPathVar(name) {
				continue
			}
			env.setKeepCasing(name, entry.Value)
		}

		// Pass 1: 装载全部 REG_EXPAND_SZ 以及 Path/LibPath/Os2LibPath，仅针对当前构建中的 map 展开 %VAR%
		for _, entry := range layer.Entries {
			name := strings.TrimSpace(entry.Name)
			if name == "" || strings.ContainsRune(name, '=') {
				continue
			}
			if !entry.Expand && !isAppendableEnvPathVar(name) {
				continue
			}
			expanded := expandEnvFromMap(entry.Value, env)
			if isAppendableEnvPathVar(name) {
				existing, _ := env.get(name)
				env.setKeepCasing(name, mergeSemicolonEnvPaths(existing, expanded))
			} else {
				env.setKeepCasing(name, expanded)
			}
		}
	}

	if shortPathFn != nil {
		for _, key := range []string{"TEMP", "TMP"} {
			if val, ok := env.get(key); ok && val != "" {
				if short := shortPathFn(val); short != "" {
					env.setKeepCasing(key, short)
				}
			}
		}
	}

	return env.toSortedSlice()
}

func isAppendableEnvPathVar(name string) bool {
	return strings.EqualFold(name, "Path") ||
		strings.EqualFold(name, "LibPath") ||
		strings.EqualFold(name, "Os2LibPath")
}

// expandEnvFromMap 对齐 til::env::expand_environment_strings，严格仅从当前新构建的 env map 展开 %VAR% 引用。
func expandEnvFromMap(raw string, env *ciEnvMap) string {
	if raw == "" || strings.IndexByte(raw, '%') < 0 {
		return raw
	}
	var b strings.Builder
	b.Grow(len(raw))
	for pos := 0; pos < len(raw); {
		start := strings.IndexByte(raw[pos:], '%')
		if start < 0 {
			b.WriteString(raw[pos:])
			break
		}
		start += pos
		b.WriteString(raw[pos:start])
		end := strings.IndexByte(raw[start+1:], '%')
		if end < 0 {
			b.WriteString(raw[start:])
			break
		}
		end += start + 1
		varName := raw[start+1 : end]
		if varName != "" {
			if val, ok := env.get(varName); ok {
				b.WriteString(val)
				pos = end + 1
				continue
			}
		}
		b.WriteString(raw[start : end+1])
		pos = end + 1
	}
	return b.String()
}

func mergeSemicolonEnvPaths(existing, addition string) string {
	var parts []string
	seen := make(map[string]struct{}, 32)
	addList := func(raw string) {
		if raw == "" {
			return
		}
		for _, seg := range strings.Split(raw, ";") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			key := normalizeEnvPathDedupKey(seg)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			parts = append(parts, seg)
		}
	}
	addList(existing)
	addList(addition)
	return strings.Join(parts, ";")
}

func normalizeEnvPathDedupKey(seg string) string {
	k := strings.ToLower(seg)
	// 规范尾部斜杠（保留盘符根目录如 C:\ 或 /）
	for len(k) > 3 && (k[len(k)-1] == '\\' || k[len(k)-1] == '/') {
		k = k[:len(k)-1]
	}
	return k
}

// InjectTerminalSessionEnv 向基础环境变量块注入会话身份变量与自定义扩展变量：
//   - 注入 WT_SESSION（自动剥离外层花括号）与 WT_PROFILE_ID；
//   - 注入 extra 中所有自定义键值；
//   - 自动将 WT_SESSION、WT_PROFILE_ID 及 extra 中除 PATH/WSLENV 外的所有自定义键追加到 WSLENV
//     （严格排除 PATH 防止覆盖 WSL 侧 Linux PATH，保留已有 WSLENV 条目与 /p /u /l /w 标志并去重）；
//   - 返回大小写不敏感去重并排序后的 KEY=VALUE 列表。
func InjectTerminalSessionEnv(base []string, sessionID, profileID string, extra map[string]string) []string {
	env := newCIEnvMap(len(base) + len(extra) + 4)
	for _, kv := range base {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		key, value := kv[:idx], kv[idx+1:]
		if strings.EqualFold(key, "AGENT_DECK_HIST_SEED") {
			continue
		}
		if strings.EqualFold(key, "WSLENV") {
			parts := strings.Split(value, ":")
			kept := parts[:0]
			for _, part := range parts {
				name, _, _ := strings.Cut(strings.TrimSpace(part), "/")
				if !strings.EqualFold(name, "AGENT_DECK_HIST_SEED") {
					kept = append(kept, part)
				}
			}
			value = strings.Join(kept, ":")
		}
		env.setOverride(key, value)
	}

	var wslAdditions []string
	var extraWSLEnvValues []string

	cleanSession := strings.Trim(strings.TrimSpace(sessionID), "{}")
	if cleanSession != "" {
		env.setOverride("WT_SESSION", cleanSession)
		wslAdditions = append(wslAdditions, "WT_SESSION")
	}

	cleanProfile := strings.TrimSpace(profileID)
	if cleanProfile != "" {
		env.setOverride("WT_PROFILE_ID", cleanProfile)
		wslAdditions = append(wslAdditions, "WT_PROFILE_ID")
	}

	if len(extra) > 0 {
		keys := make([]string, 0, len(extra))
		for k := range extra {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			ui, uj := strings.ToUpper(keys[i]), strings.ToUpper(keys[j])
			if ui != uj {
				return ui < uj
			}
			return keys[i] < keys[j]
		})
		for _, rawKey := range keys {
			k := strings.TrimSpace(rawKey)
			if k == "" || strings.ContainsRune(k, '=') {
				continue
			}
			v := extra[rawKey]
			if strings.EqualFold(k, "WSLENV") {
				if strings.TrimSpace(v) != "" {
					extraWSLEnvValues = append(extraWSLEnvValues, v)
				}
				continue
			}
			env.setOverride(k, v)
			// 严格排除 PATH，避免 Windows PATH 经由 WSLENV 覆盖 WSL 的 Linux PATH。
			if !strings.EqualFold(k, "PATH") {
				wslAdditions = append(wslAdditions, k)
			}
		}
	}

	existingWSL, _ := env.get("WSLENV")
	mergedWSL := mergeWSLEnvList(existingWSL, extraWSLEnvValues, wslAdditions)
	if mergedWSL != "" {
		env.setOverride("WSLENV", mergedWSL)
	}

	return env.toSortedSlice()
}

func mergeWSLEnvList(existing string, extraRaw []string, additions []string) string {
	var items []string
	seen := make(map[string]struct{}, 16)

	appendEntry := func(entry string, allowPath bool) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return
		}
		name, _, _ := strings.Cut(entry, "/")
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if strings.EqualFold(name, "WSLENV") {
			return
		}
		if !allowPath && strings.EqualFold(name, "PATH") {
			return
		}
		upper := strings.ToUpper(name)
		if _, ok := seen[upper]; ok {
			return
		}
		seen[upper] = struct{}{}
		items = append(items, entry)
	}

	// 保留已有 WSLENV（同时依然防误注入 PATH）
	for _, tok := range strings.Split(existing, ":") {
		appendEntry(tok, false)
	}
	for _, raw := range extraRaw {
		for _, tok := range strings.Split(raw, ":") {
			appendEntry(tok, false)
		}
	}
	for _, key := range additions {
		appendEntry(key, false)
	}
	return strings.Join(items, ":")
}
