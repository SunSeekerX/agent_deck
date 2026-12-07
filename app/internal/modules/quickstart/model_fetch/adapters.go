package modelfetch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/modules/quickstart/relay_dir"
)

// InspectKey 对目标站点与 API Key 执行生态识别、余额查询与分组路由探测（支持 llysc / OpenRouter / DeepSeek / SiliconFlow 等）
func InspectKey(ctx context.Context, baseURL, apiKey string, adapter relaydir.AdapterKind, client *http.Client) KeyInspectResult {
	start := time.Now()
	baseURL = strings.TrimSpace(baseURL)
	apiKey = strings.TrimSpace(apiKey)
	client = safeAPIClient(client, 10*time.Second)

	inferred := inferAdapterFromURL(baseURL)
	resolvedAdapter := adapter
	if resolvedAdapter == "" || resolvedAdapter == relaydir.AdapterGeneric {
		resolvedAdapter = inferred
	} else if resolvedAdapter == relaydir.AdapterOpenRouter || resolvedAdapter == relaydir.AdapterDeepSeek || resolvedAdapter == relaydir.AdapterSiliconFlow {
		// 固定域名适配器必须与当前 BaseURL 域名匹配，防止用户改了中转站地址后把新 Key 发送到旧适配器官网
		if inferred != resolvedAdapter {
			resolvedAdapter = inferred
		}
	}

	out := KeyInspectResult{Adapter: resolvedAdapter}
	if baseURL == "" || apiKey == "" {
		return out
	}

	switch resolvedAdapter {
	case relaydir.AdapterLLYSC:
		out = inspectLLYSCKey(ctx, baseURL, apiKey, client)
	case relaydir.AdapterNewAPI:
		out.Balance = queryNewAPIBalance(ctx, baseURL, apiKey, client)
	case relaydir.AdapterSub2API:
		out.Balance = querySub2APIBalance(ctx, baseURL, apiKey, client)
	case relaydir.AdapterOpenRouter:
		out.Balance = queryOpenRouterBalance(ctx, apiKey, client)
	case relaydir.AdapterDeepSeek:
		out.Balance = queryDeepSeekBalance(ctx, apiKey, client)
	case relaydir.AdapterSiliconFlow:
		out.Balance = querySiliconFlowBalance(ctx, baseURL, apiKey, client)
	default:
		// 即使未指定 adapter，若 Key 前缀为 cr_ 或站点支持 /api/relay/key-query，尝试一次轻量探测
		if strings.HasPrefix(apiKey, "cr_") {
			if lres := inspectLLYSCKey(ctx, baseURL, apiKey, client); lres.Balance.Supported || len(lres.Groups) > 0 {
				out = lres
			}
		}
	}
	out.LatencyMs = int(time.Since(start).Milliseconds())
	return out
}

func inferAdapterFromURL(raw string) relaydir.AdapterKind {
	root := relaydir.NormalizeRootDomain(raw)
	switch root {
	case "itssx.com":
		return relaydir.AdapterLLYSC
	case "openrouter.ai":
		return relaydir.AdapterOpenRouter
	case "deepseek.com":
		return relaydir.AdapterDeepSeek
	case "siliconflow.cn", "siliconflow.com":
		return relaydir.AdapterSiliconFlow
	default:
		return relaydir.AdapterGeneric
	}
}

func inspectLLYSCKey(ctx context.Context, baseURL, apiKey string, client *http.Client) KeyInspectResult {
	res := KeyInspectResult{Adapter: relaydir.AdapterLLYSC}
	u, err := parseCleanHTTPURL(baseURL)
	if err != nil {
		return res
	}
	origin := u.Scheme + "://" + u.Host
	res.UnifiedBaseURL = origin + "/api/common"
	res.UnifiedAccURL = origin + "/api/common"

	// 兼容 /api/relay/key-query 入口
	queryURL := origin + "/api/relay/key-query?key=" + url.QueryEscape(apiKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, queryURL, nil)
	if err != nil {
		return res
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AgentDeck-KeyInspect/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return res
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	_ = resp.Body.Close()
	if rerr != nil || resp.StatusCode != http.StatusOK {
		return res
	}

	var env map[string]any
	if err := json.Unmarshal(body, &env); err != nil {
		return res
	}
	if code := asInt(env["code"]); code != 0 && code != 200 {
		res.Balance = BalanceInfo{
			Supported:     true,
			Valid:         false,
			Currency:      "USD",
			InvalidReason: firstNonEmptyStr(asStr(env["msg"]), asStr(env["message"]), "Key query failed"),
			Adapter:       relaydir.AdapterLLYSC,
		}
		return res
	}
	data, ok := env["data"].(map[string]any)
	if !ok || data == nil {
		data = env
	}

	// 解析余额与状态（严格对齐 llysc query_tab.vue 口径）
	bal := parseFlexFloat(data["balance"])
	used := parseFlexFloat(data["balanceCostUsed"])
	isActive := true
	if v, ok := data["isActive"].(bool); ok {
		isActive = v
	}
	reason := ""
	if !isActive {
		reason = "disabled"
	}
	expireAt := asStr(data["expireAt"])
	if isActive && expireAt != "" {
		if t, terr := time.Parse(time.RFC3339, expireAt); terr == nil && t.Before(time.Now()) {
			isActive = false
			reason = "expired"
		}
	}
	unlimited := bal < 0
	rem := bal - used
	if rem < 0 {
		rem = 0
	}
	// 检查 llysc 共享用户余额池（allowGlobalBalanceEffective / userPool），避免共享余额 Key 被误报为 exhausted
	allowGlobal, hasAllowGlobal := data["allowGlobalBalanceEffective"].(bool)
	if !hasAllowGlobal {
		allowGlobal, _ = data["allowGlobalBalance"].(bool)
	}
	poolFunded := false
	var poolTotal, poolUsed, poolRem float64
	if pool, ok := data["userPool"].(map[string]any); ok && pool != nil && allowGlobal {
		// llysc balance 已经是剩余值，欠费保留负数，不使用负数表示无限。
		poolRem = parseFlexFloat(pool["balance"])
		poolTotal = poolRem
		if v, ok := pool["balanceBase"]; ok {
			poolTotal = parseFlexFloat(v)
		}
		poolUsed = parseFlexFloat(pool["balanceUsed"])
		poolFunded = poolRem >= 0.0001
		dailyRemaining := parseFlexFloat(pool["dailyRemaining"])
		if _, ok := pool["dailyRemaining"]; !ok {
			dailyRemaining = parseFlexFloat(pool["dailyQuota"]) - parseFlexFloat(pool["usedQuota"])
		}
		dailyValid := true
		if expire := asStr(pool["dailyQuotaExpireAt"]); expire != "" {
			if at, e := time.Parse(time.RFC3339, expire); e == nil {
				dailyValid = at.After(time.Now())
			}
		}
		if cap := parseFlexFloat(pool["keyDailyQuotaCap"]); cap > 0 && parseFlexFloat(pool["keyDailyPoolUsed"]) >= cap {
			dailyValid = false
		}
		poolFunded = poolFunded || (dailyValid && dailyRemaining >= 0.0001)
	}

	effTotal, effUsed, effRem, effUnlimited := bal, used, rem, unlimited
	if isActive && !unlimited && bal >= 0 && rem < 0.0001 {
		dq := parseFlexFloat(data["dailyQuota"])
		uq := parseFlexFloat(data["usedQuota"])
		hasDailyQuota := dq > 0 && uq < dq
		if poolFunded {
			effTotal, effUsed, effRem, effUnlimited = poolTotal, poolUsed, poolRem, false
		} else if !hasDailyQuota {
			reason = "exhausted"
		}
	}

	res.Balance = BalanceInfo{
		Supported:     true,
		Valid:         isActive && reason != "exhausted",
		InvalidReason: reason,
		Currency:      "USD",
		Total:         effTotal,
		Used:          effUsed,
		Remaining:     effRem,
		Unlimited:     effUnlimited,
		ExpireAt:      expireAt,
		Adapter:       relaydir.AdapterLLYSC,
	}

	if dom := strings.TrimRight(asStr(data["domain"]), "/"); dom != "" {
		res.UnifiedBaseURL = normalizeLLYSCUnifiedURL(dom)
	}
	if acc := strings.TrimRight(asStr(data["acceleratedDomain"]), "/"); acc != "" {
		res.UnifiedAccURL = normalizeLLYSCUnifiedURL(acc)
	}

	// 先添加一个“统一路由 (/api/common)”首选分组项
	unifiedEndpoints := map[appcfg.Protocol]string{
		appcfg.ProtocolAnthropicMessages: res.UnifiedBaseURL,
		appcfg.ProtocolOpenAIResponses:   res.UnifiedBaseURL + "/v1",
		appcfg.ProtocolOpenAIChat:        res.UnifiedBaseURL + "/v1",
		appcfg.ProtocolGemini:            res.UnifiedBaseURL,
	}
	unifiedAcc := map[appcfg.Protocol]string{
		appcfg.ProtocolAnthropicMessages: res.UnifiedAccURL,
		appcfg.ProtocolOpenAIResponses:   res.UnifiedAccURL + "/v1",
		appcfg.ProtocolOpenAIChat:        res.UnifiedAccURL + "/v1",
		appcfg.ProtocolGemini:            res.UnifiedAccURL,
	}
	res.Groups = append(res.Groups, RelayGroupInfo{
		ID:           "unified_common",
		Slug:         "common",
		Name:         "Unified Route (/api/common)",
		Unified:      true,
		Endpoints:    unifiedEndpoints,
		AccEndpoints: unifiedAcc,
	})

	// 解析 allowedGroups 详情
	if rawGroups, ok := data["allowedGroups"].([]any); ok {
		for _, item := range rawGroups {
			g, ok := item.(map[string]any)
			if !ok {
				continue
			}
			slug := asStr(g["slug"])
			name := firstNonEmptyStr(asStr(g["name"]), slug)
			if name == "" {
				continue
			}
			gi := RelayGroupInfo{
				ID:             fmt.Sprintf("%v", g["id"]),
				Slug:           slug,
				Name:           name,
				Description:    asStr(g["description"]),
				Endpoints:      map[appcfg.Protocol]string{},
				AccEndpoints:   map[appcfg.Protocol]string{},
				ClaudeCodeOnly: slug == "office3_2",
			}
			if eps, ok := g["endpoints"].([]any); ok {
				for _, epItem := range eps {
					epObj, ok := epItem.(map[string]any)
					if !ok {
						continue
					}
					proto := mapLLYSCEndpointType(asStr(epObj["type"]))
					if proto == "" {
						continue
					}
					if eu := strings.TrimRight(asStr(epObj["url"]), "/"); eu != "" {
						gi.Endpoints[proto] = normalizeEndpointForProtocol(eu, proto)
					}
					if au := strings.TrimRight(asStr(epObj["urlAcc"]), "/"); au != "" {
						gi.AccEndpoints[proto] = normalizeEndpointForProtocol(au, proto)
					}
				}
			}
			if ep := strings.TrimRight(asStr(g["endpoint"]), "/"); ep != "" && len(gi.Endpoints) == 0 {
				gi.Endpoints[appcfg.ProtocolAnthropicMessages] = ep
				gi.Endpoints[appcfg.ProtocolOpenAIResponses] = ep + "/v1"
				gi.Endpoints[appcfg.ProtocolOpenAIChat] = ep + "/v1"
				gi.Endpoints[appcfg.ProtocolGemini] = ep
			}
			if aep := strings.TrimRight(asStr(g["endpointAcc"]), "/"); aep != "" && len(gi.AccEndpoints) == 0 {
				gi.AccEndpoints[appcfg.ProtocolAnthropicMessages] = aep
				gi.AccEndpoints[appcfg.ProtocolOpenAIResponses] = aep + "/v1"
				gi.AccEndpoints[appcfg.ProtocolOpenAIChat] = aep + "/v1"
				gi.AccEndpoints[appcfg.ProtocolGemini] = aep
			}
			if ms, ok := g["models"].([]any); ok {
				for _, mv := range ms {
					if s := extractRowModelID(mv); s != "" {
						gi.Models = append(gi.Models, s)
					}
				}
			}
			res.Groups = append(res.Groups, gi)
		}
	}
	return res
}

func normalizeLLYSCUnifiedURL(dom string) string {
	dom = strings.TrimRight(dom, "/")
	if strings.HasSuffix(dom, "/api/common") {
		return dom
	}
	if strings.HasSuffix(dom, "/api") {
		return dom + "/common"
	}
	return dom + "/api/common"
}

func mapLLYSCEndpointType(t string) appcfg.Protocol {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "claude_code", "anthropic":
		return appcfg.ProtocolAnthropicMessages
	case "codex", "responses":
		return appcfg.ProtocolOpenAIResponses
	case "openai", "chat":
		return appcfg.ProtocolOpenAIChat
	case "gemini":
		return appcfg.ProtocolGemini
	case "grok":
		return appcfg.ProtocolGrokResponses
	default:
		return ""
	}
}

func normalizeEndpointForProtocol(u string, proto appcfg.Protocol) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if (proto == appcfg.ProtocolOpenAIResponses || proto == appcfg.ProtocolOpenAIChat || proto == appcfg.ProtocolGrokResponses) &&
		!strings.HasSuffix(strings.ToLower(u), "/v1") {
		return u + "/v1"
	}
	return u
}

func queryOpenRouterBalance(ctx context.Context, apiKey string, client *http.Client) BalanceInfo {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openrouter.ai/api/v1/credits", nil)
	if err != nil {
		return BalanceInfo{}
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return BalanceInfo{}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return BalanceInfo{Supported: true, Valid: false, InvalidReason: "unauthorized", Currency: "USD", Adapter: relaydir.AdapterOpenRouter}
	}
	if resp.StatusCode != http.StatusOK {
		return BalanceInfo{}
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return BalanceInfo{}
	}
	data, _ := obj["data"].(map[string]any)
	if data == nil {
		return BalanceInfo{}
	}
	total := parseFlexFloat(data["total_credits"])
	used := parseFlexFloat(data["total_usage"])
	rem := total - used
	if rem < 0 {
		rem = 0
	}
	return BalanceInfo{
		Supported: true,
		Valid:     true,
		Currency:  "USD",
		Total:     total,
		Used:      used,
		Remaining: rem,
		Adapter:   relaydir.AdapterOpenRouter,
	}
}

func queryDeepSeekBalance(ctx context.Context, apiKey string, client *http.Client) BalanceInfo {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.deepseek.com/user/balance", nil)
	if err != nil {
		return BalanceInfo{}
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return BalanceInfo{}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return BalanceInfo{Supported: true, Valid: false, InvalidReason: "unauthorized", Currency: "CNY", Adapter: relaydir.AdapterDeepSeek}
	}
	if resp.StatusCode != http.StatusOK {
		return BalanceInfo{}
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return BalanceInfo{}
	}
	avail, _ := obj["is_available"].(bool)
	var rem float64
	currency := "CNY"
	if infos, ok := obj["balance_infos"].([]any); ok && len(infos) > 0 {
		if first, ok := infos[0].(map[string]any); ok {
			rem = parseFlexFloat(first["total_balance"])
			if c := asStr(first["currency"]); c != "" {
				currency = c
			}
		}
	}
	return BalanceInfo{
		Supported: true,
		Valid:     avail,
		Currency:  currency,
		Remaining: rem,
		Total:     rem,
		Adapter:   relaydir.AdapterDeepSeek,
	}
}

func querySiliconFlowBalance(ctx context.Context, baseURL, apiKey string, client *http.Client) BalanceInfo {
	host := "https://api.siliconflow.cn"
	if strings.Contains(strings.ToLower(baseURL), "siliconflow.com") {
		host = "https://api.siliconflow.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, host+"/v1/user/info", nil)
	if err != nil {
		return BalanceInfo{}
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return BalanceInfo{}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return BalanceInfo{Supported: true, Valid: false, InvalidReason: "unauthorized", Currency: "CNY", Adapter: relaydir.AdapterSiliconFlow}
	}
	if resp.StatusCode != http.StatusOK {
		return BalanceInfo{}
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return BalanceInfo{}
	}
	data, _ := obj["data"].(map[string]any)
	if data == nil {
		return BalanceInfo{}
	}
	rem := parseFlexFloat(data["totalBalance"])
	if rem == 0 {
		rem = parseFlexFloat(data["balance"])
	}
	return BalanceInfo{
		Supported: true,
		Valid:     true,
		Currency:  "CNY",
		Remaining: rem,
		Total:     rem,
		Adapter:   relaydir.AdapterSiliconFlow,
	}
}

const (
	// newAPIQuotaPerUSD 对齐 New-API / One-API 默认额度换算系数（500000 quota = $1 USD）
	newAPIQuotaPerUSD = 500000.0
	// newAPIUnlimitedThreshold 对齐 New-API billing subscription 无限额度标记阈值
	newAPIUnlimitedThreshold = 100000000.0
)

func queryNewAPIBalance(ctx context.Context, baseURL, apiKey string, client *http.Client) BalanceInfo {
	u, err := parseCleanHTTPURL(baseURL)
	if err != nil {
		return BalanceInfo{}
	}
	origin := u.Scheme + "://" + u.Host
	return queryOpenAIBillingAndUserSelf(ctx, origin, apiKey, relaydir.AdapterNewAPI, client)
}

func querySub2APIBalance(ctx context.Context, baseURL, apiKey string, client *http.Client) BalanceInfo {
	u, err := parseCleanHTTPURL(baseURL)
	if err != nil {
		return BalanceInfo{}
	}
	origin := u.Scheme + "://" + u.Host

	// 1. 优先尝试 Sub2API 官方 /v1/usage 端点（返回 quota_limited / unrestricted 余额与订阅信息）
	sawAuthErr := false
	bal, ok, status, deadHost := querySub2APIUsageEndpoint(ctx, origin, apiKey, client)
	if ok {
		return bal
	}
	if deadHost {
		return BalanceInfo{}
	}
	if status == http.StatusUnauthorized {
		return BalanceInfo{
			Supported:     true,
			Valid:         false,
			InvalidReason: "unauthorized",
			Currency:      "USD",
			Adapter:       relaydir.AdapterSub2API,
		}
	}
	if status == http.StatusForbidden {
		sawAuthErr = true
	}

	// 2. 兼容探测标准 /v1/dashboard/billing/subscription + usage 与 /api/user/self
	if bal := queryOpenAIBillingAndUserSelf(ctx, origin, apiKey, relaydir.AdapterSub2API, client); bal.Supported {
		return bal
	}
	if sawAuthErr {
		return BalanceInfo{
			Supported:     true,
			Valid:         false,
			InvalidReason: "unauthorized",
			Currency:      "USD",
			Adapter:       relaydir.AdapterSub2API,
		}
	}
	return BalanceInfo{}
}

func querySub2APIUsageEndpoint(ctx context.Context, origin, apiKey string, client *http.Client) (BalanceInfo, bool, int, bool) {
	status, body, err := fetchAdapterJSON(ctx, origin+"/v1/usage", apiKey, client)
	if err != nil {
		return BalanceInfo{}, false, 0, isTransportDeadHostError(err)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return BalanceInfo{}, false, status, false
	}
	if status != http.StatusOK {
		return BalanceInfo{}, false, status, false
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return BalanceInfo{}, false, status, false
	}
	if _, hasErr := obj["error"]; hasErr {
		return BalanceInfo{}, false, status, false
	}

	currency := firstNonEmptyStr(asStr(obj["unit"]), "USD")
	isValid := true
	if v, ok := obj["isValid"].(bool); ok {
		isValid = v
	}
	statusStr := strings.ToLower(asStr(obj["status"]))
	reason := ""
	if !isValid {
		reason = firstNonEmptyStr(statusStr, "invalid")
	}
	expireAt := asStr(obj["expires_at"])

	// quota_limited 模式：携带 quota.{limit, used, remaining}
	if q, ok := obj["quota"].(map[string]any); ok && q != nil {
		total := parseFlexFloat(q["limit"])
		used := parseFlexFloat(q["used"])
		rem := parseFlexFloat(q["remaining"])
		if _, hasRem := q["remaining"]; !hasRem {
			rem = total - used
			if rem < 0 {
				rem = 0
			}
		}
		if cur := asStr(q["unit"]); cur != "" {
			currency = cur
		}
		if isValid && total > 0 && rem < 0.0001 {
			isValid = false
			reason = "exhausted"
		}
		return BalanceInfo{
			Supported:     true,
			Valid:         isValid,
			InvalidReason: reason,
			Currency:      currency,
			Total:         total,
			Used:          used,
			Remaining:     rem,
			ExpireAt:      expireAt,
			Adapter:       relaydir.AdapterSub2API,
		}, true, status, false
	}

	// unrestricted 订阅或钱包余额模式
	_, hasRem := obj["remaining"]
	_, hasBal := obj["balance"]
	if !hasRem && !hasBal {
		return BalanceInfo{}, false, status, false
	}
	rem := parseFlexFloat(obj["remaining"])
	if !hasRem {
		rem = parseFlexFloat(obj["balance"])
	}
	unlimited := rem < 0
	var total, used float64
	if sub, ok := obj["subscription"].(map[string]any); ok && sub != nil {
		if expireAt == "" {
			expireAt = asStr(sub["expires_at"])
		}
		if ml := parseFlexFloat(sub["monthly_limit_usd"]); ml > 0 {
			total = ml
			used = parseFlexFloat(sub["monthly_usage_usd"])
		} else if wl := parseFlexFloat(sub["weekly_limit_usd"]); wl > 0 {
			total = wl
			used = parseFlexFloat(sub["weekly_usage_usd"])
		} else if dl := parseFlexFloat(sub["daily_limit_usd"]); dl > 0 {
			total = dl
			used = parseFlexFloat(sub["daily_usage_usd"])
		}
	}
	if unlimited {
		rem = 0
	} else if total == 0 {
		total = rem + used
	}
	if isValid && !unlimited && total > 0 && rem < 0.0001 {
		isValid = false
		reason = "exhausted"
	}
	return BalanceInfo{
		Supported:     true,
		Valid:         isValid,
		InvalidReason: reason,
		Currency:      currency,
		Total:         total,
		Used:          used,
		Remaining:     rem,
		Unlimited:     unlimited,
		ExpireAt:      expireAt,
		Adapter:       relaydir.AdapterSub2API,
	}, true, status, false
}

type adapterJSONResult struct {
	status int
	body   []byte
	err    error
}

type parsedBillingSubscription struct {
	hardLimit float64
	unlimited bool
	expireAt  string
	expired   bool
	authErr   bool
	ok        bool
}

func parseBillingSubscription(body []byte) parsedBillingSubscription {
	var subObj map[string]any
	if err := json.Unmarshal(body, &subObj); err != nil || subObj == nil {
		return parsedBillingSubscription{}
	}
	if errObj, hasErr := subObj["error"]; hasErr && errObj != nil {
		return parsedBillingSubscription{authErr: isBillingAuthError(errObj)}
	}
	_, hasHard := subObj["hard_limit_usd"]
	_, hasSoft := subObj["soft_limit_usd"]
	_, hasSysHard := subObj["system_hard_limit_usd"]
	if !hasHard && !hasSoft && !hasSysHard {
		return parsedBillingSubscription{}
	}

	hardLimit := parseFlexFloat(subObj["hard_limit_usd"])
	if hardLimit == 0 {
		hardLimit = parseFlexFloat(subObj["soft_limit_usd"])
	}
	if hardLimit == 0 {
		hardLimit = parseFlexFloat(subObj["system_hard_limit_usd"])
	}
	unlimited := hardLimit >= newAPIUnlimitedThreshold || hardLimit < 0

	expireAt := ""
	expired := false
	if ts := int64(parseFlexFloat(subObj["access_until"])); ts > 0 {
		expTime := time.Unix(ts, 0).UTC()
		expireAt = expTime.Format(time.RFC3339)
		if expTime.Before(time.Now()) {
			expired = true
		}
	}
	return parsedBillingSubscription{
		hardLimit: hardLimit,
		unlimited: unlimited,
		expireAt:  expireAt,
		expired:   expired,
		ok:        true,
	}
}

func buildBillingBalanceInfo(sub parsedBillingSubscription, usedUSD float64, adapter relaydir.AdapterKind) BalanceInfo {
	var total, rem float64
	if !sub.unlimited {
		total = sub.hardLimit
		rem = total - usedUSD
		if rem < 0 {
			rem = 0
		}
	}
	valid := !sub.expired
	reason := ""
	if sub.expired {
		reason = "expired"
	} else if !sub.unlimited && total > 0 && rem < 0.0001 {
		valid = false
		reason = "exhausted"
	}
	return BalanceInfo{
		Supported:     true,
		Valid:         valid,
		InvalidReason: reason,
		Currency:      "USD",
		Total:         total,
		Used:          usedUSD,
		Remaining:     rem,
		Unlimited:     sub.unlimited,
		ExpireAt:      sub.expireAt,
		Adapter:       adapter,
	}
}

func parseBillingUsageUSD(body []byte) (float64, bool) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return 0, false
	}
	if _, hasTotal := obj["total_usage"]; !hasTotal {
		return 0, false
	}
	cents := parseFlexFloat(obj["total_usage"])
	if cents < 0 {
		return 0, true
	}
	return cents / 100.0, true
}

func billingUsageQuery() string {
	now := time.Now().UTC()
	return fmt.Sprintf("?start_date=%s&end_date=%s",
		now.AddDate(0, 0, -90).Format("2006-01-02"),
		now.AddDate(0, 0, 1).Format("2006-01-02"),
	)
}

func unauthorizedBalanceInfo(adapter relaydir.AdapterKind) BalanceInfo {
	return BalanceInfo{
		Supported:     true,
		Valid:         false,
		InvalidReason: "unauthorized",
		Currency:      "USD",
		Adapter:       adapter,
	}
}

// queryOpenAIBillingAndUserSelf 并发探测独立只读计费端点，并在传输层不可达或 401 时立即短路次级探测，
// 同时严格保持 /v1/dashboard/billing/subscription -> /dashboard/billing/subscription -> /api/user/self 回退优先级。
func queryOpenAIBillingAndUserSelf(ctx context.Context, origin, apiKey string, adapter relaydir.AdapterKind, client *http.Client) BalanceInfo {
	if ctx.Err() != nil {
		return BalanceInfo{}
	}
	sawAuthErr := false
	usageQuery := billingUsageQuery()

	// Stage 1: 并发探测首选 /v1/dashboard/billing/subscription 与 /v1/dashboard/billing/usage（读多写零，1 RTT 完成）
	stageCtx, stageCancel := context.WithCancel(ctx)
	defer stageCancel()

	var (
		sub1Res   adapterJSONResult
		usage1Res adapterJSONResult
		wg1       sync.WaitGroup
	)
	wg1.Add(2)
	go func() {
		defer wg1.Done()
		st, body, err := fetchAdapterJSON(stageCtx, origin+"/v1/dashboard/billing/subscription", apiKey, client)
		sub1Res = adapterJSONResult{status: st, body: body, err: err}
		if err != nil {
			if isTransportDeadHostError(err) {
				stageCancel()
			}
			return
		}
		if st == http.StatusUnauthorized {
			stageCancel()
		} else if st == http.StatusOK {
			if parsed := parseBillingSubscription(body); parsed.authErr {
				stageCancel()
			}
		}
	}()
	go func() {
		defer wg1.Done()
		st, body, err := fetchAdapterJSON(stageCtx, origin+"/v1/dashboard/billing/usage"+usageQuery, apiKey, client)
		usage1Res = adapterJSONResult{status: st, body: body, err: err}
	}()
	wg1.Wait()

	resolveUsedUSD := func() float64 {
		if usage1Res.err == nil && usage1Res.status == http.StatusOK {
			if usd, ok := parseBillingUsageUSD(usage1Res.body); ok {
				return usd
			}
		}
		if usage1Res.err != nil && isTransportDeadHostError(usage1Res.err) {
			return 0
		}
		if usage1Res.status == http.StatusUnauthorized {
			return 0
		}
		if usage1Res.status == http.StatusNotFound || usage1Res.status == http.StatusMethodNotAllowed || usage1Res.status == 0 {
			return queryOpenAIBillingUsageFallback(ctx, origin, usageQuery, apiKey, client)
		}
		return 0
	}

	if sub1Res.err != nil {
		if isTransportDeadHostError(sub1Res.err) || ctx.Err() != nil {
			return BalanceInfo{}
		}
	} else {
		switch sub1Res.status {
		case http.StatusUnauthorized:
			return unauthorizedBalanceInfo(adapter)
		case http.StatusForbidden:
			sawAuthErr = true
		case http.StatusOK:
			parsed := parseBillingSubscription(sub1Res.body)
			if parsed.authErr {
				return unauthorizedBalanceInfo(adapter)
			}
			if parsed.ok {
				return buildBillingBalanceInfo(parsed, resolveUsedUSD(), adapter)
			}
		}
	}

	if ctx.Err() != nil {
		return BalanceInfo{}
	}

	// Stage 2: 并发探测非 /v1 兼容订阅端点与 /api/user/self（保留严格回退顺序）
	var (
		sub2Res     adapterJSONResult
		selfRes     adapterJSONResult
		probedSub2  bool
		wg2         sync.WaitGroup
	)
	if !sawAuthErr {
		probedSub2 = true
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			st, body, err := fetchAdapterJSON(ctx, origin+"/dashboard/billing/subscription", apiKey, client)
			sub2Res = adapterJSONResult{status: st, body: body, err: err}
		}()
	}
	wg2.Add(1)
	go func() {
		defer wg2.Done()
		st, body, err := fetchAdapterJSON(ctx, origin+"/api/user/self", apiKey, client)
		selfRes = adapterJSONResult{status: st, body: body, err: err}
	}()
	wg2.Wait()

	if probedSub2 {
		if sub2Res.err != nil && isTransportDeadHostError(sub2Res.err) {
			return BalanceInfo{}
		}
		if sub2Res.err == nil {
			switch sub2Res.status {
			case http.StatusUnauthorized:
				return unauthorizedBalanceInfo(adapter)
			case http.StatusForbidden:
				sawAuthErr = true
			case http.StatusOK:
				parsed := parseBillingSubscription(sub2Res.body)
				if parsed.authErr {
					return unauthorizedBalanceInfo(adapter)
				}
				if parsed.ok {
					return buildBillingBalanceInfo(parsed, resolveUsedUSD(), adapter)
				}
			}
		}
	}

	if selfRes.err == nil {
		if selfRes.status == http.StatusUnauthorized || selfRes.status == http.StatusForbidden {
			sawAuthErr = true
		} else if selfRes.status == http.StatusOK {
			if bal, ok := parseUserSelfBalance(selfRes.body, adapter); ok {
				return bal
			}
		}
	}

	if sawAuthErr {
		return unauthorizedBalanceInfo(adapter)
	}
	return BalanceInfo{}
}

func queryOpenAIBillingUsageFallback(ctx context.Context, origin, usageQuery, apiKey string, client *http.Client) float64 {
	if ctx.Err() != nil {
		return 0
	}
	status, body, err := fetchAdapterJSON(ctx, origin+"/dashboard/billing/usage"+usageQuery, apiKey, client)
	if err != nil || status != http.StatusOK {
		return 0
	}
	usd, _ := parseBillingUsageUSD(body)
	return usd
}

func parseUserSelfBalance(body []byte, adapter relaydir.AdapterKind) (BalanceInfo, bool) {
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil || root == nil {
		return BalanceInfo{}, false
	}
	if okFlag, exists := root["success"].(bool); exists && !okFlag {
		return BalanceInfo{}, false
	}
	data, ok := root["data"].(map[string]any)
	if !ok || data == nil {
		data = root
	}

	_, hasBalance := data["balance"]
	_, hasRemBalance := data["remaining_balance"]
	_, hasTotalBalance := data["total_balance"]
	_, hasQuota := data["quota"]
	_, hasUsedQuota := data["used_quota"]
	if !hasBalance && !hasRemBalance && !hasTotalBalance && !hasQuota && !hasUsedQuota {
		return BalanceInfo{}, false
	}

	var total, used, rem float64
	if hasBalance || hasRemBalance || hasTotalBalance {
		if hasRemBalance {
			rem = parseFlexFloat(data["remaining_balance"])
		} else {
			rem = parseFlexFloat(data["balance"])
		}
		used = parseFlexFloat(data["used_balance"])
		if used == 0 {
			used = parseFlexFloat(data["total_used"])
		}
		total = parseFlexFloat(data["total_balance"])
		if total == 0 {
			total = rem + used
		}
	} else {
		// New-API /api/user/self: quota 为当前剩余额度，used_quota 为已用额度（500000 = $1 USD）
		rem = parseFlexFloat(data["quota"]) / newAPIQuotaPerUSD
		used = parseFlexFloat(data["used_quota"]) / newAPIQuotaPerUSD
		total = rem + used
	}
	if rem < 0 {
		rem = 0
	}
	if used < 0 {
		used = 0
	}
	if total < rem {
		total = rem
	}

	valid := true
	reason := ""
	switch st := data["status"].(type) {
	case float64:
		if int(st) == 2 {
			valid = false
			reason = "disabled"
		}
	case string:
		low := strings.ToLower(strings.TrimSpace(st))
		if low == "disabled" || low == "inactive" || low == "banned" {
			valid = false
			reason = low
		}
	}
	if valid && total > 0 && rem < 0.0001 {
		valid = false
		reason = "exhausted"
	}

	return BalanceInfo{
		Supported:     true,
		Valid:         valid,
		InvalidReason: reason,
		Currency:      "USD",
		Total:         total,
		Used:          used,
		Remaining:     rem,
		Adapter:       adapter,
	}, true
}

func fetchAdapterJSON(ctx context.Context, rawURL, apiKey string, client *http.Client) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "AgentDeck-KeyInspect/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if rerr != nil {
		return resp.StatusCode, nil, rerr
	}
	return resp.StatusCode, body, nil
}

func isBillingAuthError(errObj any) bool {
	s := strings.ToLower(fmt.Sprint(errObj))
	return strings.Contains(s, "unauthorized") ||
		strings.Contains(s, "invalid_api_key") ||
		strings.Contains(s, "invalid token") ||
		strings.Contains(s, "无效") ||
		strings.Contains(s, "401")
}

func parseFlexFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err == nil {
			return f
		}
	}
	return 0
}

func firstNonEmptyStr(vals ...string) string {
	for _, s := range vals {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}
