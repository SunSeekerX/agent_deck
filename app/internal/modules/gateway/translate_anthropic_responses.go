package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	// responsesEncryptedSigPrefix 标记来源于 OpenAI Responses encrypted_content 的跨协议思考签名，
	// 防止将 Anthropic 原生 cryptographic signature 误传给 OpenAI Responses 或反之。
	responsesEncryptedSigPrefix = "rs_enc:"
	// anthropicNativeSigPrefix 标记来源于 Anthropic 原生 thinking.signature 的跨协议思考签名。
	anthropicNativeSigPrefix = "anth_sig:"
	// responsesCustomToolIDMarker 无状态标记来源于 OpenAI Responses custom_tool_call 的 tool_use.id，
	// 彻底消除进程全局缓存造成的跨会话污染、512 条淘汰与重启丢失；超长 ID 由持久 ToolCallStore 缩短并可逆还原。
	responsesCustomToolIDMarker = "__adk_ct__"
	responsesFunctionEscape     = "__adk_fn__"
)

func encodeResponsesCustomCallID(callID string) string {
	return callID + responsesCustomToolIDMarker
}

func encodeResponsesFunctionID(id string) string {
	if strings.HasSuffix(id, responsesCustomToolIDMarker) || strings.HasSuffix(id, responsesFunctionEscape) {
		return id + responsesFunctionEscape
	}
	return id
}

func decodeResponsesCustomCallID(callID string) (string, bool) {
	if orig, ok := strings.CutSuffix(callID, responsesFunctionEscape); ok {
		return orig, false
	}
	if strings.HasSuffix(callID, responsesCustomToolIDMarker) {
		if orig := strings.TrimSuffix(callID, responsesCustomToolIDMarker); orig != "" {
			return orig, true
		}
	}
	return callID, false
}

// convertAnthropicWebSearchToResponses 按 OpenAI Responses 官方 web_search 规范转换 Claude 联网搜索工具。
// 若原始工具设置了 OpenAI Responses 无法等价表达的限制（blocked_domains 或 max_uses），必须安全跳过而非扩大权限。
func convertAnthropicWebSearchToResponses(t map[string]any) (map[string]any, bool) {
	if blocked := asSlice(t["blocked_domains"]); len(blocked) > 0 {
		return nil, false
	}
	if maxUses, ok := asInt64(t["max_uses"]); ok && maxUses > 0 {
		return nil, false
	}
	ws := map[string]any{"type": "web_search"}
	if allowed := asSlice(t["allowed_domains"]); len(allowed) > 0 {
		domains := make([]string, 0, len(allowed))
		for _, item := range allowed {
			if d := strings.TrimSpace(asString(item)); d != "" {
				domains = append(domains, d)
			}
		}
		if len(domains) > 0 {
			ws["filters"] = map[string]any{"allowed_domains": domains}
		}
	}
	if loc := asMap(t["user_location"]); len(loc) > 0 {
		ul := map[string]any{}
		for _, field := range []string{"type", "city", "region", "country", "timezone"} {
			if v := strings.TrimSpace(asString(loc[field])); v != "" {
				ul[field] = v
			}
		}
		if len(ul) > 0 {
			if ul["type"] == nil {
				ul["type"] = "approximate"
			}
			ws["user_location"] = ul
		}
	}
	return ws, true
}

// AnthropicToOpenAIResponsesReq 将 Anthropic Messages 请求转换为 OpenAI/Grok Responses 请求
func AnthropicToOpenAIResponsesReq(body []byte, targetModel string, isGrok bool) ([]byte, error) {
	req, err := decodeJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Anthropic request body: %w", err)
	}

	model := strings.TrimSpace(targetModel)
	if model == "" {
		model = strings.TrimSpace(asString(req["model"]))
	}

	out := map[string]any{
		"model": model,
	}

	instructions := extractAnthropicSystemText(req["system"])
	inputItems := make([]any, 0, 8)
	conversationStarted := false

	// 收集本轮对话中确认为 OpenAI custom 工具（含 OpenAI format 定义且无 Anthropic input_schema）或历史记录的 custom_tool_call ID，
	// 避免误伤 Anthropic 标准 {"type":"custom","input_schema":{...}} 函数工具。
	customToolNames := map[string]bool{}
	for _, rawTool := range asSlice(req["tools"]) {
		if t := asMap(rawTool); t != nil &&
			strings.EqualFold(strings.TrimSpace(asString(t["type"])), "custom") &&
			asMap(t["input_schema"]) == nil && t["format"] != nil {
			if name := strings.TrimSpace(asString(t["name"])); name != "" {
				customToolNames[name] = true
			}
		}
	}
	customCallIDs := map[string]bool{}
	for _, rawMsg := range asSlice(req["messages"]) {
		msg := asMap(rawMsg)
		if msg == nil || asString(msg["role"]) != "assistant" {
			continue
		}
		for _, rawBlock := range asSlice(msg["content"]) {
			blk := asMap(rawBlock)
			if blk == nil || asString(blk["type"]) != "tool_use" {
				continue
			}
			cid := strings.TrimSpace(asString(blk["id"]))
			name := strings.TrimSpace(asString(blk["name"]))
			_, isMarkedCustom := decodeResponsesCustomCallID(cid)
			if cid != "" && (customToolNames[name] || isMarkedCustom) {
				customCallIDs[cid] = true
			}
		}
	}

	for _, rawMsg := range asSlice(req["messages"]) {
		msg := asMap(rawMsg)
		if msg == nil {
			continue
		}
		role := asString(msg["role"])
		content := msg["content"]
		switch role {
		case "system":
			sysText := extractAnthropicSystemText(content)
			if sysText == "" {
				continue
			}
			if !conversationStarted {
				if instructions == "" {
					instructions = sysText
				} else {
					instructions = instructions + "\n\n" + sysText
				}
			} else {
				inputItems = append(inputItems, map[string]any{
					"type": "message",
					"role": "user",
					"content": []any{
						map[string]any{"type": "input_text", "text": sysText},
					},
				})
			}
		case "user":
			conversationStarted = true
			inputItems = append(inputItems, convertAnthropicUserToResponsesInput(content, customCallIDs)...)
		case "assistant":
			conversationStarted = true
			inputItems = append(inputItems, convertAnthropicAssistantToResponsesInput(content, isGrok, customToolNames, customCallIDs)...)
		}
	}

	if instructions != "" {
		out["instructions"] = instructions
	}
	out["input"] = inputItems

	// OpenAI Responses 拒绝小于 16 的 max_output_tokens，低预算探测需抬至下限 16
	if maxTokens, ok := asInt64(req["max_tokens"]); ok && maxTokens > 0 {
		if maxTokens < responsesMinMaxOutputTokens {
			maxTokens = responsesMinMaxOutputTokens
		}
		out["max_output_tokens"] = maxTokens
	}

	if v, ok := req["temperature"]; ok && v != nil {
		out["temperature"] = v
	}
	if v, ok := req["top_p"]; ok && v != nil {
		out["top_p"] = v
	}
	if asBool(req["stream"]) {
		out["stream"] = true
	}

	if effort := resolveReasoningEffort(req); effort != "" && supportsReasoningEffort(model, isGrok) {
		out["reasoning"] = map[string]any{
			"effort": effort,
		}
	}

	available := map[string]string{}
	if tools := asSlice(req["tools"]); len(tools) > 0 {
		respTools := make([]any, 0, len(tools))
		for _, rawTool := range tools {
			t := asMap(rawTool)
			if t == nil {
				continue
			}
			toolType := strings.ToLower(strings.TrimSpace(asString(t["type"])))
			name := strings.TrimSpace(asString(t["name"]))
			if isAnthropicServerToolType(toolType) {
				if !isGrok && strings.HasPrefix(toolType, "web_search") {
					if ws, ok := convertAnthropicWebSearchToResponses(t); ok {
						respTools = append(respTools, ws)
						available[name] = "web_search"
						continue
					}
				}
				continue
			}
			if name == "" {
				continue
			}
			if customToolNames[name] {
				item := map[string]any{"type": "custom", "name": name, "format": t["format"]}
				if desc := asString(t["description"]); desc != "" {
					item["description"] = desc
				}
				respTools = append(respTools, item)
				available[name] = "custom"
				continue
			}
			available[name] = "function"
			schema := asMap(t["input_schema"])
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			item := map[string]any{
				"type":       "function",
				"name":       name,
				"parameters": schema,
			}
			if desc := asString(t["description"]); desc != "" {
				item["description"] = desc
			}
			respTools = append(respTools, item)
		}
		if len(respTools) > 0 {
			out["tools"] = respTools
		}
	}

	tc, err := mapAnthropicToolChoiceToResponses(req["tool_choice"], available)
	if err != nil {
		return nil, err
	}
	if tc != nil {
		out["tool_choice"] = tc
	}

	if isGrok {
		sanitizeGrokResponsesRequest(out)
	}

	return json.Marshal(out)
}

// convertAnthropicUserToResponsesInput 将 Anthropic user 消息扁平化为 Responses message 与 function_call_output / custom_tool_call_output
func convertAnthropicUserToResponsesInput(content any, customCallIDs map[string]bool) []any {
	if s, ok := content.(string); ok {
		return []any{map[string]any{
			"type": "message",
			"role": "user",
			"content": []any{
				map[string]any{"type": "input_text", "text": s},
			},
		}}
	}
	blocks := asSlice(content)
	if len(blocks) == 0 {
		return nil
	}

	items := make([]any, 0, len(blocks))
	pendingParts := make([]any, 0)
	flushUser := func() {
		if len(pendingParts) == 0 {
			return
		}
		items = append(items, map[string]any{
			"type":    "message",
			"role":    "user",
			"content": pendingParts,
		})
		pendingParts = make([]any, 0)
	}

	for _, rawBlock := range blocks {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "tool_result":
			flushUser()
			rawCallID := asString(block["tool_use_id"])
			origCallID, isMarkedCustom := decodeResponsesCustomCallID(rawCallID)
			outType := "function_call_output"
			if isMarkedCustom || customCallIDs[rawCallID] {
				outType = "custom_tool_call_output"
			}
			items = append(items, map[string]any{
				"type":    outType,
				"call_id": origCallID,
				"output":  extractToolResultText(block["content"]),
			})
		case "text":
			pendingParts = append(pendingParts, map[string]any{
				"type": "input_text",
				"text": asString(block["text"]),
			})
		case "image":
			if img := anthropicImageToResponsesPart(block); img != nil {
				pendingParts = append(pendingParts, img)
			}
		case "document":
			if doc := anthropicDocumentToResponsesPart(block); doc != nil {
				pendingParts = append(pendingParts, doc)
			}
		}
	}
	flushUser()
	return items
}

// convertAnthropicAssistantToResponsesInput 将 Anthropic assistant 块扁平化为 message、reasoning 与 function_call / custom_tool_call
func convertAnthropicAssistantToResponsesInput(content any, isGrok bool, customToolNames map[string]bool, customCallIDs map[string]bool) []any {
	if s, ok := content.(string); ok {
		return []any{map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{
				map[string]any{"type": "output_text", "text": s},
			},
		}}
	}
	blocks := asSlice(content)
	if len(blocks) == 0 {
		return nil
	}

	items := make([]any, 0, len(blocks))
	pendingParts := make([]any, 0)
	flushAssistant := func() {
		if len(pendingParts) == 0 {
			return
		}
		items = append(items, map[string]any{
			"type":    "message",
			"role":    "assistant",
			"content": pendingParts,
		})
		pendingParts = make([]any, 0)
	}

	for _, rawBlock := range blocks {
		block := asMap(rawBlock)
		if block == nil {
			continue
		}
		switch asString(block["type"]) {
		case "thinking":
			t := asString(block["thinking"])
			rawSig := asString(block["signature"])
			// 仅将确认为 OpenAI Responses 产出的加密推理内容（rs_enc: 前缀）回传为 encrypted_content，严禁把 Claude 原生签名误发给 OpenAI。
			encSig := ""
			if strings.HasPrefix(rawSig, responsesEncryptedSigPrefix) {
				encSig = strings.TrimPrefix(rawSig, responsesEncryptedSigPrefix)
			}
			if (t != "" || encSig != "") && !isGrok {
				flushAssistant()
				summary := []any{}
				if t != "" {
					summary = []any{
						map[string]any{"type": "summary_text", "text": t},
					}
				}
				rsItem := map[string]any{
					"type":    "reasoning",
					"summary": summary,
				}
				if encSig != "" {
					rsItem["encrypted_content"] = encSig
				}
				items = append(items, rsItem)
			}
		case "text":
			if t := asString(block["text"]); t != "" {
				pendingParts = append(pendingParts, map[string]any{
					"type": "output_text",
					"text": t,
				})
			}
		case "tool_use":
			flushAssistant()
			rawCallID := asString(block["id"])
			if rawCallID == "" {
				rawCallID = nextSynthID("call")
			}
			origCallID, isMarkedCustom := decodeResponsesCustomCallID(rawCallID)
			fnName := asString(block["name"])
			if isMarkedCustom || customCallIDs[rawCallID] || customToolNames[fnName] {
				customCallIDs[rawCallID] = true
				items = append(items, map[string]any{
					"type":    "custom_tool_call",
					"call_id": origCallID,
					"name":    fnName,
					"input":   unwrapCustomToolInput(block["input"]),
				})
			} else {
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   origCallID,
					"name":      fnName,
					"arguments": marshalArgumentsJSON(block["input"]),
				})
			}
		}
	}
	flushAssistant()
	return items
}

// anthropicImageToResponsesPart 将 Anthropic image 块转换为 Responses input_image
func anthropicImageToResponsesPart(block map[string]any) map[string]any {
	src := asMap(block["source"])
	if src == nil {
		return nil
	}
	switch asString(src["type"]) {
	case "url":
		u := asString(src["url"])
		if u == "" {
			return nil
		}
		return map[string]any{"type": "input_image", "image_url": u}
	default:
		data := asString(src["data"])
		if data == "" {
			return nil
		}
		mediaType := asString(src["media_type"])
		if mediaType == "" {
			mediaType = "image/png"
		}
		return map[string]any{
			"type":      "input_image",
			"image_url": fmt.Sprintf("data:%s;base64,%s", mediaType, data),
		}
	}
}

// anthropicDocumentToResponsesPart 将 Anthropic document 块转换为 Responses input_file
func anthropicDocumentToResponsesPart(block map[string]any) map[string]any {
	src := asMap(block["source"])
	if src == nil {
		return nil
	}
	filename := asString(block["title"])
	if filename == "" {
		filename = asString(block["filename"])
	}
	if filename == "" {
		filename = "document.pdf"
	}
	switch asString(src["type"]) {
	case "url":
		u := asString(src["url"])
		if u == "" {
			return nil
		}
		return map[string]any{"type": "input_file", "file_url": u, "filename": filename}
	case "base64":
		data := asString(src["data"])
		if data == "" {
			return nil
		}
		mediaType := asString(src["media_type"])
		if mediaType == "" {
			mediaType = "application/pdf"
		}
		return map[string]any{
			"type":      "input_file",
			"file_data": fmt.Sprintf("data:%s;base64,%s", mediaType, data),
			"filename":  filename,
		}
	default:
		return nil
	}
}

func mapAnthropicToolChoiceToResponses(raw any, available map[string]string) (any, error) {
	m := asMap(raw)
	switch mode := asString(m["type"]); mode {
	case "auto", "none":
		return mode, nil
	case "any":
		if len(available) == 0 {
			return nil, errForcedToolUnavailable
		}
		return "required", nil
	case "tool":
		name := asString(m["name"])
		switch kind := available[name]; kind {
		case "web_search":
			return map[string]any{"type": kind}, nil
		case "custom", "function":
			return map[string]any{"type": kind, "name": name}, nil
		default:
			return nil, errForcedToolUnavailable
		}
	}
	return nil, nil
}

// sanitizeGrokResponsesRequest 清理 xAI Grok Responses 严格反序列化器拒绝的私有字段
func sanitizeGrokResponsesRequest(body map[string]any) {
	delete(body, "prompt_cache_retention")
	delete(body, "safety_identifier")
	bm := baseModelName(asString(body["model"]))
	if strings.HasPrefix(bm, "grok-4.5") || strings.HasPrefix(bm, "grok-4.6") {
		delete(body, "presence_penalty")
		delete(body, "frequency_penalty")
		delete(body, "stop")
	}
	if inc := asSlice(body["include"]); len(inc) > 0 {
		filtered := make([]any, 0, len(inc))
		for _, v := range inc {
			if asString(v) == "output.encrypted_content" {
				continue
			}
			filtered = append(filtered, v)
		}
		if len(filtered) == 0 {
			delete(body, "include")
		} else {
			body["include"] = filtered
		}
	}
	if inputs := asSlice(body["input"]); len(inputs) > 0 {
		for _, raw := range inputs {
			item := asMap(raw)
			if item == nil {
				continue
			}
			if asString(item["type"]) == "reasoning" {
				if val, exists := item["content"]; exists && val == nil {
					delete(item, "content")
				}
			}
		}
	}
	removeFieldRecursive(body, "external_web_access")
}

// removeFieldRecursive 递归移除嵌套 JSON 中不被目标上游接受的字段
func removeFieldRecursive(v any, key string) {
	switch node := v.(type) {
	case map[string]any:
		delete(node, key)
		for _, child := range node {
			removeFieldRecursive(child, key)
		}
	case []any:
		for _, child := range node {
			removeFieldRecursive(child, key)
		}
	}
}

// extractResponsesUsage 从 Responses API 响应对象提取标准 Usage
func extractResponsesUsage(raw any) Usage {
	u := asMap(raw)
	if u == nil {
		return Usage{}
	}
	var out Usage
	out.InputTokens, _ = asInt64(u["input_tokens"])
	out.OutputTokens, _ = asInt64(u["output_tokens"])
	if inDet := asMap(u["input_tokens_details"]); inDet != nil {
		out.CacheReadTokens, _ = asInt64(inDet["cached_tokens"])
		out.CacheWriteTokens, _ = asInt64(inDet["cache_write_tokens"])
	}
	if outDet := asMap(u["output_tokens_details"]); outDet != nil {
		out.ReasoningTokens, _ = asInt64(outDet["reasoning_tokens"])
	}
	return out
}

// extractResponsesReasoningItemText 提取 Responses reasoning 项中的摘要或正文文本
func extractResponsesReasoningItemText(item map[string]any) string {
	var parts []string
	for _, s := range asSlice(item["summary"]) {
		if sm := asMap(s); sm != nil {
			if t := asString(sm["text"]); t != "" {
				parts = append(parts, t)
			}
		}
	}
	if len(parts) == 0 {
		for _, c := range asSlice(item["content"]) {
			if cm := asMap(c); cm != nil {
				if t := asString(cm["text"]); t != "" {
					parts = append(parts, t)
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

// mapResponsesStatusToAnthropicStopReason 将 Responses status 与 incomplete_details 映射为 Anthropic stop_reason。
// 优先识别 incomplete 中断原因（如 max_output_tokens / content_filter），防止截断的工具调用被误判为正常 tool_use。
func mapResponsesStatusToAnthropicStopReason(status string, incompleteDetails map[string]any, hasToolUse bool) string {
	if status == "incomplete" {
		if incompleteDetails != nil {
			switch asString(incompleteDetails["reason"]) {
			case "max_output_tokens", "max_tokens", "max_prompt_tokens", "max_time_limit":
				return "max_tokens"
			case "content_filter":
				return "refusal"
			}
		}
		return "max_tokens"
	}
	if hasToolUse {
		return "tool_use"
	}
	return "end_turn"
}

// OpenAIResponsesToAnthropicResp 将 OpenAI/Grok Responses 非流式响应转换为 Anthropic Messages 响应
func OpenAIResponsesToAnthropicResp(body []byte, reqModel string) ([]byte, Usage, error) {
	resp, err := decodeJSONMap(body)
	if err != nil {
		return nil, Usage{}, fmt.Errorf("failed to parse OpenAI Responses response: %w", err)
	}

	usage := extractResponsesUsage(resp["usage"])
	msgID := asString(resp["id"])
	if msgID == "" {
		msgID = nextSynthID("msg")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = asString(resp["model"])
	}

	content := make([]any, 0, 4)
	hasToolUse := false

	for _, rawItem := range asSlice(resp["output"]) {
		item := asMap(rawItem)
		if item == nil {
			continue
		}
		switch asString(item["type"]) {
		case "reasoning":
			text := extractResponsesReasoningItemText(item)
			sig := asString(item["encrypted_content"])
			if text != "" || sig != "" {
				block := map[string]any{
					"type":     "thinking",
					"thinking": text,
				}
				if sig != "" {
					block["signature"] = responsesEncryptedSigPrefix + sig
				}
				content = append(content, block)
			}
		case "message":
			for _, rawPart := range asSlice(item["content"]) {
				part := asMap(rawPart)
				if part == nil {
					continue
				}
				switch asString(part["type"]) {
				case "output_text", "text":
					if t := asString(part["text"]); t != "" {
						content = append(content, map[string]any{"type": "text", "text": t})
					}
				case "refusal":
					if t := asString(part["refusal"]); t != "" {
						content = append(content, map[string]any{"type": "text", "text": t})
					}
				}
			}
		case "function_call":
			hasToolUse = true
			callID := asString(item["call_id"])
			if callID == "" {
				callID = asString(item["id"])
			}
			if callID == "" {
				callID = nextSynthID("toolu")
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    encodeResponsesFunctionID(callID),
				"name":  asString(item["name"]),
				"input": parseJSONArguments(asString(item["arguments"])),
			})
		case "custom_tool_call":
			hasToolUse = true
			callID := asString(item["call_id"])
			if callID == "" {
				callID = asString(item["id"])
			}
			if callID == "" {
				callID = nextSynthID("toolu")
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    encodeResponsesCustomCallID(callID),
				"name":  asString(item["name"]),
				"input": map[string]any{"input": asString(item["input"])},
			})
		}
	}

	stopReason := mapResponsesStatusToAnthropicStopReason(
		asString(resp["status"]),
		asMap(resp["incomplete_details"]),
		hasToolUse,
	)

	out := map[string]any{
		"id":            msgID,
		"type":          "message",
		"role":          "assistant",
		"content":       content,
		"model":         model,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage":         buildAnthropicUsageMap(usage),
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, usage, err
	}
	return encoded, usage, nil
}

// responsesStreamItemState 记录 Responses 流式项到 Anthropic 内容块的映射状态
type responsesStreamItemState struct {
	kind         string // reasoning | text | tool_use
	blockIndex   int
	started      bool
	closed       bool
	hasDelta     bool
	callID       string
	functionName string
	pendingDelta strings.Builder
}

// StreamOpenAIResponsesToAnthropic 将 OpenAI/Grok Responses SSE 流实时转换为 Anthropic Messages SSE 流
func StreamOpenAIResponsesToAnthropic(upstream io.Reader, w http.ResponseWriter, flusher http.Flusher, reqModel string) (Usage, error) {
	var usage Usage
	msgID := nextSynthID("msg")
	model := strings.TrimSpace(reqModel)
	started := false
	stopped := false
	nextBlockIdx := 0
	activeBlockIdx := -1
	hasToolUse := false
	finalStatus := "completed"
	var incompleteDetails map[string]any

	itemsByID := make(map[string]*responsesStreamItemState)
	itemsByOutputIdx := make(map[int]*responsesStreamItemState)
	var allItems []*responsesStreamItemState

	ensureStarted := func() error {
		if started {
			return nil
		}
		started = true
		return writeSSEEvent(w, flusher, "message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"content":       []any{},
				"model":         model,
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage": map[string]any{
					"input_tokens":  0,
					"output_tokens": 0,
				},
			},
		})
	}

	closeBlock := func(st *responsesStreamItemState) error {
		if st == nil || !st.started || st.closed {
			return nil
		}
		st.closed = true
		if activeBlockIdx == st.blockIndex {
			activeBlockIdx = -1
		}
		return writeSSEEvent(w, flusher, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": st.blockIndex,
		})
	}

	closeActiveIfDifferent := func(target *responsesStreamItemState) error {
		if activeBlockIdx < 0 {
			return nil
		}
		if target != nil && target.started && target.blockIndex == activeBlockIdx {
			return nil
		}
		for _, st := range allItems {
			if st.started && !st.closed && st.blockIndex == activeBlockIdx {
				return closeBlock(st)
			}
		}
		activeBlockIdx = -1
		return nil
	}

	startBlock := func(st *responsesStreamItemState) error {
		if st.started {
			return nil
		}
		if err := ensureStarted(); err != nil {
			return err
		}
		if err := closeActiveIfDifferent(st); err != nil {
			return err
		}
		st.blockIndex = nextBlockIdx
		nextBlockIdx++
		st.started = true
		activeBlockIdx = st.blockIndex

		var contentBlock map[string]any
		switch st.kind {
		case "reasoning":
			contentBlock = map[string]any{"type": "thinking", "thinking": ""}
		case "tool_use":
			callID := st.callID
			if callID == "" {
				callID = nextSynthID("toolu")
				st.callID = callID
			}
			contentBlock = map[string]any{
				"type":  "tool_use",
				"id":    callID,
				"name":  st.functionName,
				"input": map[string]any{},
			}
		default:
			contentBlock = map[string]any{"type": "text", "text": ""}
		}
		if err := writeSSEEvent(w, flusher, "content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         st.blockIndex,
			"content_block": contentBlock,
		}); err != nil {
			return err
		}
		// 若该并行工具块此前曾因其他工具块占用而缓存过早期分片，激活时必须先按 FIFO 顺序吐出，再接收后续增量
		if st.kind == "tool_use" && st.pendingDelta.Len() > 0 {
			buffered := st.pendingDelta.String()
			st.pendingDelta.Reset()
			if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": st.blockIndex,
				"delta": map[string]any{
					"type":         "input_json_delta",
					"partial_json": buffered,
				},
			}); err != nil {
				return err
			}
		}
		return nil
	}

	findOrCreateItem := func(itemID string, outIdx int, hasOutIdx bool, defaultKind string) *responsesStreamItemState {
		if itemID != "" {
			if st, ok := itemsByID[itemID]; ok {
				return st
			}
		}
		if hasOutIdx {
			if st, ok := itemsByOutputIdx[outIdx]; ok {
				if itemID != "" {
					itemsByID[itemID] = st
				}
				return st
			}
		}
		st := &responsesStreamItemState{kind: defaultKind, blockIndex: -1}
		if itemID != "" {
			itemsByID[itemID] = st
		}
		if hasOutIdx {
			itemsByOutputIdx[outIdx] = st
		}
		allItems = append(allItems, st)
		return st
	}

	activeBlockIsOpenTool := func() bool {
		if activeBlockIdx < 0 {
			return false
		}
		for _, it := range allItems {
			if it.started && !it.closed && it.blockIndex == activeBlockIdx && it.kind == "tool_use" {
				return true
			}
		}
		return false
	}

	emitFinish := func() error {
		if stopped {
			return nil
		}
		stopped = true
		if err := ensureStarted(); err != nil {
			return err
		}
		for _, st := range allItems {
			if st.started && !st.closed {
				if err := closeBlock(st); err != nil {
					return err
				}
			}
		}
		for _, st := range allItems {
			if st.started {
				continue
			}
			if st.kind == "tool_use" && (st.functionName != "" || st.pendingDelta.Len() > 0) {
				if err := startBlock(st); err != nil {
					return err
				}
				if st.pendingDelta.Len() > 0 {
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": st.blockIndex,
						"delta": map[string]any{
							"type":         "input_json_delta",
							"partial_json": st.pendingDelta.String(),
						},
					}); err != nil {
						return err
					}
					st.pendingDelta.Reset()
				}
				if err := closeBlock(st); err != nil {
					return err
				}
			}
		}
		stopReason := mapResponsesStatusToAnthropicStopReason(finalStatus, incompleteDetails, hasToolUse)
		if err := writeSSEEvent(w, flusher, "message_delta", map[string]any{
			"type": "message_delta",
			"delta": map[string]any{
				"stop_reason":   stopReason,
				"stop_sequence": nil,
			},
			"usage": buildAnthropicUsageMap(usage),
		}); err != nil {
			return err
		}
		return writeSSEEvent(w, flusher, "message_stop", map[string]any{
			"type": "message_stop",
		})
	}

	err := readSSEStream(upstream, func(ev sseEvent) error {
		data := strings.TrimSpace(ev.Data)
		if data == "" || data == "[DONE]" {
			return nil
		}
		payload, err := decodeJSONMap([]byte(data))
		if err != nil {
			return nil
		}
		evType := asString(payload["type"])
		if evType == "" {
			evType = ev.Event
		}

		outIdx64, hasOutIdx := asInt64(payload["output_index"])
		outIdx := int(outIdx64)
		itemID := asString(payload["item_id"])

		switch evType {
		case "response.created":
			if respObj := asMap(payload["response"]); respObj != nil {
				if id := asString(respObj["id"]); id != "" {
					msgID = id
				}
				if model == "" {
					model = asString(respObj["model"])
				}
			}
			return ensureStarted()

		case "response.output_item.added":
			item := asMap(payload["item"])
			if item == nil {
				return nil
			}
			id := asString(item["id"])
			switch asString(item["type"]) {
			case "reasoning":
				st := findOrCreateItem(id, outIdx, hasOutIdx, "reasoning")
				st.kind = "reasoning"
				return nil
			case "message":
				st := findOrCreateItem(id, outIdx, hasOutIdx, "text")
				st.kind = "text"
				return nil
			case "function_call", "custom_tool_call":
				hasToolUse = true
				st := findOrCreateItem(id, outIdx, hasOutIdx, "tool_use")
				st.kind = "tool_use"
				st.callID = asString(item["call_id"])
				if st.callID == "" {
					st.callID = id
				}
				if asString(item["type"]) == "custom_tool_call" {
					st.callID = encodeResponsesCustomCallID(st.callID)
				} else {
					st.callID = encodeResponsesFunctionID(st.callID)
				}
				st.functionName = asString(item["name"])
				if activeBlockIsOpenTool() {
					return nil
				}
				return startBlock(st)
			}

		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning.delta":
			delta := asString(payload["delta"])
			if delta == "" {
				return nil
			}
			st := findOrCreateItem(itemID, outIdx, hasOutIdx, "reasoning")
			st.kind = "reasoning"
			if err := startBlock(st); err != nil {
				return err
			}
			st.hasDelta = true
			return writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": st.blockIndex,
				"delta": map[string]any{
					"type":     "thinking_delta",
					"thinking": delta,
				},
			})

		case "response.output_text.delta":
			delta := asString(payload["delta"])
			if delta == "" {
				return nil
			}
			st := findOrCreateItem(itemID, outIdx, hasOutIdx, "text")
			st.kind = "text"
			if err := startBlock(st); err != nil {
				return err
			}
			st.hasDelta = true
			return writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": st.blockIndex,
				"delta": map[string]any{
					"type": "text_delta",
					"text": delta,
				},
			})

		case "response.function_call_arguments.delta":
			delta := asString(payload["delta"])
			if delta == "" {
				return nil
			}
			st := findOrCreateItem(itemID, outIdx, hasOutIdx, "tool_use")
			st.kind = "tool_use"
			hasToolUse = true
			if !st.started && activeBlockIsOpenTool() {
				st.hasDelta = true
				st.pendingDelta.WriteString(delta)
				return nil
			}
			if st.closed {
				return nil
			}
			if err := startBlock(st); err != nil {
				return err
			}
			st.hasDelta = true
			return writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": st.blockIndex,
				"delta": map[string]any{
					"type":         "input_json_delta",
					"partial_json": delta,
				},
			})

		case "response.custom_tool_call_input.delta":
			delta := asString(payload["delta"])
			if delta == "" {
				return nil
			}
			st := findOrCreateItem(itemID, outIdx, hasOutIdx, "tool_use")
			st.kind = "tool_use"
			hasToolUse = true
			st.pendingDelta.WriteString(delta)
			return nil

		case "response.output_item.done":
			item := asMap(payload["item"])
			if item == nil {
				return nil
			}
			id := asString(item["id"])
			switch asString(item["type"]) {
			case "reasoning":
				st := findOrCreateItem(id, outIdx, hasOutIdx, "reasoning")
				if !st.hasDelta {
					if summaryText := extractResponsesReasoningItemText(item); summaryText != "" {
						if err := startBlock(st); err != nil {
							return err
						}
						if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
							"type":  "content_block_delta",
							"index": st.blockIndex,
							"delta": map[string]any{
								"type":     "thinking_delta",
								"thinking": summaryText,
							},
						}); err != nil {
							return err
						}
					}
				}
				if sig := asString(item["encrypted_content"]); sig != "" {
					if err := startBlock(st); err != nil {
						return err
					}
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": st.blockIndex,
						"delta": map[string]any{
							"type":      "signature_delta",
							"signature": responsesEncryptedSigPrefix + sig,
						},
					}); err != nil {
						return err
					}
				}
				return closeBlock(st)

			case "message":
				st := findOrCreateItem(id, outIdx, hasOutIdx, "text")
				if !st.hasDelta {
					for _, rawPart := range asSlice(item["content"]) {
						part := asMap(rawPart)
						if part == nil {
							continue
						}
						if t := asString(part["text"]); t != "" {
							if err := startBlock(st); err != nil {
								return err
							}
							if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
								"type":  "content_block_delta",
								"index": st.blockIndex,
								"delta": map[string]any{
									"type": "text_delta",
									"text": t,
								},
							}); err != nil {
								return err
							}
						}
					}
				}
				return closeBlock(st)

			case "function_call":
				hasToolUse = true
				st := findOrCreateItem(id, outIdx, hasOutIdx, "tool_use")
				st.kind = "tool_use"
				if st.callID == "" {
					st.callID = asString(item["call_id"])
					if st.callID == "" {
						st.callID = id
					}
					st.callID = encodeResponsesFunctionID(st.callID)
				}
				if st.functionName == "" {
					st.functionName = asString(item["name"])
				}
				if !st.started && activeBlockIsOpenTool() {
					if !st.hasDelta {
						if args := asString(item["arguments"]); args != "" {
							st.pendingDelta.WriteString(args)
							st.hasDelta = true
						}
					}
					return nil
				}
				if err := startBlock(st); err != nil {
					return err
				}
				if st.pendingDelta.Len() > 0 {
					buffered := st.pendingDelta.String()
					st.pendingDelta.Reset()
					if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": st.blockIndex,
						"delta": map[string]any{
							"type":         "input_json_delta",
							"partial_json": buffered,
						},
					}); err != nil {
						return err
					}
				} else if !st.hasDelta {
					if args := asString(item["arguments"]); args != "" {
						if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
							"type":  "content_block_delta",
							"index": st.blockIndex,
							"delta": map[string]any{
								"type":         "input_json_delta",
								"partial_json": args,
							},
						}); err != nil {
							return err
						}
					}
				}
				return closeBlock(st)

			case "custom_tool_call":
				hasToolUse = true
				st := findOrCreateItem(id, outIdx, hasOutIdx, "tool_use")
				st.kind = "tool_use"
				if st.callID == "" {
					st.callID = asString(item["call_id"])
					if st.callID == "" {
						st.callID = id
					}
					st.callID = encodeResponsesCustomCallID(st.callID)
				}
				if st.functionName == "" {
					st.functionName = asString(item["name"])
				}
				rawInput := asString(item["input"])
				if rawInput == "" && st.pendingDelta.Len() > 0 {
					rawInput = st.pendingDelta.String()
				}
				st.pendingDelta.Reset()
				wrappedJSON := marshalArgumentsJSON(map[string]any{"input": rawInput})
				if !st.started && activeBlockIsOpenTool() {
					st.pendingDelta.WriteString(wrappedJSON)
					st.hasDelta = true
					return nil
				}
				if err := startBlock(st); err != nil {
					return err
				}
				if err := writeSSEEvent(w, flusher, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": st.blockIndex,
					"delta": map[string]any{
						"type":         "input_json_delta",
						"partial_json": wrappedJSON,
					},
				}); err != nil {
					return err
				}
				return closeBlock(st)
			}

		case "response.failed", "error":
			stopped = true
			errMsg := extractStreamErrorMessage(payload)
			_ = writeSSEEvent(w, flusher, "error", map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    "api_error",
					"message": errMsg,
				},
			})
			return fmt.Errorf("upstream Responses stream error: %s", errMsg)

		case "response.completed", "response.incomplete":
			if respObj := asMap(payload["response"]); respObj != nil {
				if st := asString(respObj["status"]); st != "" {
					finalStatus = st
				}
				incompleteDetails = asMap(respObj["incomplete_details"])
				u := extractResponsesUsage(respObj["usage"])
				if u.InputTokens > 0 || u.OutputTokens > 0 || u.CacheReadTokens > 0 || u.ReasoningTokens > 0 {
					usage = u
				}
			}
			return emitFinish()
		}
		return nil
	})
	if err != nil {
		return usage, err
	}
	if !stopped {
		errMsg := "upstream Responses stream terminated prematurely (missing response.completed/incomplete)"
		_ = writeSSEEvent(w, flusher, "error", map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    "incomplete_stream",
				"message": errMsg,
			},
		})
		return usage, fmt.Errorf("%s", errMsg)
	}
	return usage, nil
}
