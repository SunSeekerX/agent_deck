package gateway

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
)

const (
	// defaultCircuitFailureThreshold 为连续失败触发熔断的默认阈值
	defaultCircuitFailureThreshold = 3
	// defaultCircuitCooldown 为熔断打开后的默认冷却时长
	defaultCircuitCooldown = 30 * time.Second
	// defaultUpstreamWeight 为未显式设置权重时的默认加权轮询权重
	defaultUpstreamWeight = 100
	// maxRetryAfterCooldown 限制上游 Retry-After 动态退避的最大冷却时长（10 分钟）
	maxRetryAfterCooldown = 10 * time.Minute
)

// ModelCard 描述聚合网关 /v1/models 输出的单个模型条目
type ModelCard struct {
	ID       string `json:"id"`
	Object   string `json:"object"`
	Created  int64  `json:"created"`
	OwnedBy  string `json:"owned_by"`
	Upstream string `json:"upstream,omitempty"`
	Protocol string `json:"protocol,omitempty"`
}

// ModelsListResponse 描述 OpenAI 兼容格式的 /v1/models 聚合列表响应
type ModelsListResponse struct {
	Object string      `json:"object"`
	Data   []ModelCard `json:"data"`
}

// circuitState 维护单条上游的熔断与最近观测状态
type circuitState struct {
	consecutiveFailures int
	openUntil           time.Time
	lastError           string
	lastLatencyMs       int64
}

// Router 负责上游优先级排序、加权轮询、Aggregation 模型路由与熔断器状态管理
type Router struct {
	mu               sync.RWMutex
	wrrMu            sync.Mutex
	cfg              appcfg.GatewayConfig
	cfgSnap          atomic.Pointer[appcfg.GatewayConfig]
	breakers         map[string]*circuitState
	swrrCurrent      map[string]map[string]int
	failureThreshold int
	cooldown         time.Duration
	nowFunc          func() time.Time
	createdAt        int64
}

// NewRouter 创建默认阈值为连续失败 3 次、冷却 30s 的路由器
func NewRouter(cfg appcfg.GatewayConfig) *Router {
	r := &Router{
		breakers:         make(map[string]*circuitState),
		swrrCurrent:      make(map[string]map[string]int),
		failureThreshold: defaultCircuitFailureThreshold,
		cooldown:         defaultCircuitCooldown,
		nowFunc:          time.Now,
		createdAt:        time.Now().Unix(),
	}
	r.UpdateConfig(cfg)
	return r
}

// UpdateConfig 热更新路由配置并保留仍存在上游的熔断状态
func (r *Router) UpdateConfig(cfg appcfg.GatewayConfig) {
	cloned := cloneGatewayConfig(cfg)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = cloned
	r.cfgSnap.Store(&cloned)
	if cfg.BreakerThreshold > 0 {
		r.failureThreshold = cfg.BreakerThreshold
	} else {
		r.failureThreshold = defaultCircuitFailureThreshold
	}
	if cfg.BreakerCooldownSec > 0 {
		r.cooldown = time.Duration(cfg.BreakerCooldownSec) * time.Second
	} else {
		r.cooldown = defaultCircuitCooldown
	}
	activeIDs := make(map[string]struct{}, len(cfg.Upstreams))
	for _, u := range cfg.Upstreams {
		activeIDs[u.ID] = struct{}{}
		if _, ok := r.breakers[u.ID]; !ok {
			r.breakers[u.ID] = &circuitState{}
		}
	}
	for id := range r.breakers {
		if _, ok := activeIDs[id]; !ok {
			delete(r.breakers, id)
		}
	}
	r.wrrMu.Lock()
	r.swrrCurrent = make(map[string]map[string]int)
	r.wrrMu.Unlock()
}

// ConfigSnapshot 返回只读不可变的网关配置快照指针（无锁、零拷贝；调用方严禁修改返回结构内的映射与切片）。
func (r *Router) ConfigSnapshot() *appcfg.GatewayConfig {
	if r == nil {
		return &appcfg.GatewayConfig{}
	}
	if snap := r.cfgSnap.Load(); snap != nil {
		return snap
	}
	return &appcfg.GatewayConfig{}
}

// Config 返回当前网关配置副本
func (r *Router) Config() appcfg.GatewayConfig {
	return cloneGatewayConfig(*r.ConfigSnapshot())
}

// RouteModeForAgent 解析当前 Agent 生效的接入模式
func (r *Router) RouteModeForAgent(agentID string, reqModel string) appcfg.RouteMode {
	return routeModeFromConfig(r.ConfigSnapshot(), agentID, reqModel)
}

// baseAgentID 从带环境前缀的键（如 windows:claude、wsl:ubuntu:ssx:claude）提取基础产品 ID
func baseAgentID(agentID string) string {
	id := strings.TrimSpace(agentID)
	if idx := strings.LastIndexByte(id, ':'); idx >= 0 && idx < len(id)-1 {
		return id[idx+1:]
	}
	return id
}

// routeModeFromConfig 基于只读配置快照解析接入模式（优先精确匹配环境键，其次兼容旧版产品 ID）
func routeModeFromConfig(cfg *appcfg.GatewayConfig, agentID string, reqModel string) appcfg.RouteMode {
	if cfg != nil && agentID != "" && len(cfg.AgentModes) > 0 {
		raw, ok := lookupCaseInsensitive(cfg.AgentModes, agentID)
		if !ok {
			if base := baseAgentID(agentID); base != agentID {
				raw, ok = lookupCaseInsensitive(cfg.AgentModes, base)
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
		if _, ok := lookupCaseInsensitive(cfg.ModelRoutes, reqModel); ok {
			return appcfg.RouteAggregation
		}
	}
	if agentID == "" {
		return appcfg.RouteAggregation
	}
	return appcfg.RouteRouting
}

// routeModeLocked 在持有锁状态下解析接入模式（优先精确匹配环境键，其次兼容旧版产品 ID）
func (r *Router) routeModeLocked(agentID string, reqModel string) appcfg.RouteMode {
	return routeModeFromConfig(&r.cfg, agentID, reqModel)
}

// hasExplicitModelRouteLocked 判断 ModelRoutes 是否显式声明了指定模型路由
func (r *Router) hasExplicitModelRouteLocked(reqModel string) bool {
	if len(r.cfg.ModelRoutes) == 0 {
		return false
	}
	_, ok := lookupCaseInsensitive(r.cfg.ModelRoutes, reqModel)
	return ok
}

// SelectCandidates 按接入模式、优先级与熔断状态返回有序候选上游列表
func (r *Router) SelectCandidates(agentID string, sourceProto appcfg.Protocol, reqModel string) (appcfg.RouteMode, []appcfg.GatewayUpstream) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := r.nowFunc()
	mode := r.routeModeLocked(agentID, reqModel)
	reqModel = strings.TrimSpace(reqModel)

	enabled := make([]appcfg.GatewayUpstream, 0, len(r.cfg.Upstreams))
	for _, u := range r.cfg.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		if !matchesAgentScope(u.AgentScope, agentID, mode) {
			continue
		}
		enabled = append(enabled, u)
	}
	if len(enabled) == 0 {
		return mode, nil
	}

	sortUpstreamsByPriority(enabled)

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
		ordered, pinnedIDs = r.orderForAggregationLocked(enabled, reqModel)

	default:
		ordered, pinnedIDs = r.orderForRoutingLocked(enabled, sourceProto, reqModel)
	}

	// 过滤处于熔断打开期内的上游，冷却结束后自动进入半开试探
	available := make([]appcfg.GatewayUpstream, 0, len(ordered))
	for _, u := range ordered {
		if r.allowLocked(u.ID, now) {
			available = append(available, u)
		}
	}

	// 同优先级组内执行确定性平滑加权轮询（SWRR），同时保持跨优先级与显式 ModelRoutes 置顶顺序不变
	r.applySWRRByPriority(available, pinnedIDs)
	return mode, available
}

// SelectProtocolCandidates 按指定协议族筛选健康候选上游，并在同优先级组内执行平滑加权轮询
func (r *Router) SelectProtocolCandidates(agentID string, protos ...appcfg.Protocol) []appcfg.GatewayUpstream {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := r.nowFunc()
	mode := r.routeModeLocked(agentID, "")
	protoSet := make(map[appcfg.Protocol]struct{}, len(protos))
	for _, p := range protos {
		protoSet[p] = struct{}{}
	}
	matched := make([]appcfg.GatewayUpstream, 0, len(r.cfg.Upstreams))
	for _, u := range r.cfg.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		if !matchesAgentScope(u.AgentScope, agentID, mode) {
			continue
		}
		if len(protoSet) > 0 {
			if _, ok := protoSet[u.Protocol]; !ok {
				continue
			}
		}
		if !r.allowLocked(u.ID, now) {
			continue
		}
		matched = append(matched, u)
	}
	if len(matched) == 0 {
		return nil
	}
	sortUpstreamsByPriority(matched)
	r.applySWRRByPriority(matched, nil)
	return matched
}

// effectiveUpstreamWeight 返回上游生效权重（未配置或 <=0 时默认 100）
func effectiveUpstreamWeight(u appcfg.GatewayUpstream) int {
	if u.Weight > 0 {
		return u.Weight
	}
	return defaultUpstreamWeight
}

// applySWRRByPriority 在保持跨优先级与显式路由分层不变的前提下，对每个连续同优先级组应用平滑加权轮询
func (r *Router) applySWRRByPriority(candidates []appcfg.GatewayUpstream, pinnedIDs map[string]struct{}) {
	if len(candidates) <= 1 {
		return
	}
	isPinned := func(id string) bool {
		if len(pinnedIDs) == 0 {
			return false
		}
		_, ok := pinnedIDs[id]
		return ok
	}
	start := 0
	for start < len(candidates) {
		end := start + 1
		basePri := candidates[start].Priority
		basePin := isPinned(candidates[start].ID)
		for end < len(candidates) && candidates[end].Priority == basePri && isPinned(candidates[end].ID) == basePin {
			end++
		}
		if end-start > 1 {
			r.applySWRRToGroup(candidates[start:end])
		}
		start = end
	}
}

// applySWRRToGroup 对同一优先级组内的健康上游执行确定性 Nginx 平滑加权轮询
func (r *Router) applySWRRToGroup(group []appcfg.GatewayUpstream) {
	if len(group) <= 1 {
		return
	}
	ids := make([]string, len(group))
	for i, u := range group {
		ids[i] = u.ID
	}
	sort.Strings(ids)
	groupKey := strings.Join(ids, "|")

	r.wrrMu.Lock()
	defer r.wrrMu.Unlock()
	if r.swrrCurrent == nil {
		r.swrrCurrent = make(map[string]map[string]int)
	}
	state, ok := r.swrrCurrent[groupKey]
	if !ok {
		state = make(map[string]int, len(group))
		r.swrrCurrent[groupKey] = state
	}

	totalWeight := 0
	bestIdx := 0
	for i, u := range group {
		w := effectiveUpstreamWeight(u)
		totalWeight += w
		state[u.ID] += w
		if i == 0 || state[u.ID] > state[group[bestIdx].ID] {
			bestIdx = i
		}
	}
	state[group[bestIdx].ID] -= totalWeight

	winner := group[bestIdx]
	rest := make([]appcfg.GatewayUpstream, 0, len(group)-1)
	for i, u := range group {
		if i != bestIdx {
			rest = append(rest, u)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		return state[rest[i].ID] > state[rest[j].ID]
	})
	group[0] = winner
	copy(group[1:], rest)
}

// orderForAggregationLocked 按 ModelRoutes 与上游声明模型精确匹配排序
func (r *Router) orderForAggregationLocked(enabled []appcfg.GatewayUpstream, reqModel string) ([]appcfg.GatewayUpstream, map[string]struct{}) {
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

	if target, ok := lookupCaseInsensitive(r.cfg.ModelRoutes, reqModel); ok && strings.TrimSpace(target) != "" {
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

// orderForRoutingLocked 在 Routing 模式下结合显式路由与优先级排序
func (r *Router) orderForRoutingLocked(enabled []appcfg.GatewayUpstream, sourceProto appcfg.Protocol, reqModel string) ([]appcfg.GatewayUpstream, map[string]struct{}) {
	if reqModel != "" {
		if target, ok := lookupCaseInsensitive(r.cfg.ModelRoutes, reqModel); ok && strings.TrimSpace(target) != "" {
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

// allowLocked 判断单条上游是否允许放行请求（熔断冷却到期自动半开恢复）
func (r *Router) allowLocked(upstreamID string, now time.Time) bool {
	st, ok := r.breakers[upstreamID]
	if !ok {
		return true
	}
	if st.openUntil.IsZero() {
		return true
	}
	return !now.Before(st.openUntil)
}

// RecordSuccess 记录上游成功响应并立即复位熔断计数（含半开恢复）
func (r *Router) RecordSuccess(upstreamID string, latencyMs int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.breakers[upstreamID]
	if !ok {
		st = &circuitState{}
		r.breakers[upstreamID] = st
	}
	st.consecutiveFailures = 0
	st.openUntil = time.Time{}
	st.lastError = ""
	st.lastLatencyMs = latencyMs
}

// RecordFailure 记录上游失败次数，达到连续失败阈值后打开熔断冷却窗口
func (r *Router) RecordFailure(upstreamID string, latencyMs int64, errMsg string) {
	r.RecordFailureWithCooldown(upstreamID, latencyMs, errMsg, 0)
}

// RecordFailureWithCooldown 记录上游失败并支持按 Retry-After 动态设置熔断冷却时长（上限 10 分钟）
func (r *Router) RecordFailureWithCooldown(upstreamID string, latencyMs int64, errMsg string, cooldownOverride time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.breakers[upstreamID]
	if !ok {
		st = &circuitState{}
		r.breakers[upstreamID] = st
	}
	st.consecutiveFailures++
	st.lastError = errMsg
	st.lastLatencyMs = latencyMs
	now := r.nowFunc()
	if cooldownOverride > 0 {
		if cooldownOverride > maxRetryAfterCooldown {
			cooldownOverride = maxRetryAfterCooldown
		}
		until := now.Add(cooldownOverride)
		if until.After(st.openUntil) {
			st.openUntil = until
		}
		return
	}
	if st.consecutiveFailures >= r.failureThreshold {
		st.openUntil = now.Add(r.cooldown)
	}
}

// ResetCircuitBreaker 手动复位指定上游的熔断状态与连续失败计数，若目标上游存在则返回 true
func (r *Router) ResetCircuitBreaker(upstreamID string) bool {
	id := strings.TrimSpace(upstreamID)
	if r == nil || id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.breakers[id]
	if !ok {
		for k, v := range r.breakers {
			if strings.EqualFold(k, id) {
				st = v
				ok = true
				break
			}
		}
	}
	if !ok || st == nil {
		return false
	}
	st.consecutiveFailures = 0
	st.openUntil = time.Time{}
	st.lastError = ""
	return true
}

// ResetAllCircuitBreakers 手动复位全部上游的熔断状态与连续失败计数
func (r *Router) ResetAllCircuitBreakers() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, st := range r.breakers {
		if st == nil {
			continue
		}
		st.consecutiveFailures = 0
		st.openUntil = time.Time{}
		st.lastError = ""
	}
}

// HealthSnapshot 返回全部已配置上游的健康状态与熔断快照
func (r *Router) HealthSnapshot() []UpstreamHealth {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := r.nowFunc()
	out := make([]UpstreamHealth, 0, len(r.cfg.Upstreams))
	for _, u := range r.cfg.Upstreams {
		st := r.breakers[u.ID]
		item := UpstreamHealth{
			UpstreamID:   u.ID,
			UpstreamName: u.Name,
			Protocol:     u.Protocol,
			Healthy:      u.Enabled,
		}
		if st != nil {
			item.ConsecutiveFailures = st.consecutiveFailures
			item.LastError = st.lastError
			item.LastLatencyMs = st.lastLatencyMs
			if !st.openUntil.IsZero() && now.Before(st.openUntil) {
				item.Healthy = false
				item.OpenUntil = st.openUntil
			}
		}
		out = append(out, item)
	}
	return out
}

// BuildModelsList 汇总全部启用上游的 Models、DefaultModel、ModelMap 与 ModelRoutes 为 /v1/models 列表
func (r *Router) BuildModelsList() ModelsListResponse {
	r.mu.RLock()
	defer r.mu.RUnlock()

	enabled := make([]appcfg.GatewayUpstream, 0, len(r.cfg.Upstreams))
	byID := make(map[string]appcfg.GatewayUpstream, len(r.cfg.Upstreams))
	byName := make(map[string]appcfg.GatewayUpstream, len(r.cfg.Upstreams))
	for _, u := range r.cfg.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		enabled = append(enabled, u)
		byID[strings.ToLower(strings.TrimSpace(u.ID))] = u
		if name := strings.ToLower(strings.TrimSpace(u.Name)); name != "" {
			byName[name] = u
		}
	}
	sortUpstreamsByPriority(enabled)

	cards := make([]ModelCard, 0, len(enabled)*2)
	seen := make(map[string]struct{})
	addModel := func(modelID string, u appcfg.GatewayUpstream) {
		id := strings.TrimSpace(modelID)
		if id == "" || id == "*" {
			return
		}
		if _, exists := seen[id]; exists {
			return
		}
		seen[id] = struct{}{}
		owner := strings.TrimSpace(u.Name)
		if owner == "" {
			owner = string(u.Protocol)
		}
		cards = append(cards, ModelCard{
			ID:       id,
			Object:   "model",
			Created:  r.createdAt,
			OwnedBy:  owner,
			Upstream: u.ID,
			Protocol: string(u.Protocol),
		})
	}

	// 先纳入显式 ModelRoutes 键（按字母排序确保输出稳定）
	if len(r.cfg.ModelRoutes) > 0 {
		routeKeys := make([]string, 0, len(r.cfg.ModelRoutes))
		for k := range r.cfg.ModelRoutes {
			routeKeys = append(routeKeys, k)
		}
		sort.Strings(routeKeys)
		for _, k := range routeKeys {
			targetKey := strings.ToLower(strings.TrimSpace(r.cfg.ModelRoutes[k]))
			if u, ok := byID[targetKey]; ok {
				addModel(k, u)
			} else if u, ok := byName[targetKey]; ok {
				addModel(k, u)
			}
		}
	}

	for _, u := range enabled {
		for _, m := range u.Models {
			addModel(m, u)
		}
		if u.DefaultModel != "" {
			addModel(u.DefaultModel, u)
		}
		if len(u.ModelMap) > 0 {
			mapKeys := make([]string, 0, len(u.ModelMap))
			for k := range u.ModelMap {
				mapKeys = append(mapKeys, k)
			}
			sort.Strings(mapKeys)
			for _, k := range mapKeys {
				addModel(k, u)
			}
		}
	}

	return ModelsListResponse{
		Object: "list",
		Data:   cards,
	}
}

// BuildGeminiModelsList 将聚合模型清单转换为 Gemini /v1beta/models 兼容响应格式
func (r *Router) BuildGeminiModelsList() GeminiModelsListResponse {
	list := r.BuildModelsList()
	models := make([]GeminiModelInfo, 0, len(list.Data))
	for _, card := range list.Data {
		rawID := strings.TrimPrefix(strings.TrimSpace(card.ID), "models/")
		if rawID == "" {
			continue
		}
		models = append(models, GeminiModelInfo{
			Name:        "models/" + rawID,
			DisplayName: rawID,
			SupportedGenerationMethods: []string{
				"generateContent",
				"streamGenerateContent",
			},
		})
	}
	return GeminiModelsListResponse{Models: models}
}

// ResolveTargetModel 根据上游的 ModelMap、Models 与 DefaultModel 解析最终发往上游的模型名
func ResolveTargetModel(upstream appcfg.GatewayUpstream, reqModel string) string {
	req := strings.TrimSpace(reqModel)
	if req != "" && len(upstream.ModelMap) > 0 {
		if mapped := strings.TrimSpace(upstream.ModelMap[req]); mapped != "" {
			return mapped
		}
		if mapped := strings.TrimSpace(upstream.ModelMap["*"]); mapped != "" {
			return mapped
		}
	}
	if req != "" && containsModel(upstream.Models, req) {
		return req
	}
	if def := strings.TrimSpace(upstream.DefaultModel); def != "" {
		return def
	}
	return req
}

// ResolveAgentModelOverride 在网关转发前按 Agent 专属模型映射规则（支持精确名大小写无关与 "*" 通配）将请求模型改写为目标模型
func (r *Router) ResolveAgentModelOverride(agentID, reqModel string) string {
	req := strings.TrimSpace(reqModel)
	if r == nil || req == "" {
		return req
	}
	cfg := r.ConfigSnapshot()
	if len(cfg.AgentModelMaps) == 0 {
		return req
	}
	var rules map[string]string
	for ak, m := range cfg.AgentModelMaps {
		if strings.EqualFold(strings.TrimSpace(ak), strings.TrimSpace(agentID)) {
			rules = m
			break
		}
	}
	if len(rules) == 0 {
		if base := baseAgentID(agentID); base != "" && !strings.EqualFold(base, strings.TrimSpace(agentID)) {
			for ak, m := range cfg.AgentModelMaps {
				if strings.EqualFold(strings.TrimSpace(ak), base) {
					rules = m
					break
				}
			}
		}
	}
	if len(rules) == 0 {
		return req
	}
	if mapped, ok := lookupCaseInsensitive(rules, req); ok && strings.TrimSpace(mapped) != "" {
		return strings.TrimSpace(mapped)
	}
	if mapped := strings.TrimSpace(rules["*"]); mapped != "" {
		return mapped
	}
	return req
}

// upstreamMatchesModel 判断单条上游是否显式承接指定请求模型
func upstreamMatchesModel(u appcfg.GatewayUpstream, reqModel string) bool {
	if containsModel(u.Models, reqModel) {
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

// containsModel 判断模型切片中是否存在指定模型名
func containsModel(models []string, target string) bool {
	for _, m := range models {
		if strings.EqualFold(strings.TrimSpace(m), target) {
			return true
		}
	}
	return false
}

// matchesAgentScope 判断上游 AgentScope 是否允许当前 agentID 使用（支持环境隔离键与产品 ID）
func matchesAgentScope(scope string, agentID string, mode appcfg.RouteMode) bool {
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
	return strings.EqualFold(s, baseAgentID(agentID))
}

// isSameProtocolFamily 经协议驱动注册表判断源协议与目标协议是否属于同一原生线协议族
func isSameProtocolFamily(src, dst appcfg.Protocol) bool {
	return ir.DefaultRegistry.SameFamily(ir.ProtocolID(src), ir.ProtocolID(dst))
}

// sortUpstreamsByPriority 按 Priority 升序稳定排序（数值越小优先级越高）
func sortUpstreamsByPriority(upstreams []appcfg.GatewayUpstream) {
	sort.SliceStable(upstreams, func(i, j int) bool {
		return upstreams[i].Priority < upstreams[j].Priority
	})
}

// lookupCaseInsensitive 在 map 中执行精确优先、大小写不敏感回退的查找
func lookupCaseInsensitive(m map[string]string, key string) (string, bool) {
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

// cloneGatewayConfig 深拷贝网关配置，防止调用方后续修改引发并发数据竞争
func cloneGatewayConfig(cfg appcfg.GatewayConfig) appcfg.GatewayConfig {
	out := cfg
	if cfg.OAuthPoolAgents != nil {
		out.OAuthPoolAgents = append([]string(nil), cfg.OAuthPoolAgents...)
	}
	if cfg.AgentModes != nil {
		out.AgentModes = make(map[string]string, len(cfg.AgentModes))
		for k, v := range cfg.AgentModes {
			out.AgentModes[k] = v
		}
	}
	if cfg.DirectBackups != nil {
		out.DirectBackups = make(map[string]appcfg.DirectEndpointBackup, len(cfg.DirectBackups))
		for k, v := range cfg.DirectBackups {
			out.DirectBackups[k] = v
		}
	}
	if cfg.ModelRoutes != nil {
		out.ModelRoutes = make(map[string]string, len(cfg.ModelRoutes))
		for k, v := range cfg.ModelRoutes {
			out.ModelRoutes[k] = v
		}
	}
	if cfg.AgentModelMaps != nil {
		out.AgentModelMaps = make(map[string]map[string]string, len(cfg.AgentModelMaps))
		for ak, rules := range cfg.AgentModelMaps {
			cp := make(map[string]string, len(rules))
			for mk, mv := range rules {
				cp[mk] = mv
			}
			out.AgentModelMaps[ak] = cp
		}
	}
	if cfg.Upstreams != nil {
		out.Upstreams = make([]appcfg.GatewayUpstream, len(cfg.Upstreams))
		for i, u := range cfg.Upstreams {
			cp := u
			if u.Models != nil {
				cp.Models = append([]string(nil), u.Models...)
			}
			if u.ModelMap != nil {
				cp.ModelMap = make(map[string]string, len(u.ModelMap))
				for k, v := range u.ModelMap {
					cp.ModelMap[k] = v
				}
			}
			if u.ExtraHeaders != nil {
				cp.ExtraHeaders = make(map[string]string, len(u.ExtraHeaders))
				for k, v := range u.ExtraHeaders {
					cp.ExtraHeaders[k] = v
				}
			}
			out.Upstreams[i] = cp
		}
	}
	return out
}
