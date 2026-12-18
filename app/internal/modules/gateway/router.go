package gateway

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/routing"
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
	return routing.Mode(r.ConfigSnapshot(), agentID, reqModel)
}

func baseAgentID(agentID string) string {
	return routing.BaseAgentID(agentID)
}

// SelectCandidates 按接入模式、优先级与熔断状态返回有序候选上游列表
func (r *Router) SelectCandidates(agentID string, sourceProto appcfg.Protocol, reqModel string) (appcfg.RouteMode, []appcfg.GatewayUpstream) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := r.nowFunc()
	mode, ordered, pinnedIDs := routing.Candidates(&r.cfg, agentID, sourceProto, reqModel)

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
	mode := routing.Mode(&r.cfg, agentID, "")
	protoSet := make(map[appcfg.Protocol]struct{}, len(protos))
	for _, p := range protos {
		protoSet[p] = struct{}{}
	}
	matched := make([]appcfg.GatewayUpstream, 0, len(r.cfg.Upstreams))
	for _, u := range r.cfg.Upstreams {
		if !u.Enabled || strings.TrimSpace(u.BaseURL) == "" {
			continue
		}
		if !routing.MatchesAgentScope(u.AgentScope, agentID, mode) {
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
	routing.SortByPriority(matched)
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
	routing.SortByPriority(enabled)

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
	if mapped, ok := routing.Lookup(rules, req); ok && strings.TrimSpace(mapped) != "" {
		return strings.TrimSpace(mapped)
	}
	if mapped := strings.TrimSpace(rules["*"]); mapped != "" {
		return mapped
	}
	return req
}

func containsModel(models []string, target string) bool {
	return routing.ContainsModel(models, target)
}

// isSameProtocolFamily 经协议驱动注册表判断源协议与目标协议是否属于同一原生线协议族
func isSameProtocolFamily(src, dst appcfg.Protocol) bool {
	return ir.DefaultRegistry.SameFamily(ir.ProtocolID(src), ir.ProtocolID(dst))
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
