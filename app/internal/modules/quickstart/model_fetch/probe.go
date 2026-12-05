package modelfetch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"agent_deck/internal/core/config"
)

// ProbeConnection 使用选定协议与模型发起真实极简推理探活请求（1 token），端到端验证 API Key 鉴权、协议路径与模型可用性
func ProbeConnection(ctx context.Context, req FetchRequest) ProbeResult {
	start := time.Now()
	baseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)
	if baseURL == "" {
		return ProbeResult{OK: false, Category: ProbeNetwork, ErrorCode: string(ProbeNetwork), Detail: "base URL is required"}
	}
	if apiKey == "" && !isLocalLoopbackURL(baseURL) {
		return ProbeResult{OK: false, Category: ProbeAuth, StatusCode: http.StatusUnauthorized, ErrorCode: string(ProbeAuth), Detail: "API key is required"}
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model, _ = defaultFallbackModels(req.Protocol)
	}

	endpoint, payload, err := buildInferenceProbeRequest(baseURL, req.Protocol, model)
	if err != nil {
		return ProbeResult{
			OK:        false,
			Category:  ProbeNetwork,
			ErrorCode: string(ProbeNetwork),
			Detail:    redactSecret(err.Error(), apiKey),
		}
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultFetchTimeout
	}
	client := safeAPIClient(req.Client, timeout)
	authStyles := authStylesForProtocol(req.Protocol, apiKey)

	var lastResult ProbeResult
	for _, authStyle := range authStyles {
		httpReq, rerr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if rerr != nil {
			return ProbeResult{OK: false, Category: ProbeNetwork, ErrorCode: string(ProbeNetwork), Detail: redactSecret(rerr.Error(), apiKey)}
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "application/json, text/event-stream")
		httpReq.Header.Set("User-Agent", "AgentDeck-Probe/1.0")
		if req.Protocol == appcfg.ProtocolAnthropicMessages {
			httpReq.Header.Set("anthropic-version", "2023-06-01")
		}
		switch authStyle {
		case authBearer:
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		case authAnthropicKey:
			httpReq.Header.Set("x-api-key", apiKey)
		case authGoogleKey:
			httpReq.Header.Set("x-goog-api-key", apiKey)
		}
		for k, v := range req.CustomHeaders {
			if tk := strings.TrimSpace(k); tk != "" {
				httpReq.Header.Set(tk, v)
			}
		}

		resp, derr := client.Do(httpReq)
		elapsed := int(time.Since(start).Milliseconds())
		if derr != nil {
			msg := redactSecret(derr.Error(), apiKey)
			cat, code := classifyProbeError(msg)
			return ProbeResult{
				OK:         false,
				StatusCode: code,
				LatencyMs:  elapsed,
				Category:   cat,
				UsedURL:    endpoint,
				Detail:     msg,
				ErrorCode:  string(cat),
			}
		}
		const maxProbeBody = 256 * 1024
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProbeBody+1))
		_ = resp.Body.Close()
		elapsed = int(time.Since(start).Milliseconds())
		if readErr == nil && len(body) > maxProbeBody {
			readErr = fmt.Errorf("inference response exceeds size limit")
		}
		if readErr != nil {
			return ProbeResult{StatusCode: resp.StatusCode, LatencyMs: elapsed, Category: ProbeNetwork, UsedURL: endpoint, Detail: redactSecret(readErr.Error(), apiKey), ErrorCode: string(ProbeNetwork)}
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := validateInferenceProbeResponse(req.Protocol, resp.Header.Get("Content-Type"), body); err != nil {
				msg := truncateSnippet(redactSecret(err.Error(), apiKey), maxErrorBodyLen)
				category, _ := classifyProbeError(msg)
				return ProbeResult{StatusCode: resp.StatusCode, LatencyMs: elapsed, Category: category, UsedURL: endpoint, Detail: msg, ErrorCode: string(category)}
			}
			return ProbeResult{OK: true, StatusCode: resp.StatusCode, LatencyMs: elapsed, Category: ProbeOK, UsedURL: endpoint}
		}

		snippet := truncateSnippet(redactSecret(string(body), apiKey), maxErrorBodyLen)
		msg := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, snippet)
		cat, code := classifyProbeStatus(resp.StatusCode, msg)
		lastResult = ProbeResult{
			OK:         false,
			StatusCode: code,
			LatencyMs:  elapsed,
			Category:   cat,
			UsedURL:    endpoint,
			Detail:     msg,
			ErrorCode:  string(cat),
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			continue
		}
		return lastResult
	}
	return lastResult
}

func validateInferenceProbeResponse(proto appcfg.Protocol, contentType string, body []byte) error {
	if looksLikeHTMLPage(contentType, body) {
		return fmt.Errorf("endpoint returned HTML instead of inference response")
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return fmt.Errorf("empty inference response")
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") || bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:")) || bytes.HasPrefix(trimmed, []byte(":")) {
		return validateInferenceProbeStream(proto, body)
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return fmt.Errorf("invalid inference JSON: %w", err)
	}
	return validateInferenceProbeObject(proto, obj)
}

func inferenceProbeError(obj map[string]any) error {
	if e, ok := obj["error"]; ok && e != nil {
		raw, _ := json.Marshal(e)
		return fmt.Errorf("inference error: %s", raw)
	}
	switch asStr(obj["type"]) {
	case "error", "response.failed", "response.error":
		raw, _ := json.Marshal(obj)
		return fmt.Errorf("inference error: %s", raw)
	}
	switch asStr(obj["status"]) {
	case "failed", "cancelled", "queued", "in_progress":
		return fmt.Errorf("inference did not complete: %s", asStr(obj["status"]))
	}
	return nil
}

func validateInferenceProbeObject(proto appcfg.Protocol, obj map[string]any) error {
	if err := inferenceProbeError(obj); err != nil {
		return err
	}
	switch proto {
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		_, ok := obj["output"].([]any)
		if ok && asStr(obj["id"]) != "" {
			return nil
		}
	case appcfg.ProtocolAnthropicMessages:
		_, ok := obj["content"].([]any)
		if ok && asStr(obj["type"]) == "message" && asStr(obj["role"]) == "assistant" {
			return nil
		}
	case appcfg.ProtocolGemini:
		if candidates, ok := obj["candidates"].([]any); ok && len(candidates) > 0 {
			for _, item := range candidates {
				if c, ok := item.(map[string]any); ok {
					if content, ok := c["content"].(map[string]any); ok {
						if parts, ok := content["parts"].([]any); ok && len(parts) > 0 {
							return nil
						}
					}
					if asStr(c["finishReason"]) == "MAX_TOKENS" {
						return nil
					}
				}
			}
		}
	default:
		if choices, ok := obj["choices"].([]any); ok && len(choices) > 0 {
			for _, item := range choices {
				if c, ok := item.(map[string]any); ok {
					if m, ok := c["message"].(map[string]any); ok && asStr(m["role"]) == "assistant" {
						return nil
					}
				}
			}
		}
	}
	return fmt.Errorf("response does not contain a valid %s inference result", proto)
}

func validateInferenceProbeStream(proto appcfg.Protocol, body []byte) error {
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 4096), 256*1024+1)
	var data []string
	event := ""
	seenContent, complete := false, false
	dispatch := func() error {
		payload := strings.Join(data, "\n")
		kind := event
		event = ""
		data = nil
		if payload == "" {
			return nil
		}
		if payload == "[DONE]" {
			if (proto == appcfg.ProtocolOpenAIChat || proto == "") && seenContent {
				complete = true
				return nil
			}
			return fmt.Errorf("incomplete inference stream")
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(payload), &obj); err != nil {
			return fmt.Errorf("invalid inference stream JSON: %w", err)
		}
		if err := inferenceProbeError(obj); err != nil {
			return err
		}
		if t := asStr(obj["type"]); t != "" {
			kind = t
		}
		if kind == "error" {
			return fmt.Errorf("inference stream error: %s", payload)
		}
		switch proto {
		case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
			if kind == "response.completed" || kind == "response.incomplete" {
				response, _ := obj["response"].(map[string]any)
				if err := validateInferenceProbeObject(proto, response); err != nil {
					return err
				}
				complete = true
			}
		case appcfg.ProtocolAnthropicMessages:
			if kind == "message_start" {
				m, _ := obj["message"].(map[string]any)
				if err := validateInferenceProbeObject(proto, m); err != nil {
					return err
				}
				seenContent = true
			}
			if kind == "message_stop" && seenContent {
				complete = true
			}
		case appcfg.ProtocolGemini:
			if err := validateInferenceProbeObject(proto, obj); err != nil {
				return err
			}
			seenContent = true
			if cs, ok := obj["candidates"].([]any); ok {
				for _, item := range cs {
					if c, ok := item.(map[string]any); ok && asStr(c["finishReason"]) != "" {
						complete = true
					}
				}
			}
		default:
			if cs, ok := obj["choices"].([]any); ok {
				for _, item := range cs {
					if c, ok := item.(map[string]any); ok {
						if _, ok := c["delta"].(map[string]any); ok {
							seenContent = true
						}
						if asStr(c["finish_reason"]) != "" && seenContent {
							complete = true
						}
					}
				}
			}
		}
		return nil
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := dispatch(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !complete || len(data) > 0 || event != "" {
		return fmt.Errorf("incomplete inference stream")
	}
	return nil
}

func buildInferenceProbeRequest(baseURL string, proto appcfg.Protocol, model string) (string, []byte, error) {
	u, err := parseCleanHTTPURL(baseURL)
	if err != nil {
		return "", nil, err
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	lowPath := strings.ToLower(cleanPath)

	makeURL := func(path string) string {
		cp := *u
		cp.Path = path
		cp.RawPath = ""
		cp.Fragment = ""
		return cp.String()
	}
	ensureV1Path := func(p string) string {
		lp := strings.ToLower(p)
		if strings.HasSuffix(lp, "/v1") || strings.HasSuffix(lp, "/v2") || strings.HasSuffix(lp, "/v3") || strings.HasSuffix(lp, "/v4") || strings.HasSuffix(lp, "/backend-api/codex") || strings.HasSuffix(lp, "/v1beta/openai") {
			return p
		}
		return p + "/v1"
	}

	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		p := cleanPath
		if strings.HasSuffix(lowPath, "/v1/messages") {
			// keep as-is
		} else if strings.HasSuffix(lowPath, "/v1") {
			p = cleanPath + "/messages"
		} else {
			p = cleanPath + "/v1/messages"
		}
		body, _ := json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": 1,
			"messages":   []map[string]string{{"role": "user", "content": "hi"}},
		})
		return makeURL(p), body, nil

	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		p := cleanPath
		if !strings.HasSuffix(lowPath, "/responses") {
			p = ensureV1Path(cleanPath) + "/responses"
		}
		body, _ := json.Marshal(map[string]any{
			"model":             model,
			"input":             "hi",
			"max_output_tokens": 16,
			"store":             false,
		})
		return makeURL(p), body, nil

	case appcfg.ProtocolGemini:
		p := cleanPath
		for _, suf := range []string{"/v1beta/openai", "/v1beta", "/v1alpha", "/v1"} {
			if strings.HasSuffix(strings.ToLower(p), suf) {
				p = p[:len(p)-len(suf)]
				break
			}
		}
		cleanModel := strings.TrimPrefix(model, "models/")
		p = p + "/v1beta/models/" + cleanModel + ":generateContent"
		body, _ := json.Marshal(map[string]any{
			"contents":         []map[string]any{{"parts": []map[string]string{{"text": "hi"}}}},
			"generationConfig": map[string]any{"maxOutputTokens": 1},
		})
		return makeURL(p), body, nil

	default: // OpenAI Chat Completions
		p := cleanPath
		if !strings.HasSuffix(lowPath, "/chat/completions") {
			p = ensureV1Path(cleanPath) + "/chat/completions"
		}
		payload := map[string]any{
			"model":    model,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		}
		if usesMaxCompletionTokens(model) {
			payload["max_completion_tokens"] = 16
		} else {
			payload["max_tokens"] = 1
		}
		body, _ := json.Marshal(payload)
		return makeURL(p), body, nil
	}
}

// isLocalLoopbackURL 判断目标地址是否为本机环回或本地开发节点（允许免 APIKey 探活与拉取模型）
func isLocalLoopbackURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return false
	}
	switch host {
	case "localhost", "127.0.0.1", "::1", "host.docker.internal":
		return true
	}
	if strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// usesMaxCompletionTokens 判断 OpenAI Chat 推理模型是否要求使用 max_completion_tokens 而非 max_tokens
func usesMaxCompletionTokens(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 && idx < len(name)-1 {
		name = name[idx+1:]
	}
	if strings.HasPrefix(name, "gpt-5") || strings.HasPrefix(name, "gpt-6") {
		return true
	}
	for _, prefix := range []string{"o1", "o3", "o4"} {
		if name == prefix || strings.HasPrefix(name, prefix+"-") || strings.HasPrefix(name, prefix+".") {
			return true
		}
	}
	return false
}

func looksLikeHTMLPage(contentType string, body []byte) bool {
	if strings.Contains(strings.ToLower(contentType), "text/html") {
		return true
	}
	trimmed := strings.ToLower(strings.TrimSpace(string(body)))
	return strings.HasPrefix(trimmed, "<!doctype html") || strings.HasPrefix(trimmed, "<html")
}

func classifyProbeStatus(status int, msg string) (ProbeCategory, int) {
	low := strings.ToLower(msg)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		if strings.Contains(low, "insufficient") || strings.Contains(low, "quota") || strings.Contains(low, "balance") {
			return ProbeQuota, status
		}
		return ProbeAuth, status
	case status == http.StatusPaymentRequired:
		return ProbeQuota, status
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return ProbeNotFound, status
	case status == http.StatusTooManyRequests || status == 529:
		if strings.Contains(low, "insufficient_quota") || strings.Contains(low, "exceeded your current quota") {
			return ProbeQuota, status
		}
		return ProbeRateLimit, status
	case status >= 500:
		return ProbeServerError, status
	default:
		if strings.Contains(low, "insufficient") || strings.Contains(low, "quota") || strings.Contains(low, "balance") {
			return ProbeQuota, status
		}
		if strings.Contains(low, "model_not_found") || strings.Contains(low, "does not exist") {
			return ProbeNotFound, status
		}
		if strings.Contains(low, "invalid_api_key") || strings.Contains(low, "unauthorized") {
			return ProbeAuth, status
		}
		return ProbeNetwork, status
	}
}

func classifyProbeError(msg string) (ProbeCategory, int) {
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "http 401") || strings.Contains(low, "invalid_api_key") || strings.Contains(low, "unauthorized"):
		return ProbeAuth, http.StatusUnauthorized
	case strings.Contains(low, "http 402") || strings.Contains(low, "insufficient") || strings.Contains(low, "quota") || strings.Contains(low, "balance"):
		return ProbeQuota, http.StatusPaymentRequired
	case strings.Contains(low, "http 403") || strings.Contains(low, "forbidden"):
		return ProbeAuth, http.StatusForbidden
	case strings.Contains(low, "http 404") || strings.Contains(low, "http 405"):
		return ProbeNotFound, http.StatusNotFound
	case strings.Contains(low, "http 429") || strings.Contains(low, "http 529") || strings.Contains(low, "rate limit"):
		return ProbeRateLimit, http.StatusTooManyRequests
	case strings.Contains(low, "http 5"):
		return ProbeServerError, http.StatusBadGateway
	default:
		return ProbeNetwork, 0
	}
}

// DefaultProbeProtocol 按 Agent ID 返回推荐探测协议
func DefaultProbeProtocol(agentID string) appcfg.Protocol {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude", "claude_desktop", "vscode_claude", "mcode", "universal":
		return appcfg.ProtocolAnthropicMessages
	case "codex", "codex_desktop":
		return appcfg.ProtocolOpenAIResponses
	case "gemini", "antigravity":
		return appcfg.ProtocolGemini
	case "grokbuild":
		return appcfg.ProtocolGrokResponses
	default:
		return appcfg.ProtocolOpenAIChat
	}
}
