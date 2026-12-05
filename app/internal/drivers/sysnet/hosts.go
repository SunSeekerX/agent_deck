package sysnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

const (
	// HostsManagedStart 标记系统 Hosts 中由 AgentDeck 托管方案区块的起始行
	HostsManagedStart = "# >>> AgentDeck Managed Start"
	// HostsManagedEnd 标记系统 Hosts 中由 AgentDeck 托管方案区块的结束行
	HostsManagedEnd = "# <<< AgentDeck Managed End"

	hostsProfilesFileName = "hosts_profiles.json"
)

// HostsProfilesPath 返回多分组 Hosts 方案持久化路径（<dataDir>/config/hosts_profiles.json）
func HostsProfilesPath(dataDir string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		if d, err := appcfg.DefaultDir(); err == nil {
			dir = d
		}
	}
	return filepath.Join(dir, "config", hostsProfilesFileName)
}

// DefaultHostsProfilesStore 返回首次使用时的默认 Hosts 方案集（默认全部禁用，不改动系统 Hosts）
func DefaultHostsProfilesStore() HostsProfilesStore {
	return HostsProfilesStore{
		Version:   1,
		UpdatedAt: time.Now().UTC(),
		Profiles: []HostsProfile{
			{
				ID:      "local_dev",
				Name:    "Local Dev",
				Enabled: false,
				Content: "# Local development hosts template\n# 127.0.0.1 api.local.test\n# 127.0.0.1 app.local.test\n",
			},
		},
	}
}

// LoadHostsProfiles 从 <dataDir>/config/hosts_profiles.json 加载用户 Hosts 方案
func LoadHostsProfiles(dataDir string) (HostsProfilesStore, error) {
	path := HostsProfilesPath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultHostsProfilesStore(), nil
		}
		return HostsProfilesStore{}, err
	}
	var st HostsProfilesStore
	if err := json.Unmarshal(raw, &st); err != nil {
		return HostsProfilesStore{}, err
	}
	if st.Version <= 0 {
		st.Version = 1
	}
	for i := range st.Profiles {
		if strings.TrimSpace(st.Profiles[i].ID) == "" {
			st.Profiles[i].ID = fmt.Sprintf("profile_%d", i+1)
		}
		if strings.TrimSpace(st.Profiles[i].Name) == "" {
			st.Profiles[i].Name = st.Profiles[i].ID
		}
	}
	return st, nil
}

// SaveHostsProfiles 以原子方式将多分组 Hosts 方案保存至 <dataDir>/config/hosts_profiles.json
func SaveHostsProfiles(dataDir string, store HostsProfilesStore) error {
	if store.Version <= 0 {
		store.Version = 1
	}
	store.UpdatedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return appcfg.AtomicWriteFile(HostsProfilesPath(dataDir), raw, 0o600)
}

// ReadSystemHosts 读取当前系统 Hosts 原文与剥离 AgentDeck 托管区后的纯净用户基线内容
func ReadSystemHosts() (path string, raw string, base string, err error) {
	path = SystemHostsPath()
	b, rerr := os.ReadFile(path)
	if rerr != nil {
		if errors.Is(rerr, os.ErrNotExist) {
			return path, "", "", nil
		}
		return path, "", "", rerr
	}
	raw = string(b)
	base = ExtractSystemHostsBase(raw)
	return path, raw, base, nil
}

// ExtractSystemHostsBase 剥离系统 Hosts 中 AgentDeck 托管起止标记区块，完整无损保留用户原有全部内容
func ExtractSystemHostsBase(raw string) string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	out := make([]string, 0, len(lines))
	inManaged := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == HostsManagedStart {
			inManaged = true
			continue
		}
		if trimmed == HostsManagedEnd {
			inManaged = false
			continue
		}
		if inManaged {
			continue
		}
		out = append(out, line)
	}
	// 裁剪末尾多余空白行，但保留用户原有的内部空行与全部注释
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// ParseHostsLines 纯 Go 解析 Hosts 文本为结构化 IP -> []Hostnames 映射列表
func ParseHostsLines(raw, source, sourceID string) []HostsMapping {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	var out []HostsMapping

	for idx, line := range strings.Split(normalized, "\n") {
		if hashIdx := strings.IndexByte(line, '#'); hashIdx >= 0 {
			line = line[:hashIdx]
		}
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		rawIP := fields[0]
		ipCheck := rawIP
		if z := strings.IndexByte(ipCheck, '%'); z >= 0 {
			ipCheck = ipCheck[:z]
		}
		parsedIP := net.ParseIP(ipCheck)
		if parsedIP == nil {
			continue
		}
		hosts := make([]string, 0, len(fields)-1)
		for _, h := range fields[1:] {
			h = strings.ToLower(strings.TrimSpace(h))
			if h != "" {
				hosts = append(hosts, h)
			}
		}
		if len(hosts) == 0 {
			continue
		}
		out = append(out, HostsMapping{
			IP:        parsedIP.String(),
			Hostnames: hosts,
			Line:      idx + 1,
			Source:    source,
			SourceID:  sourceID,
		})
	}
	return out
}

// DetectHostsConflicts 扫描系统基线与所有已启用分组，识别同一域名在相同地址族（IPv4/IPv6）下映射到多个不同 IP 的冲突
func DetectHostsConflicts(systemBase string, profiles []HostsProfile) []HostsConflict {
	type hostFamilyKey struct {
		host   string
		family string // "v4" | "v6"
	}
	type tracker struct {
		ips     map[string]bool
		sources map[string]bool
	}

	seen := map[hostFamilyKey]*tracker{}
	ingest := func(mappings []HostsMapping) {
		for _, m := range mappings {
			ip := net.ParseIP(m.IP)
			if ip == nil {
				continue
			}
			fam := "v6"
			if ip.To4() != nil {
				fam = "v4"
			}
			canonIP := ip.String()
			for _, h := range m.Hostnames {
				k := hostFamilyKey{host: h, family: fam}
				t := seen[k]
				if t == nil {
					t = &tracker{
						ips:     map[string]bool{},
						sources: map[string]bool{},
					}
					seen[k] = t
				}
				t.ips[canonIP] = true
				if m.Source != "" {
					t.sources[m.Source] = true
				}
			}
		}
	}

	ingest(ParseHostsLines(systemBase, "system", "__system__"))
	for _, prof := range profiles {
		if !prof.Enabled {
			continue
		}
		ingest(ParseHostsLines(prof.Content, firstNonEmptyStr(prof.Name, prof.ID), prof.ID))
	}

	var conflicts []HostsConflict
	for k, t := range seen {
		if len(t.ips) <= 1 {
			continue
		}
		ips := make([]string, 0, len(t.ips))
		for ip := range t.ips {
			ips = append(ips, ip)
		}
		sort.Strings(ips)

		srcs := make([]string, 0, len(t.sources))
		for s := range t.sources {
			srcs = append(srcs, s)
		}
		sort.Strings(srcs)

		conflicts = append(conflicts, HostsConflict{
			Hostname: k.host,
			IPs:      ips,
			Sources:  srcs,
		})
	}
	sort.Slice(conflicts, func(i, j int) bool {
		if conflicts[i].Hostname != conflicts[j].Hostname {
			return conflicts[i].Hostname < conflicts[j].Hostname
		}
		return strings.Join(conflicts[i].IPs, ",") < strings.Join(conflicts[j].IPs, ",")
	})
	return conflicts
}

// MergeHostsContent 将用户原系统 Hosts 与启用的托管分组安全合并，托管内容严格包裹在起止标记之间
func MergeHostsContent(systemRaw string, profiles []HostsProfile, useCRLF bool) (merged string, activeMappings int) {
	base := ExtractSystemHostsBase(systemRaw)

	var managedBlocks []string
	for _, prof := range profiles {
		if !prof.Enabled {
			continue
		}
		norm := strings.ReplaceAll(prof.Content, "\r\n", "\n")
		norm = strings.ReplaceAll(norm, "\r", "\n")
		trimmed := strings.Trim(norm, "\n")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		activeMappings += len(ParseHostsLines(trimmed, prof.Name, prof.ID))
		block := fmt.Sprintf("# [Profile: %s]\n%s", firstNonEmptyStr(prof.Name, prof.ID), trimmed)
		managedBlocks = append(managedBlocks, block)
	}

	var sb strings.Builder
	if base != "" {
		sb.WriteString(base)
	}
	if len(managedBlocks) > 0 {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(HostsManagedStart)
		sb.WriteString("\n")
		sb.WriteString(strings.Join(managedBlocks, "\n\n"))
		sb.WriteString("\n")
		sb.WriteString(HostsManagedEnd)
		sb.WriteString("\n")
	}

	result := sb.String()
	if useCRLF {
		result = strings.ReplaceAll(result, "\n", "\r\n")
	}
	return result, activeMappings
}

// ApplySystemHosts 将启用方案合并写入系统 Hosts：强制经 appcfg.CreateSnapshot 备份快照，Windows 非管理员自动走单次 UAC 提权并刷新 DNS
func ApplySystemHosts(ctx context.Context, snapDir string, maxKeep int, profiles []HostsProfile) (HostsApplyResult, error) {
	return ApplyHostsToPath(ctx, SystemHostsPath(), snapDir, maxKeep, profiles, true)
}

// ApplyHostsToPath 将启用方案写入指定 Hosts 路径（供真实系统写入与单测隔离复用）
func ApplyHostsToPath(ctx context.Context, hostsPath, snapDir string, maxKeep int, profiles []HostsProfile, flushDNS bool) (HostsApplyResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(hostsPath) == "" {
		return HostsApplyResult{}, i18n.NewError("t_sysnet_err_hosts_path_empty", "System hosts path is empty", nil, nil)
	}
	if maxKeep <= 0 {
		maxKeep = 30
	}

	var currentRaw []byte
	var existed bool
	if raw, err := os.ReadFile(hostsPath); err == nil {
		currentRaw = raw
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return HostsApplyResult{}, i18n.NewError("t_sysnet_err_hosts_read_failed", "Failed to read system hosts file", nil, err)
	}

	// 写入系统 Hosts 前强制经 appcfg.CreateSnapshot 备份快照（首次同时自动固化永久 baseline）
	snapPath := ""
	if existed {
		meta, serr := appcfg.CreateSnapshot(snapDir, "sysnet_hosts", hostsPath, maxKeep)
		if serr != nil {
			return HostsApplyResult{}, i18n.NewError("t_sysnet_err_hosts_snapshot_failed", "Failed to create hosts backup snapshot before writing", nil, serr)
		}
		snapPath = meta.SnapPath
	}

	base := ExtractSystemHostsBase(string(currentRaw))
	conflicts := DetectHostsConflicts(base, profiles)
	useCRLF := runtime.GOOS == "windows"
	merged, activeLines := MergeHostsContent(string(currentRaw), profiles, useCRLF)

	usedElevated, flushed, werr := writeHostsFileOS(ctx, hostsPath, []byte(merged), flushDNS)
	if werr != nil {
		return HostsApplyResult{
			HostsPath:    hostsPath,
			SnapshotPath: snapPath,
			UsedElevated: usedElevated,
		}, werr
	}

	return HostsApplyResult{
		HostsPath:    hostsPath,
		SnapshotPath: snapPath,
		UsedElevated: usedElevated,
		DNSFlushed:   flushed,
		ActiveLines:  activeLines,
		Conflicts:    len(conflicts),
	}, nil
}
