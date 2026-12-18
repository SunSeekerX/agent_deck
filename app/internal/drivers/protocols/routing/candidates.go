// Package routing shares the gateway's read-only candidate policy with model previews.
package routing

import (
	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"sort"
	"strings"
)

// BaseAgentID 从带环境前缀的键（如 windows:claude、wsl:ubuntu:ssx:claude）提取基础产品 ID
func BaseAgentID(agentID string) string {
	id := strings.TrimSpace(agentID)
	if idx := strings.LastIndexByte(id, ':'); idx >= 0 && idx < len(id)-1 {
		return id[idx+1:]
	}
	return id
}

// Mode 基于只读配置快照解析接入模式（优先精确匹配环境键，其次兼容旧版产品 ID）
func Mode(cfg *appcfg.GatewayConfig, agentID string, reqModel string) appcfg.RouteMode {
	if cfg != nil && agentID != "" && len(cfg.AgentModes) > 0 {
		raw, ok := Lookup(cfg.AgentModes, agentID)
		if !ok {
			if base := BaseAgentID(agentID); base != agentID {
				raw, ok = Lookup(cfg.AgentModes, base)
			}
		}
		if ok {
			switch appcfg.RouteMode(strings.ToLower(strings.TrimSpace(raw))) {
			case appcfg.RouteDirect:
				return appcfg.RouteDirect
			case appcfg.RouteRouting:
				return appcfg.RouteRouting
			case appcfg.RouteAggregation:
				return appcfg.RouteAggregation
			}
		}
	}
	if cfg != nil && reqModel != "" && len(cfg.ModelRoutes) > 0 {
		if _, ok := Lookup(cfg.ModelRoutes, reqModel); ok {
			return appcfg.RouteAggregation
		}
	}
	if agentID == "" {
		return appcfg.RouteAggregation
	}
	return appcfg.RouteRouting
}

// Candidates returns every statically eligible route, in priority order. Runtime
// health and round-robin state belong to the router and are never modified here.
func Candidates(cfg *appcfg.GatewayConfig, agentID string, sourceProto appcfg.Protocol, reqModel string) (appcfg.RouteMode, []appcfg.GatewayUpstream, map[string]struct{}) {
	mode := Mode(cfg, agentID, reqModel)
	reqModel = strings.TrimSpace(reqModel)

	enabled := make([]appcfg.GatewayUpstream, 0, len(cfg.Upstreams))
	for _, u := range cfg.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		if !MatchesAgentScope(u.AgentScope, agentID, mode) {
			continue
		}
		enabled = append(enabled, u)
	}
	if len(enabled) == 0 {
		return mode, nil, nil
	}

	SortByPriority(enabled)

	var ordered []appcfg.GatewayUpstream
	var pinnedIDs map[string]struct{}
	switch mode {
	case appcfg.RouteDirect:
		sameProto := make([]appcfg.GatewayUpstream, 0, len(enabled))
		for _, u := range enabled {
			if isSameProtocolFamily(sourceProto, u.Protocol) {
				sameProto = append(sameProto, u)
			}
		}
		if len(sameProto) > 0 {
			ordered = sameProto
		} else {
			ordered = enabled
		}

	case appcfg.RouteAggregation:
		ordered, pinnedIDs = aggregate(cfg, enabled, reqModel)

	default:
		ordered, pinnedIDs = routed(cfg, enabled, sourceProto, reqModel)
	}
	return mode, ordered, pinnedIDs
}

// aggregate 按 ModelRoutes 与上游声明模型精确匹配排序
func aggregate(cfg *appcfg.GatewayConfig, enabled []appcfg.GatewayUpstream, reqModel string) ([]appcfg.GatewayUpstream, map[string]struct{}) {
	if reqModel == "" {
		return enabled, nil
	}
	matched := make([]appcfg.GatewayUpstream, 0, len(enabled))
	seen := make(map[string]struct{}, len(enabled))
	var pinned map[string]struct{}
	addIfNew := func(u appcfg.GatewayUpstream) {
		if _, exists := seen[u.ID]; exists {
			return
		}
		seen[u.ID] = struct{}{}
		matched = append(matched, u)
	}

	if target, ok := Lookup(cfg.ModelRoutes, reqModel); ok && strings.TrimSpace(target) != "" {
		target = strings.TrimSpace(target)
		for _, u := range enabled {
			if strings.EqualFold(u.ID, target) || strings.EqualFold(u.Name, target) {
				if pinned == nil {
					pinned = make(map[string]struct{})
				}
				pinned[u.ID] = struct{}{}
				addIfNew(u)
			}
		}
	}

	for _, u := range enabled {
		if upstreamMatchesModel(u, reqModel) {
			addIfNew(u)
		}
	}

	if len(matched) > 0 {
		return matched, pinned
	}
	return enabled, nil
}

// routed 在 Routing 模式下结合显式路由与优先级排序
func routed(cfg *appcfg.GatewayConfig, enabled []appcfg.GatewayUpstream, sourceProto appcfg.Protocol, reqModel string) ([]appcfg.GatewayUpstream, map[string]struct{}) {
	if reqModel != "" {
		if target, ok := Lookup(cfg.ModelRoutes, reqModel); ok && strings.TrimSpace(target) != "" {
			target = strings.TrimSpace(target)
			ordered := make([]appcfg.GatewayUpstream, 0, len(enabled))
			rest := make([]appcfg.GatewayUpstream, 0, len(enabled))
			var pinned map[string]struct{}
			for _, u := range enabled {
				if strings.EqualFold(u.ID, target) || strings.EqualFold(u.Name, target) {
					if pinned == nil {
						pinned = make(map[string]struct{})
					}
					pinned[u.ID] = struct{}{}
					ordered = append(ordered, u)
				} else {
					rest = append(rest, u)
				}
			}
			return append(ordered, rest...), pinned
		}
	}
	// 同优先级下优先同协议减少转换损耗，不同优先级严格遵循 Priority 升序
	out := make([]appcfg.GatewayUpstream, len(enabled))
	copy(out, enabled)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		iSame := isSameProtocolFamily(sourceProto, out[i].Protocol)
		jSame := isSameProtocolFamily(sourceProto, out[j].Protocol)
		return iSame && !jSame
	})
	return out, nil
}

// upstreamMatchesModel 判断单条上游是否显式承接指定请求模型
func upstreamMatchesModel(u appcfg.GatewayUpstream, reqModel string) bool {
	if ContainsModel(u.Models, reqModel) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(u.DefaultModel), reqModel) {
		return true
	}
	if len(u.ModelMap) > 0 {
		for k := range u.ModelMap {
			if k != "*" && strings.EqualFold(strings.TrimSpace(k), reqModel) {
				return true
			}
		}
	}
	return false
}

// ContainsModel 判断模型切片中是否存在指定模型名
func ContainsModel(models []string, target string) bool {
	for _, m := range models {
		if strings.EqualFold(strings.TrimSpace(m), target) {
			return true
		}
	}
	return false
}

// MatchesAgentScope 判断上游 AgentScope 是否允许当前 agentID 使用（支持环境隔离键与产品 ID）
func MatchesAgentScope(scope string, agentID string, mode appcfg.RouteMode) bool {
	s := strings.TrimSpace(scope)
	if s == "" || s == "*" || strings.EqualFold(s, "all") {
		return true
	}
	if agentID == "" {
		return mode == appcfg.RouteAggregation
	}
	if strings.EqualFold(s, agentID) {
		return true
	}
	return strings.EqualFold(s, BaseAgentID(agentID))
}

// isSameProtocolFamily 经协议驱动注册表判断源协议与目标协议是否属于同一原生线协议族
func isSameProtocolFamily(src, dst appcfg.Protocol) bool {
	return ir.DefaultRegistry.SameFamily(ir.ProtocolID(src), ir.ProtocolID(dst))
}

// SortByPriority 按 Priority 升序稳定排序（数值越小优先级越高）
func SortByPriority(upstreams []appcfg.GatewayUpstream) {
	sort.SliceStable(upstreams, func(i, j int) bool {
		return upstreams[i].Priority < upstreams[j].Priority
	})
}

// Lookup 在 map 中执行精确优先、大小写不敏感回退的查找
func Lookup(m map[string]string, key string) (string, bool) {
	if len(m) == 0 {
		return "", false
	}
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(key)) {
			return v, true
		}
	}
	return "", false
}
