package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
)

// Codec 实现官方 Google Gemini generateContent / streamGenerateContent 协议驱动。
type Codec struct{}

// New 创建 Gemini 协议驱动实例。
func New() *Codec {
	return &Codec{}
}

// ParseModelPath 解析 /v1beta/models/{model}:{action} 或 /v1/models/{model}:{action} 路径，返回模型名与动作名。
func ParseModelPath(subPath string) (model, action string, ok bool) {
	var tail string
	switch {
	case strings.HasPrefix(subPath, "/v1beta/models/"):
		tail = strings.TrimPrefix(subPath, "/v1beta/models/")
	case strings.HasPrefix(subPath, "/v1/models/"):
		tail = strings.TrimPrefix(subPath, "/v1/models/")
	default:
		return "", "", false
	}
	colon := strings.LastIndexByte(tail, ':')
	if colon <= 0 || colon >= len(tail)-1 {
		return "", "", false
	}
	return tail[:colon], tail[colon+1:], true
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolGemini
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyGemini
}

func (c *Codec) MatchInbound(method, subPath string, query url.Values) (ir.InboundMatch, bool) {
	if method != http.MethodPost {
		return ir.InboundMatch{}, false
	}
	model, action, ok := ParseModelPath(subPath)
	if !ok {
		return ir.InboundMatch{}, false
	}
	// 严格白名单匹配官方 generateContent / streamGenerateContent / countTokens，避免误接管 :embedContent 等其他接口。
	switch action {
	case "generateContent", "streamGenerateContent", "countTokens":
	default:
		return ir.InboundMatch{}, false
	}
	isCountTokens := action == "countTokens"
	isStream := !isCountTokens && (action == "streamGenerateContent" || (query != nil && strings.EqualFold(query.Get("alt"), "sse")))
	return ir.InboundMatch{
		Protocol:      ir.ProtocolGemini,
		PathModel:     model,
		IsStream:      isStream,
		IsCountTokens: isCountTokens,
		Matched:       true,
	}, true
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, targetModel string, isStream, isCountTokens bool, rawQuery string) string {
	base := strings.TrimRight(strings.TrimSpace(spec.BaseURL), "/")
	model := strings.TrimPrefix(strings.TrimSpace(targetModel), "models/")
	action := "generateContent"
	if isCountTokens {
		action = "countTokens"
	} else if isStream {
		action = "streamGenerateContent"
	}
	var endpoint string
	if ir.HasExplicitAPIVersionPath(base) {
		endpoint = base + "/models/" + model + ":" + action
	} else {
		endpoint = base + "/v1beta/models/" + model + ":" + action
	}
	if isStream && !isCountTokens {
		vals, _ := url.ParseQuery(rawQuery)
		if vals == nil {
			vals = url.Values{}
		}
		vals.Del("key")
		vals.Set("alt", "sse")
		return endpoint + "?" + vals.Encode()
	}
	return endpoint
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, _ http.Header, spec ir.UpstreamSpec, _, isStream bool) {
	req.Header.Set("Content-Type", "application/json")
	if isStream {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Accept-Encoding", "identity")
	}
	if !ir.HasCustomAuthorization(spec.ExtraHeaders) && spec.APIKey != "" {
		req.Header.Set("x-goog-api-key", spec.APIKey)
	}
	ir.CopyExtraHeaders(req, spec.ExtraHeaders)
}

// PatchSameProtocolBody Gemini 模型由 URL 路径指定，正文零拷贝原样透传。
func (c *Codec) PatchSameProtocolBody(body []byte, _, _ string) []byte {
	return body
}

var usageMetadataKeyBytes = []byte(`"usageMetadata"`)

type geminiUsageWire struct {
	PromptTokenCount        int64 `json:"promptTokenCount"`
	ToolUsePromptTokenCount int64 `json:"toolUsePromptTokenCount"`
	CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int64 `json:"thoughtsTokenCount"`
	CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
	TotalTokenCount         int64 `json:"totalTokenCount"`
}

func (w geminiUsageWire) toIR() ir.Usage {
	out := ir.Usage{
		InputTokens:      w.PromptTokenCount + w.ToolUsePromptTokenCount,
		ToolPromptTokens: w.ToolUsePromptTokenCount,
		ReasoningTokens:  w.ThoughtsTokenCount,
		CacheReadTokens:  w.CachedContentTokenCount,
		OutputTokens:     w.CandidatesTokenCount + w.ThoughtsTokenCount,
	}
	if out.OutputTokens == 0 && w.TotalTokenCount > out.InputTokens {
		out.OutputTokens = w.TotalTokenCount - out.InputTokens
	}
	return out
}

func extractUsageRaw(raw json.RawMessage) ir.Usage {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return ir.Usage{}
	}
	var w geminiUsageWire
	if err := json.Unmarshal(b, &w); err == nil {
		return w.toIR()
	}
	if m, err := ir.DecodeJSONMap(b); err == nil {
		return extractUsageMap(m)
	}
	return ir.Usage{}
}

func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	if !ir.ContainsJSONMarkerOrEscapedIdent(body, usageMetadataKeyBytes) {
		return ir.Usage{}
	}
	var doc struct {
		UsageMetadata *geminiUsageWire `json:"usageMetadata"`
	}
	if err := json.Unmarshal(body, &doc); err == nil {
		if doc.UsageMetadata == nil {
			return ir.Usage{}
		}
		return doc.UsageMetadata.toIR()
	}
	m, err := ir.DecodeJSONMap(body)
	if err != nil {
		return ir.Usage{}
	}
	return extractUsageMap(m["usageMetadata"])
}

// MergeUsageMetadata 按独立分桶增量合并 Gemini usageMetadata：
// 分别维护 promptTokenCount 与 toolUsePromptTokenCount、candidatesTokenCount 与 thoughtsTokenCount，
// 保障事件乱序到达或重复累计快照时均幂等准确，既不互相覆盖也不重复累加。
func MergeUsageMetadata(dst *ir.Usage, promptTokens, toolPromptTokens, candidatesTokens, thoughtsTokens, cachedTokens, totalTokens int64) {
	if dst == nil {
		return
	}
	prevPrompt := dst.InputTokens - dst.ToolPromptTokens
	if prevPrompt < 0 {
		prevPrompt = 0
	}
	if promptTokens > 0 {
		prevPrompt = promptTokens
	}
	if toolPromptTokens > 0 {
		dst.ToolPromptTokens = toolPromptTokens
	}
	if promptTokens > 0 || toolPromptTokens > 0 {
		dst.InputTokens = prevPrompt + dst.ToolPromptTokens
	}
	if totalTokens > 0 {
		dst.StreamTotalTokens = totalTokens
	}
	prevCandidates := dst.OutputTokens - dst.ReasoningTokens
	if dst.EstimatedOutput {
		prevCandidates = 0
	}
	if prevCandidates < 0 {
		prevCandidates = 0
	}
	if candidatesTokens > 0 {
		prevCandidates = candidatesTokens
	}
	if thoughtsTokens > 0 {
		dst.ReasoningTokens = thoughtsTokens
	}
	if candidatesTokens > 0 || thoughtsTokens > 0 {
		dst.OutputTokens = prevCandidates + dst.ReasoningTokens
		dst.EstimatedOutput = false
	} else if (dst.OutputTokens == 0 || dst.EstimatedOutput) && dst.StreamTotalTokens > 0 {
		dst.OutputTokens = max(0, dst.StreamTotalTokens-dst.InputTokens)
		dst.EstimatedOutput = true
	}
	if cachedTokens > 0 {
		dst.CacheReadTokens = cachedTokens
	}
}

// MergeStreamUsage 从 Gemini SSE 载荷（usageMetadata）中提取并按字段增量更新 Usage。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	if dst == nil || !ir.ContainsJSONMarkerOrEscapedIdent(data, usageMetadataKeyBytes) {
		return
	}
	var doc struct {
		UsageMetadata *geminiUsageWire `json:"usageMetadata"`
	}
	if err := json.Unmarshal(data, &doc); err == nil {
		if doc.UsageMetadata != nil {
			w := doc.UsageMetadata
			MergeUsageMetadata(dst, w.PromptTokenCount, w.ToolUsePromptTokenCount, w.CandidatesTokenCount, w.ThoughtsTokenCount, w.CachedContentTokenCount, w.TotalTokenCount)
		}
		return
	}
	m, err := ir.DecodeJSONMap(data)
	if err != nil {
		return
	}
	if u := ir.AsMap(m["usageMetadata"]); u != nil {
		promptTokens, _ := ir.AsInt64(u["promptTokenCount"])
		toolPromptTokens, _ := ir.AsInt64(u["toolUsePromptTokenCount"])
		candidatesTokens, _ := ir.AsInt64(u["candidatesTokenCount"])
		thoughtsTokens, _ := ir.AsInt64(u["thoughtsTokenCount"])
		cachedTokens, _ := ir.AsInt64(u["cachedContentTokenCount"])
		totalTokens, _ := ir.AsInt64(u["totalTokenCount"])
		MergeUsageMetadata(dst, promptTokens, toolPromptTokens, candidatesTokens, thoughtsTokens, cachedTokens, totalTokens)
	}
}

func extractUsageMap(raw any) ir.Usage {
	u := ir.AsMap(raw)
	if u == nil {
		return ir.Usage{}
	}
	var out ir.Usage
	promptTokens, _ := ir.AsInt64(u["promptTokenCount"])
	toolPromptTokens, _ := ir.AsInt64(u["toolUsePromptTokenCount"])
	out.InputTokens = promptTokens + toolPromptTokens
	out.ToolPromptTokens = toolPromptTokens
	candidatesTokens, _ := ir.AsInt64(u["candidatesTokenCount"])
	out.ReasoningTokens, _ = ir.AsInt64(u["thoughtsTokenCount"])
	out.CacheReadTokens, _ = ir.AsInt64(u["cachedContentTokenCount"])
	out.OutputTokens = candidatesTokens + out.ReasoningTokens
	if out.OutputTokens == 0 {
		if total, ok := ir.AsInt64(u["totalTokenCount"]); ok && total > out.InputTokens {
			out.OutputTokens = total - out.InputTokens
		}
	}
	return out
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode gemini request: %w", err)
	}

	resolvedModel := strings.TrimPrefix(strings.TrimSpace(model), "models/")
	if resolvedModel == "" {
		resolvedModel = strings.TrimPrefix(strings.TrimSpace(ir.RawString(rawTop["model"])), "models/")
	}

	out := &ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolGemini,
		Model:          resolvedModel,
		Stream:         isStream,
	}

	for _, key := range []string{"systemInstruction", "system_instruction"} {
		if rawSys := bytes.TrimSpace(rawTop[key]); len(rawSys) > 0 && rawSys[0] == '{' {
			var sysInst struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			}
			if json.Unmarshal(rawSys, &sysInst) == nil {
				for _, pm := range sysInst.Parts {
					if pm.Text != "" {
						out.SystemBlocks = append(out.SystemBlocks, ir.SystemBlock{Text: pm.Text})
					}
				}
			}
		}
	}

	pendingCallIDsByName := map[string][]string{}
	if rawContents := bytes.TrimSpace(rawTop["contents"]); len(rawContents) > 0 && rawContents[0] == '[' {
		var contents []struct {
			Role  string            `json:"role"`
			Parts []json.RawMessage `json:"parts"`
		}
		if json.Unmarshal(rawContents, &contents) == nil {
			for _, cObj := range contents {
				role := "user"
				if strings.EqualFold(cObj.Role, "model") {
					role = "assistant"
				}
				blocks := decodePartsRaw(cObj.Parts, pendingCallIDsByName)
				if len(blocks) > 0 {
					out.Messages = append(out.Messages, ir.CanonicalMessage{
						Role:   role,
						Blocks: blocks,
					})
				}
			}
		}
	}

	if rawGen := bytes.TrimSpace(rawTop["generationConfig"]); len(rawGen) > 0 && rawGen[0] == '{' {
		if genCfg, gerr := ir.DecodeRawMap(rawGen); gerr == nil {
			if maxOut, ok := ir.RawInt64(genCfg["maxOutputTokens"]); ok && maxOut > 0 {
				out.MaxTokens = maxOut
			}
			if temp, ok := ir.RawFloat64(genCfg["temperature"]); ok {
				out.Temperature = &temp
			}
			if topP, ok := ir.RawFloat64(genCfg["topP"]); ok {
				out.TopP = &topP
			}
			if topK, ok := ir.RawInt64(genCfg["topK"]); ok {
				out.TopK = &topK
			}
			if stops := ir.RawStringSlice(genCfg["stopSequences"]); len(stops) > 0 {
				out.StopSequences = stops
			}
			if rawTC := bytes.TrimSpace(genCfg["thinkingConfig"]); len(rawTC) > 0 && rawTC[0] == '{' {
				out.Reasoning = decodeThinkingConfigRaw(rawTC)
			}
		}
	}

	if rawTools, ok := rawTop["tools"]; ok && len(rawTools) > 0 {
		out.Tools = decodeGeminiToolsRaw(rawTools)
	}
	if rawToolCfg, ok := rawTop["toolConfig"]; ok && len(rawToolCfg) > 0 {
		tc, allowed := decodeGeminiToolConfigRaw(rawToolCfg)
		out.ToolChoice = tc
		if len(allowed) > 0 && len(out.Tools) > 0 {
			allowedSet := make(map[string]struct{}, len(allowed))
			for _, name := range allowed {
				if name != "" {
					allowedSet[name] = struct{}{}
				}
			}
			if len(allowedSet) > 0 {
				filtered := make([]ir.ToolDef, 0, len(out.Tools))
				for _, td := range out.Tools {
					if _, keep := allowedSet[td.Name]; keep {
						filtered = append(filtered, td)
					}
				}
				out.Tools = filtered
			}
		}
	}

	out.RawExtras = ir.ExtractRawExtras(
		rawTop,
		"model", "systemInstruction", "system_instruction", "contents",
		"generationConfig", "tools", "toolConfig",
	)
	return out, nil
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("encode gemini request: nil canonical request")
	}

	model := strings.TrimPrefix(strings.TrimSpace(targetModel), "models/")
	if model == "" {
		model = strings.TrimPrefix(strings.TrimSpace(req.Model), "models/")
	}

	sameSource := req.SourceProtocol == "" || req.SourceProtocol == ir.ProtocolGemini
	out := make(map[string]any, 8)
	if sameSource {
		ir.MergeRawExtras(out, req.RawExtras,
			"model", "systemInstruction", "system_instruction", "contents",
			"generationConfig", "tools", "toolConfig",
		)
	}

	stripBilling := req.SourceProtocol == ir.ProtocolAnthropicMessages
	sysParts := make([]string, 0, len(req.SystemBlocks)+1)
	if s := ir.SystemBlocksText(req.SystemBlocks, stripBilling); s != "" {
		sysParts = append(sysParts, s)
	}

	leadingSys := 0
	for _, msg := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		if role != "system" && role != "developer" {
			break
		}
		leadingSys++
		if s := collectTextBlocks(msg.Blocks, stripBilling); s != "" {
			sysParts = append(sysParts, s)
		}
	}
	if len(sysParts) > 0 {
		out["systemInstruction"] = map[string]any{
			"role": "user",
			"parts": []any{
				map[string]any{"text": strings.Join(sysParts, "\n\n")},
			},
		}
	}

	// 收集全部 tool_use 的 callID -> name 映射，供 functionResponse 还原函数名
	toolNameByID := make(map[string]string)
	for _, msg := range req.Messages {
		for _, b := range msg.Blocks {
			if (b.Kind == ir.BlockToolUse || b.Kind == ir.BlockCustomTool) && b.ToolCallID != "" && b.ToolName != "" {
				toolNameByID[b.ToolCallID] = b.ToolName
			}
		}
	}

	contents := make([]map[string]any, 0, len(req.Messages))
	for i := leadingSys; i < len(req.Messages); i++ {
		msg := req.Messages[i]
		geminiRole := "user"
		if strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") || strings.EqualFold(strings.TrimSpace(msg.Role), "model") {
			geminiRole = "model"
		}
		parts := encodeBlocksToParts(msg.Blocks, toolNameByID, model, sameSource)
		if len(parts) == 0 {
			continue
		}
		if len(contents) > 0 && ir.AsString(contents[len(contents)-1]["role"]) == geminiRole {
			existing := ir.AsSlice(contents[len(contents)-1]["parts"])
			contents[len(contents)-1]["parts"] = append(existing, parts...)
		} else {
			contents = append(contents, map[string]any{
				"role":  geminiRole,
				"parts": parts,
			})
		}
	}
	out["contents"] = contents

	if genCfg := encodeGenerationConfig(req, model); len(genCfg) > 0 {
		out["generationConfig"] = genCfg
	}
	if len(req.Tools) > 0 {
		decls, err := encodeGeminiTools(req.Tools)
		if err != nil {
			return nil, err
		}
		if len(decls) > 0 {
			out["tools"] = []any{
				map[string]any{"functionDeclarations": decls},
			}
		}
	}
	if req.ToolChoice != nil {
		if tc := encodeGeminiToolChoice(req.ToolChoice); tc != nil {
			out["toolConfig"] = tc
		}
	}

	return json.Marshal(out)
}

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	rawTop, err := ir.DecodeRawMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}

	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(ir.RawString(rawTop["modelVersion"]))
	}
	id := ir.RawString(rawTop["responseId"])
	if id == "" {
		id = ir.NextSynthID("gem")
	}
	usage := extractUsageRaw(rawTop["usageMetadata"])

	if rawPF := bytes.TrimSpace(rawTop["promptFeedback"]); len(rawPF) > 0 && rawPF[0] == '{' {
		var pf struct {
			BlockReason string `json:"blockReason"`
		}
		if json.Unmarshal(rawPF, &pf) == nil && pf.BlockReason != "" {
			return &ir.CanonicalResponse{
				ID:         id,
				Model:      model,
				Role:       "assistant",
				Blocks:     []ir.ContentBlock{{Kind: ir.BlockText, Text: "Request blocked by Gemini safety filters: " + pf.BlockReason}},
				StopReason: "refusal",
				Usage:      usage,
			}, nil
		}
	}

	blocks := make([]ir.ContentBlock, 0, 4)
	hasToolUse := false
	finishReason := ""

	if rawCands := bytes.TrimSpace(rawTop["candidates"]); len(rawCands) > 0 && rawCands[0] == '[' {
		var candidates []struct {
			FinishReason string `json:"finishReason"`
			Content      *struct {
				Parts []json.RawMessage `json:"parts"`
			} `json:"content"`
		}
		if json.Unmarshal(rawCands, &candidates) == nil && len(candidates) > 0 {
			finishReason = candidates[0].FinishReason
			if candidates[0].Content != nil {
				blocks = decodePartsRaw(candidates[0].Content.Parts, map[string][]string{})
				for _, b := range blocks {
					if b.Kind == ir.BlockToolUse {
						hasToolUse = true
					}
				}
			}
		}
	}

	stopReason := "end_turn"
	switch finishReason {
	case "MAX_TOKENS":
		stopReason = "max_tokens"
	case "SAFETY", "RECITATION", "SPII", "BLOCKLIST", "PROHIBITED_CONTENT",
		"IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "LANGUAGE":
		stopReason = "refusal"
	default:
		if hasToolUse {
			stopReason = "tool_use"
		}
	}

	return &ir.CanonicalResponse{
		Unfinished: finishReason != "STOP",
		ID:         id,
		Model:      model,
		Role:       "assistant",
		Blocks:     blocks,
		StopReason: stopReason,
		Usage:      usage,
		RawExtras:  ir.ExtractRawExtras(rawTop, "responseId", "modelVersion", "candidates", "usageMetadata", "promptFeedback"),
	}, nil
}

func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, reqModel string) ([]byte, error) {
	if resp == nil {
		return nil, fmt.Errorf("encode gemini response: nil canonical response")
	}
	id := resp.ID
	if id == "" {
		id = ir.NextSynthID("gem")
	}
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = resp.Model
	}
	parts := encodeBlocksToParts(resp.Blocks, map[string]string{}, "", false)
	finishReason := "STOP"
	switch resp.StopReason {
	case "max_tokens":
		finishReason = "MAX_TOKENS"
	case "refusal":
		finishReason = "SAFETY"
	}

	candidatesTokens := resp.Usage.OutputTokens - resp.Usage.ReasoningTokens
	if candidatesTokens < 0 {
		candidatesTokens = 0
	}
	usageMeta := map[string]any{
		"promptTokenCount":     resp.Usage.InputTokens,
		"candidatesTokenCount": candidatesTokens,
		"totalTokenCount":      resp.Usage.InputTokens + resp.Usage.OutputTokens,
	}
	if resp.Usage.ReasoningTokens > 0 {
		usageMeta["thoughtsTokenCount"] = resp.Usage.ReasoningTokens
	}
	if resp.Usage.CacheReadTokens > 0 {
		usageMeta["cachedContentTokenCount"] = resp.Usage.CacheReadTokens
	}

	out := map[string]any{
		"responseId":   id,
		"modelVersion": model,
		"candidates": []any{
			map[string]any{
				"index": 0,
				"content": map[string]any{
					"role":  "model",
					"parts": parts,
				},
				"finishReason": finishReason,
			},
		},
		"usageMetadata": usageMeta,
	}
	return json.Marshal(out)
}

type geminiPartWire struct {
	Thought               bool   `json:"thought"`
	Text                  string `json:"text"`
	ThoughtSignature      string `json:"thoughtSignature"`
	ThoughtSignatureSnake string `json:"thought_signature"`
	InlineData            *struct {
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
	} `json:"inlineData"`
	FileData *struct {
		MimeType string `json:"mimeType"`
		FileURI  string `json:"fileUri"`
	} `json:"fileData"`
	FunctionCall *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
	FunctionResponse *struct {
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Response json.RawMessage `json:"response"`
	} `json:"functionResponse"`
}

func (p geminiPartWire) signature() string {
	if s := strings.TrimSpace(p.ThoughtSignature); s != "" {
		return s
	}
	return strings.TrimSpace(p.ThoughtSignatureSnake)
}

func decodePartsRaw(rawParts []json.RawMessage, pendingCallIDsByName map[string][]string) []ir.ContentBlock {
	blocks := make([]ir.ContentBlock, 0, len(rawParts))
	for _, rawPart := range rawParts {
		pb := bytes.TrimSpace(rawPart)
		if len(pb) == 0 || pb[0] != '{' {
			continue
		}
		var part geminiPartWire
		if json.Unmarshal(pb, &part) != nil {
			continue
		}
		sig := part.signature()
		if part.Thought {
			if part.Text != "" {
				blocks = append(blocks, ir.ContentBlock{
					Kind:             ir.BlockThinking,
					Thinking:         part.Text,
					ThoughtSignature: sig,
				})
			} else if sig != "" {
				if len(blocks) > 0 && blocks[len(blocks)-1].Kind == ir.BlockThinking && blocks[len(blocks)-1].ThoughtSignature == "" {
					blocks[len(blocks)-1].ThoughtSignature = sig
				} else {
					blocks = append(blocks, ir.ContentBlock{
						Kind:             ir.BlockThinking,
						ThoughtSignature: sig,
					})
				}
			}
			continue
		}
		if part.Text != "" {
			blocks = append(blocks, ir.ContentBlock{
				Kind:             ir.BlockText,
				Text:             part.Text,
				ThoughtSignature: sig,
			})
			continue
		}
		if sig != "" && part.InlineData == nil && part.FileData == nil && part.FunctionCall == nil && part.FunctionResponse == nil {
			blocks = append(blocks, ir.ContentBlock{
				Kind:             ir.BlockThinking,
				ThoughtSignature: sig,
			})
			continue
		}
		if part.InlineData != nil {
			if part.InlineData.Data != "" {
				mt := part.InlineData.MimeType
				if mt == "" {
					mt = "image/png"
				}
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockImage,
					SourceType: "base64",
					MediaType:  mt,
					Data:       part.InlineData.Data,
				})
			}
			continue
		}
		if part.FileData != nil {
			if part.FileData.FileURI != "" {
				mt := part.FileData.MimeType
				if mt == "" {
					mt = "image/png"
				}
				blocks = append(blocks, ir.ContentBlock{
					Kind:       ir.BlockImage,
					SourceType: "url",
					MediaType:  mt,
					URL:        part.FileData.FileURI,
				})
			}
			continue
		}
		if part.FunctionCall != nil {
			name := part.FunctionCall.Name
			callID := part.FunctionCall.ID
			if callID == "" {
				callID = ir.NextSynthID("toolu_gem")
			}
			pendingCallIDsByName[name] = append(pendingCallIDsByName[name], callID)
			blocks = append(blocks, ir.ContentBlock{
				Kind:             ir.BlockToolUse,
				ToolCallID:       callID,
				ToolName:         name,
				ToolInput:        ir.RawMapOrEmpty(part.FunctionCall.Args),
				ThoughtSignature: sig,
			})
			continue
		}
		if part.FunctionResponse != nil {
			name := part.FunctionResponse.Name
			callID := part.FunctionResponse.ID
			if callID == "" && len(pendingCallIDsByName[name]) > 0 {
				callID = pendingCallIDsByName[name][0]
				pendingCallIDsByName[name] = pendingCallIDsByName[name][1:]
			}
			if callID == "" {
				callID = ir.NextSynthID("toolu_gem")
			}
			respText := ""
			isErr := false
			if respMap := ir.RawMap(part.FunctionResponse.Response); respMap != nil {
				if r := ir.AsString(respMap["result"]); r != "" {
					respText = r
				} else if e := ir.AsString(respMap["error"]); e != "" {
					respText = e
					isErr = true
				} else if raw, merr := json.Marshal(respMap); merr == nil {
					respText = string(raw)
				}
			} else {
				respText = ir.RawExtractToolResultText(part.FunctionResponse.Response)
			}
			blocks = append(blocks, ir.ContentBlock{
				Kind:       ir.BlockToolResult,
				ToolCallID: callID,
				ToolName:   name,
				ToolOutput: respText,
				IsError:    isErr,
			})
			continue
		}
		copied := make([]byte, len(pb))
		copy(copied, pb)
		blocks = append(blocks, ir.ContentBlock{Kind: ir.BlockRaw, RawBlock: copied})
	}
	return blocks
}

// SkipThoughtSignatureValidator 为 Gemini 3 官方文档规定的跨协议无签名工具调用占位符。
const SkipThoughtSignatureValidator = "skip_thought_signature_validator"

// IsGemini3OrNewer 判断模型名是否为 Gemini 3+ 世代（需 thoughtSignature 校验与 thinkingLevel）。
func IsGemini3OrNewer(model string) bool {
	name := ir.BaseModelName(model)
	return strings.HasPrefix(name, "gemini-3") || strings.HasPrefix(name, "gemini-4")
}

// SupportsThinking 判断 Gemini 模型是否支持 thinkingConfig。
func SupportsThinking(model string) bool {
	name := ir.BaseModelName(model)
	if name == "" {
		return true
	}
	if strings.Contains(name, "embedding") || strings.Contains(name, "-tts") || strings.Contains(name, "-image") {
		return false
	}
	return strings.HasPrefix(name, "gemini-2.5") ||
		strings.HasPrefix(name, "gemini-3") ||
		strings.HasPrefix(name, "gemini-4") ||
		strings.Contains(name, "thinking")
}

// ClampThinkingBudget 将 Gemini 2.5 思考预算钳制到对应模型官方文档区间内。
func ClampThinkingBudget(model string, budget int64) int64 {
	name := ir.BaseModelName(model)
	switch {
	case strings.HasPrefix(name, "gemini-2.5-pro"):
		if budget < 128 {
			return 128
		}
		if budget > 32768 {
			return 32768
		}
		return budget
	case strings.HasPrefix(name, "gemini-2.5-flash-lite"):
		if budget <= 0 {
			return 0
		}
		if budget < 512 {
			return 512
		}
		if budget > 24576 {
			return 24576
		}
		return budget
	case strings.HasPrefix(name, "gemini-2.5-flash"):
		if budget < 0 {
			return 0
		}
		if budget > 24576 {
			return 24576
		}
		return budget
	default:
		return budget
	}
}

func encodeBlocksToParts(blocks []ir.ContentBlock, toolNameByID map[string]string, model string, sameSource bool) []any {
	parts := make([]any, 0, len(blocks))
	pendingThoughtSig := ""
	attachedTurnFC := false
	needsGemini3Sig := IsGemini3OrNewer(model)
	for _, b := range blocks {
		switch b.Kind {
		case ir.BlockThinking:
			if b.ThoughtSignature != "" {
				pendingThoughtSig = b.ThoughtSignature
			}
			if b.Thinking != "" {
				p := map[string]any{"thought": true, "text": b.Thinking}
				if b.ThoughtSignature != "" {
					p["thoughtSignature"] = b.ThoughtSignature
				}
				parts = append(parts, p)
			} else if b.ThoughtSignature != "" {
				parts = append(parts, map[string]any{"thought": true, "thoughtSignature": b.ThoughtSignature})
			}
		case ir.BlockText:
			if b.Text != "" {
				p := map[string]any{"text": b.Text}
				if b.ThoughtSignature != "" {
					p["thoughtSignature"] = b.ThoughtSignature
				}
				parts = append(parts, p)
			} else if b.ThoughtSignature != "" {
				parts = append(parts, map[string]any{"thought": true, "thoughtSignature": b.ThoughtSignature})
			}
		case ir.BlockImage:
			if b.SourceType == "url" || (b.URL != "" && b.Data == "") {
				if b.URL != "" {
					mt := b.MediaType
					if mt == "" {
						mt = "image/png"
					}
					parts = append(parts, map[string]any{
						"fileData": map[string]any{"mimeType": mt, "fileUri": b.URL},
					})
				}
			} else if b.Data != "" {
				mt := b.MediaType
				if mt == "" {
					mt = "image/png"
				}
				parts = append(parts, map[string]any{
					"inlineData": map[string]any{"mimeType": mt, "data": b.Data},
				})
			}
		case ir.BlockToolUse, ir.BlockCustomTool:
			args := b.ToolInput
			if b.Kind == ir.BlockCustomTool || b.IsCustom {
				args = map[string]any{"input": b.RawInput}
			} else if len(args) == 0 && b.RawInput != "" {
				args = ir.ParseJSONArguments(b.RawInput)
			}
			if args == nil {
				args = map[string]any{}
			}
			fc := map[string]any{
				"name": b.ToolName,
				"args": args,
			}
			if b.ToolCallID != "" && !strings.HasPrefix(b.ToolCallID, "toolu_synth_") && !strings.HasPrefix(b.ToolCallID, "toolu_gem_") {
				fc["id"] = b.ToolCallID
			}
			part := map[string]any{"functionCall": fc}
			sig := strings.TrimSpace(b.ThoughtSignature)
			if sig == "" && !attachedTurnFC && pendingThoughtSig != "" {
				sig = pendingThoughtSig
			}
			if sig == "" && !attachedTurnFC && needsGemini3Sig {
				sig = SkipThoughtSignatureValidator
			}
			if sig != "" {
				part["thoughtSignature"] = sig
			}
			attachedTurnFC = true
			parts = append(parts, part)
		case ir.BlockToolResult:
			name := b.ToolName
			if name == "" {
				name = toolNameByID[b.ToolCallID]
			}
			if name == "" {
				name = "tool"
			}
			respBody := map[string]any{"result": b.ToolOutput}
			if b.IsError {
				respBody = map[string]any{"error": b.ToolOutput}
			}
			fr := map[string]any{
				"name":     name,
				"response": respBody,
			}
			if b.ToolCallID != "" && !strings.HasPrefix(b.ToolCallID, "toolu_synth_") && !strings.HasPrefix(b.ToolCallID, "toolu_gem_") {
				fr["id"] = b.ToolCallID
			}
			parts = append(parts, map[string]any{"functionResponse": fr})
		case ir.BlockRaw:
			if sameSource && len(b.RawBlock) > 0 {
				copied := make([]byte, len(b.RawBlock))
				copy(copied, b.RawBlock)
				parts = append(parts, json.RawMessage(copied))
			}
		}
	}
	return parts
}

func decodeThinkingConfigRaw(raw json.RawMessage) *ir.ReasoningConfig {
	tc, err := ir.DecodeRawMap(raw)
	if err != nil {
		return nil
	}
	budget, hasBudget := ir.RawInt64(tc["thinkingBudget"])
	level := strings.ToLower(strings.TrimSpace(ir.RawString(tc["thinkingLevel"])))
	includeThoughts := ir.RawBool(tc["includeThoughts"])
	if hasBudget && budget == 0 && level == "" {
		disabled := false
		return &ir.ReasoningConfig{Enabled: &disabled}
	}
	enabled := true
	return &ir.ReasoningConfig{
		Enabled:         &enabled,
		Effort:          level,
		BudgetTokens:    budget,
		IncludeThoughts: includeThoughts || budget > 0 || level != "",
	}
}

func encodeGenerationConfig(req *ir.CanonicalRequest, model string) map[string]any {
	cfg := map[string]any{}
	if req.MaxTokens > 0 {
		cfg["maxOutputTokens"] = req.MaxTokens
	}
	if req.Temperature != nil {
		cfg["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		cfg["topP"] = *req.TopP
	}
	if req.TopK != nil {
		cfg["topK"] = *req.TopK
	}
	if len(req.StopSequences) > 0 {
		cfg["stopSequences"] = req.StopSequences
	}
	if tc := encodeThinkingConfig(req.Reasoning, model); len(tc) > 0 {
		cfg["thinkingConfig"] = tc
	}
	return cfg
}

func encodeThinkingConfig(r *ir.ReasoningConfig, model string) map[string]any {
	if r == nil || !SupportsThinking(model) {
		return nil
	}
	name := ir.BaseModelName(model)
	if r.Enabled != nil && !*r.Enabled {
		if strings.HasPrefix(name, "gemini-2.5-flash") {
			return map[string]any{"thinkingBudget": 0}
		}
		return nil
	}
	effort := ir.ResolveReasoningEffort(r)
	if effort == "" && r.BudgetTokens <= 0 {
		return nil
	}
	if IsGemini3OrNewer(name) {
		level := "high"
		switch effort {
		case "minimal":
			if strings.Contains(name, "pro") {
				level = "low"
			} else {
				level = "minimal"
			}
		case "low":
			level = "low"
		case "medium":
			if strings.HasPrefix(name, "gemini-3-pro") {
				level = "high"
			} else {
				level = "medium"
			}
		}
		return map[string]any{
			"thinkingLevel":   level,
			"includeThoughts": true,
		}
	}
	budget := r.BudgetTokens
	if budget <= 0 {
		switch effort {
		case "minimal", "low":
			budget = 1024
		case "medium":
			budget = 8192
		default:
			budget = 24576
		}
	}
	budget = ClampThinkingBudget(name, budget)
	return map[string]any{
		"thinkingBudget":  budget,
		"includeThoughts": true,
	}
}

func decodeGeminiToolsRaw(raw json.RawMessage) []ir.ToolDef {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '[' {
		return nil
	}
	var tools []struct {
		FunctionDeclarations []struct {
			Name                 string          `json:"name"`
			Description          string          `json:"description"`
			ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema"`
			ParametersSnake      json.RawMessage `json:"parameters_json_schema"`
			Parameters           json.RawMessage `json:"parameters"`
		} `json:"functionDeclarations"`
	}
	if json.Unmarshal(b, &tools) != nil {
		return nil
	}
	out := make([]ir.ToolDef, 0, len(tools))
	for _, tm := range tools {
		for _, decl := range tm.FunctionDeclarations {
			if decl.Name == "" {
				continue
			}
			schema := ir.RawMap(decl.ParametersJSONSchema)
			if len(schema) == 0 {
				schema = ir.RawMap(decl.ParametersSnake)
			}
			if len(schema) == 0 {
				schema = normalizeGeminiSchemaToJSONSchema(ir.RawMap(decl.Parameters))
			}
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			out = append(out, ir.ToolDef{
				Kind:        "function",
				Name:        decl.Name,
				Description: decl.Description,
				InputSchema: schema,
			})
		}
	}
	return out
}

func encodeGeminiTools(tools []ir.ToolDef) ([]any, error) {
	decls := make([]any, 0, len(tools))
	budget := NewSchemaBudget(MaxRequestSchemaBytes)
	for _, t := range tools {
		if t.Kind == "BatchTool" || t.Name == "" {
			continue
		}
		decl := map[string]any{"name": t.Name}
		if t.Kind == "custom" {
			desc, schema := ir.BuildCustomToolSchema(t)
			if desc != "" {
				decl["description"] = desc
			}
			params, err := SanitizeSchemaWithBudget(schema, budget)
			if err != nil {
				return nil, err
			}
			decl["parameters"] = params
		} else {
			if t.Description != "" {
				decl["description"] = t.Description
			}
			if len(t.InputSchema) > 0 {
				params, err := SanitizeSchemaWithBudget(t.InputSchema, budget)
				if err != nil {
					return nil, err
				}
				decl["parameters"] = params
			}
		}
		decls = append(decls, decl)
	}
	return decls, nil
}

func decodeGeminiToolConfigRaw(raw json.RawMessage) (*ir.ToolChoice, []string) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || b[0] != '{' {
		return nil, nil
	}
	var toolCfg struct {
		FunctionCallingConfig *struct {
			Mode                 string   `json:"mode"`
			AllowedFunctionNames []string `json:"allowedFunctionNames"`
		} `json:"functionCallingConfig"`
	}
	if json.Unmarshal(b, &toolCfg) != nil || toolCfg.FunctionCallingConfig == nil {
		return nil, nil
	}
	fcc := toolCfg.FunctionCallingConfig
	switch strings.ToUpper(fcc.Mode) {
	case "AUTO", "VALIDATED":
		// Gemini VALIDATED 模式允许自然语言输出或符合白名单/Schema 校验的函数调用，不等价于强制调用函数
		return &ir.ToolChoice{Mode: "auto"}, fcc.AllowedFunctionNames
	case "NONE":
		return &ir.ToolChoice{Mode: "none"}, nil
	case "ANY":
		if len(fcc.AllowedFunctionNames) == 1 && fcc.AllowedFunctionNames[0] != "" {
			return &ir.ToolChoice{Mode: "tool", ToolName: fcc.AllowedFunctionNames[0], ToolKind: "function"}, fcc.AllowedFunctionNames
		}
		return &ir.ToolChoice{Mode: "any"}, fcc.AllowedFunctionNames
	default:
		return nil, nil
	}
}

func encodeGeminiToolChoice(tc *ir.ToolChoice) map[string]any {
	if tc == nil || tc.Mode == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(tc.Mode)) {
	case "auto":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "AUTO"}}
	case "any", "required":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "ANY"}}
	case "none":
		return map[string]any{"functionCallingConfig": map[string]any{"mode": "NONE"}}
	case "tool", "function", "custom":
		if tc.ToolName == "" {
			return nil
		}
		return map[string]any{
			"functionCallingConfig": map[string]any{
				"mode":                 "ANY",
				"allowedFunctionNames": []string{tc.ToolName},
			},
		}
	default:
		return nil
	}
}

const (
	maxGeminiSchemaDepth         = 32
	maxGeminiSchemaNodes         = 2048
	maxGeminiSchemaRefExpansions = 64
	// MaxToolSchemaBytes 单个工具 Schema 展开与清洗后的估算字节上限（防止大描述/大枚举经 $ref 重复放大内存）。
	MaxToolSchemaBytes = 256 * 1024
	// MaxRequestSchemaBytes 单个请求所有工具共享的 Schema 总字节预算，远低于网关 32 MiB 限制。
	MaxRequestSchemaBytes = 4 * 1024 * 1024
)

// SchemaBudget counts serialized parameter bytes across one request.
type SchemaBudget struct {
	bytes, maxBytes int
}

func NewSchemaBudget(maxBytes int) *SchemaBudget {
	return &SchemaBudget{maxBytes: maxBytes}
}

type schemaExpansion struct {
	nodes, refs, remaining int
	err                    error
}

func (b *schemaExpansion) charge(n int) bool {
	b.remaining -= n
	if b.remaining < 0 {
		b.err = fmt.Errorf("Gemini tool schema exceeds byte limit")
	}
	return b.err == nil
}

func (b *schemaExpansion) chargeValue(v any) bool {
	if s, ok := v.(string); ok && len(s) > b.remaining {
		return b.charge(len(s))
	}
	raw, err := json.Marshal(v)
	if err != nil {
		b.err = err
		return false
	}
	return b.charge(len(raw))
}

func SanitizeSchema(schema map[string]any) (map[string]any, error) {
	return SanitizeSchemaWithBudget(schema, NewSchemaBudget(MaxToolSchemaBytes))
}

func SanitizeSchemaWithBudget(schema map[string]any, budget *SchemaBudget) (map[string]any, error) {
	limit := min(MaxToolSchemaBytes, budget.maxBytes-budget.bytes)
	expansion := &schemaExpansion{remaining: limit}
	res := sanitizeSchemaNode(schema, collectSchemaDefs(schema), nil, 0, expansion)
	if expansion.err != nil {
		return nil, expansion.err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("Gemini tool schema exceeds byte limit")
	}
	budget.bytes += len(raw)
	return res, nil
}

func collectSchemaDefs(root map[string]any) map[string]map[string]any {
	if len(root) == 0 {
		return nil
	}
	var defs map[string]map[string]any
	for _, key := range []string{"$defs", "definitions"} {
		m := ir.AsMap(root[key])
		if len(m) == 0 {
			continue
		}
		if defs == nil {
			defs = make(map[string]map[string]any, len(m))
		}
		for name, raw := range m {
			if dm := ir.AsMap(raw); dm != nil {
				defs[name] = dm
			}
		}
	}
	return defs
}

func resolveLocalRef(ref string, defs map[string]map[string]any) map[string]any {
	if len(defs) == 0 {
		return nil
	}
	for _, prefix := range []string{"#/$defs/", "#/definitions/"} {
		if strings.HasPrefix(ref, prefix) {
			return defs[strings.TrimPrefix(ref, prefix)]
		}
	}
	return nil
}

func sanitizeSchemaNode(schema map[string]any, defs map[string]map[string]any, visited map[string]bool, depth int, budget *schemaExpansion) map[string]any {
	if depth >= maxGeminiSchemaDepth || budget.nodes >= maxGeminiSchemaNodes {
		budget.err = fmt.Errorf("Gemini tool schema exceeds depth or node limit")
		return nil
	}
	budget.nodes++
	if ref := strings.TrimSpace(ir.AsString(schema["$ref"])); ref != "" {
		if target := resolveLocalRef(ref, defs); target != nil && !visited[ref] {
			if budget.refs >= maxGeminiSchemaRefExpansions {
				budget.err = fmt.Errorf("Gemini tool schema exceeds reference limit")
				return nil
			}
			budget.refs++
			nextVisited := make(map[string]bool, len(visited)+1)
			for k, v := range visited {
				nextVisited[k] = v
			}
			nextVisited[ref] = true
			merged := make(map[string]any, len(target)+len(schema))
			for k, v := range target {
				merged[k] = v
			}
			for k, v := range schema {
				if k != "$ref" {
					merged[k] = v
				}
			}
			return sanitizeSchemaNode(merged, defs, nextVisited, depth+1, budget)
		}
		budget.err = fmt.Errorf("Gemini tool schema contains an unresolved or recursive reference")
		return nil
	}

	out := make(map[string]any, len(schema))
	for k, v := range schema {
		if budget.err != nil {
			break
		}
		switch k {
		case "$schema", "additionalProperties", "$defs", "definitions", "$ref",
			"exclusiveMinimum", "exclusiveMaximum", "$id", "default",
			"propertyNames", "patternProperties", "examples", "title":
			continue
		case "const":
			s := fmt.Sprint(v)
			if !budget.chargeValue(s) {
				continue
			}
			out["enum"] = []any{s}
			if _, hasType := schema["type"]; !hasType {
				out["type"] = "string"
			}
			continue
		case "enum":
			if arr := ir.AsSlice(v); len(arr) > 0 {
				vals := make([]any, 0, min(len(arr), 256))
				for _, item := range arr {
					if item != nil {
						s := fmt.Sprint(item)
						if !budget.chargeValue(s) {
							break
						}
						vals = append(vals, s)
					}
				}
				if len(vals) > 0 {
					out["enum"] = vals
					if _, hasType := schema["type"]; !hasType {
						out["type"] = "string"
					}
				}
			}
			continue
		case "format":
			if f := strings.TrimSpace(ir.AsString(v)); f == "enum" || f == "date-time" {
				if budget.charge(len(k) + len(f) + 6) {
					out["format"] = f
				}
			}
			continue
		case "type":
			if arr := ir.AsSlice(v); len(arr) > 0 {
				var primary string
				nullable := false
				for _, item := range arr {
					s := ir.AsString(item)
					if s == "null" {
						nullable = true
					} else if primary == "" {
						primary = s
					}
				}
				if primary != "" && budget.charge(len(primary)+12) {
					out["type"] = primary
				}
				if nullable {
					out["nullable"] = true
				}
				continue
			}
		case "properties":
			if props := ir.AsMap(v); props != nil {
				cleaned := make(map[string]any, min(len(props), maxGeminiSchemaNodes))
				for pk, pv := range props {
					if budget.err != nil {
						break
					}
					if !budget.chargeValue(pk) {
						break
					}
					if pm := ir.AsMap(pv); pm != nil {
						cleaned[pk] = sanitizeSchemaNode(pm, defs, visited, depth+1, budget)
					} else {
						if budget.chargeValue(pv) {
							cleaned[pk] = pv
						}
					}
				}
				out["properties"] = cleaned
				continue
			}
		case "items":
			if im := ir.AsMap(v); im != nil {
				out["items"] = sanitizeSchemaNode(im, defs, visited, depth+1, budget)
				continue
			}
		case "anyOf", "oneOf", "allOf":
			if list := ir.AsSlice(v); len(list) > 0 {
				cleaned := make([]any, 0, min(len(list), maxGeminiSchemaNodes))
				for _, elem := range list {
					if budget.err != nil {
						break
					}
					if em := ir.AsMap(elem); em != nil {
						cleaned = append(cleaned, sanitizeSchemaNode(em, defs, visited, depth+1, budget))
					}
				}
				if len(cleaned) > 0 {
					out[k] = cleaned
				}
				continue
			}
		}
		if !budget.chargeValue(k) || !budget.chargeValue(v) {
			return nil
		}
		out[k] = v
	}

	if props := ir.AsMap(out["properties"]); len(props) > 0 {
		if reqRaw := ir.AsSlice(out["required"]); len(reqRaw) > 0 {
			pruned := make([]any, 0, len(reqRaw))
			for _, r := range reqRaw {
				if name := ir.AsString(r); name != "" {
					if _, exists := props[name]; exists {
						pruned = append(pruned, name)
					}
				}
			}
			if len(pruned) > 0 {
				out["required"] = pruned
			} else {
				delete(out, "required")
			}
		}
	}
	if strings.EqualFold(ir.AsString(out["type"]), "array") {
		if _, hasItems := out["items"]; !hasItems {
			out["items"] = map[string]any{"type": "string"}
		}
	}
	return out
}

func normalizeGeminiSchemaToJSONSchema(schema map[string]any) map[string]any {
	if len(schema) == 0 {
		return nil
	}
	out := make(map[string]any, len(schema))
	for k, v := range schema {
		switch k {
		case "type":
			if s, ok := v.(string); ok {
				out[k] = strings.ToLower(strings.TrimSpace(s))
			} else {
				out[k] = v
			}
		case "properties":
			if props := ir.AsMap(v); props != nil {
				normProps := make(map[string]any, len(props))
				for pk, pv := range props {
					if pm := ir.AsMap(pv); pm != nil {
						normProps[pk] = normalizeGeminiSchemaToJSONSchema(pm)
					} else {
						normProps[pk] = pv
					}
				}
				out[k] = normProps
			}
		case "items":
			if im := ir.AsMap(v); im != nil {
				out[k] = normalizeGeminiSchemaToJSONSchema(im)
			} else {
				out[k] = v
			}
		case "anyOf", "oneOf", "allOf":
			if list := ir.AsSlice(v); len(list) > 0 {
				normList := make([]any, 0, len(list))
				for _, elem := range list {
					if em := ir.AsMap(elem); em != nil {
						normList = append(normList, normalizeGeminiSchemaToJSONSchema(em))
					} else {
						normList = append(normList, elem)
					}
				}
				out[k] = normList
			}
		default:
			out[k] = v
		}
	}
	return out
}

func collectTextBlocks(blocks []ir.ContentBlock, stripBilling bool) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind != ir.BlockText || b.Text == "" {
			continue
		}
		t := b.Text
		if stripBilling && len(parts) == 0 {
			t = ir.StripLeadingBillingHeader(t)
		}
		if t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.StreamUsageExtractor = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
)
