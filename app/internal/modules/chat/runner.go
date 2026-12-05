package chatarena

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"agent_deck/internal/core/config"
	"agent_deck/internal/kit/devnet"
)

const (
	defaultAnthropicMaxTokens = 4096
	defaultAnthropicVersion   = "2023-06-01"
	maxErrorBodyPreviewBytes  = 4096
)

var (
	defaultClientOnce sync.Once
	defaultHTTPClient *http.Client
)

func sharedStreamingHTTPClient() *http.Client {
	defaultClientOnce.Do(func() {
		transport := &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:          64,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: 120 * time.Second,
			ExpectContinueTimeout: 2 * time.Second,
		}
		defaultHTTPClient = &http.Client{
			Transport: devnet.WrapTransport(devnet.SourceHTTP, transport),
		}
	})
	return defaultHTTPClient
}

// RunArenaConcurrent executes multiple Arena columns concurrently and returns results in column order.
func RunArenaConcurrent(
	ctx context.Context,
	cols []ArenaColumn,
	messages []ArenaMessage,
	onDelta func(colID, chunk string),
	onDone func(resp ArenaResponse),
) []ArenaResponse {
	if len(cols) == 0 {
		return nil
	}
	results := make([]ArenaResponse, len(cols))
	var wg sync.WaitGroup
	wg.Add(len(cols))
	for i, col := range cols {
		idx := i
		c := col
		go func() {
			defer wg.Done()
			resp := RunColumnStream(ctx, c, messages, func(chunk string) {
				if onDelta != nil && chunk != "" {
					onDelta(c.ID, chunk)
				}
			})
			results[idx] = resp
			if onDone != nil {
				onDone(resp)
			}
		}()
	}
	wg.Wait()
	return results
}

// RunColumnStream executes a single streaming model completion against either the local
// AgentDeck gateway or a direct OpenAI Chat / OpenAI & Grok Responses / Anthropic Messages / Gemini upstream.
func RunColumnStream(
	ctx context.Context,
	col ArenaColumn,
	messages []ArenaMessage,
	onDelta func(chunk string),
) ArenaResponse {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	resp := ArenaResponse{
		ColumnID: col.ID,
		Model:    strings.TrimSpace(col.Model),
	}

	finish := func(err error) ArenaResponse {
		resp.TotalMs = time.Since(start).Milliseconds()
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				resp.Canceled = true
				resp.Error = context.Canceled.Error()
			} else {
				resp.Error = err.Error()
			}
		} else {
			if resp.InputTokens <= 0 {
				resp.InputTokens = estimateMessagesTokens(messages)
			}
			if resp.OutputTokens <= 0 && resp.Content != "" {
				resp.OutputTokens = estimateTextTokens(resp.Content)
			}
		}
		resp.EstCostUSD = EstimateCostUSD(resp.Model, resp.InputTokens, resp.OutputTokens)
		resp.Done = true
		return resp
	}

	if strings.TrimSpace(col.BaseURL) == "" {
		return finish(errors.New("endpoint base URL is empty"))
	}
	if strings.TrimSpace(col.Model) == "" {
		return finish(errors.New("model name is empty"))
	}

	var (
		gotFirst bool
		outBuf   strings.Builder
	)
	emit := func(chunk string) {
		if chunk == "" {
			return
		}
		if !gotFirst {
			gotFirst = true
			resp.TTFTMs = time.Since(start).Milliseconds()
		}
		outBuf.WriteString(chunk)
		if onDelta != nil {
			onDelta(chunk)
		}
	}

	client := col.HTTPClient
	if client == nil {
		client = sharedStreamingHTTPClient()
	}

	proto := appcfg.Protocol(strings.TrimSpace(string(col.Protocol)))
	if proto == "" {
		proto = appcfg.ProtocolOpenAIChat
	}

	var (
		inTok  int64
		outTok int64
		err    error
	)
	switch proto {
	case appcfg.ProtocolAnthropicMessages:
		inTok, outTok, err = streamAnthropicMessages(ctx, client, col, messages, emit)
	case appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGrokResponses:
		inTok, outTok, err = streamOpenAIResponses(ctx, client, col, messages, emit)
	case appcfg.ProtocolGemini:
		inTok, outTok, err = streamGeminiGenerate(ctx, client, col, messages, emit)
	default:
		inTok, outTok, err = streamOpenAIChat(ctx, client, col, messages, emit)
	}

	resp.Content = outBuf.String()
	resp.InputTokens = inTok
	resp.OutputTokens = outTok
	return finish(err)
}

func streamOpenAIChat(
	ctx context.Context,
	client *http.Client,
	col ArenaColumn,
	messages []ArenaMessage,
	emit func(string),
) (int64, int64, error) {
	endpoint := buildOpenAIChatURL(col.BaseURL)
	payloadMsgs := make([]map[string]string, 0, len(messages))
	for _, m := range messages {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "user"
		}
		payloadMsgs = append(payloadMsgs, map[string]string{
			"role":    role,
			"content": m.Content,
		})
	}
	bodyMap := map[string]any{
		"model":    strings.TrimSpace(col.Model),
		"messages": payloadMsgs,
		"stream":   true,
		"stream_options": map[string]any{
			"include_usage": true,
		},
	}
	if col.Temperature > 0 {
		bodyMap["temperature"] = col.Temperature
	}
	if col.MaxTokens > 0 {
		bodyMap["max_tokens"] = col.MaxTokens
	}
	rawReq, err := json.Marshal(bodyMap)
	if err != nil {
		return 0, 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if key := strings.TrimSpace(col.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	applyExtraHeaders(req, col.ExtraHeaders)

	httpResp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer closeWithCancelWatch(ctx, httpResp.Body)()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return 0, 0, formatHTTPError(httpResp)
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
		if rerr != nil {
			return 0, 0, rerr
		}
		var parsed struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				Text string `json:"text"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
				InputTokens      int64 `json:"input_tokens"`
				OutputTokens     int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return 0, 0, fmt.Errorf("decode openai response: %w", err)
		}
		if len(parsed.Choices) > 0 {
			text := parsed.Choices[0].Message.Content
			if text == "" {
				text = parsed.Choices[0].Text
			}
			emit(text)
		}
		inTok := firstPositive(parsed.Usage.PromptTokens, parsed.Usage.InputTokens)
		outTok := firstPositive(parsed.Usage.CompletionTokens, parsed.Usage.OutputTokens)
		return inTok, outTok, nil
	}

	var inTok, outTok int64
	err = readSSEEvents(ctx, httpResp.Body, func(_ string, data string) error {
		trimmed := strings.TrimSpace(data)
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		var chunk struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				Text string `json:"text"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
				InputTokens      int64 `json:"input_tokens"`
				OutputTokens     int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if uerr := json.Unmarshal([]byte(trimmed), &chunk); uerr != nil {
			return nil
		}
		if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" {
			return errors.New(strings.TrimSpace(chunk.Error.Message))
		}
		if len(chunk.Choices) > 0 {
			text := chunk.Choices[0].Delta.Content
			if text == "" {
				text = chunk.Choices[0].Text
			}
			if text != "" {
				emit(text)
			}
		}
		if chunk.Usage != nil {
			if v := firstPositive(chunk.Usage.PromptTokens, chunk.Usage.InputTokens); v > 0 {
				inTok = v
			}
			if v := firstPositive(chunk.Usage.CompletionTokens, chunk.Usage.OutputTokens); v > 0 {
				outTok = v
			}
		}
		return nil
	})
	return inTok, outTok, err
}

type responsesUsage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
}

type responsesErrorObj struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

type responsesPayload struct {
	Status     string             `json:"status"`
	OutputText string             `json:"output_text"`
	Error      *responsesErrorObj `json:"error"`
	Output     []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
	} `json:"output"`
	Usage *responsesUsage `json:"usage"`
}

func extractResponsesPayloadText(p *responsesPayload) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	for _, item := range p.Output {
		if len(item.Content) > 0 {
			for _, part := range item.Content {
				if part.Text != "" {
					b.WriteString(part.Text)
				} else if part.Refusal != "" {
					b.WriteString(part.Refusal)
				}
			}
			continue
		}
		if item.Text != "" {
			b.WriteString(item.Text)
		}
	}
	if b.Len() > 0 {
		return b.String()
	}
	return p.OutputText
}

func applyResponsesUsage(u *responsesUsage, inTok, outTok *int64) {
	if u == nil {
		return
	}
	if v := firstPositive(u.InputTokens, u.PromptTokens); v > 0 {
		*inTok = v
	}
	if v := firstPositive(u.OutputTokens, u.CompletionTokens); v > 0 {
		*outTok = v
	}
}

func extractResponsesError(primary, secondary *responsesErrorObj, fallbackMsg, defaultMsg string) error {
	for _, e := range []*responsesErrorObj{primary, secondary} {
		if e == nil {
			continue
		}
		if msg := strings.TrimSpace(e.Message); msg != "" {
			return errors.New(msg)
		}
		if code := strings.TrimSpace(e.Code); code != "" {
			return errors.New(code)
		}
	}
	if msg := strings.TrimSpace(fallbackMsg); msg != "" {
		return errors.New(msg)
	}
	return errors.New(defaultMsg)
}

func streamOpenAIResponses(
	ctx context.Context,
	client *http.Client,
	col ArenaColumn,
	messages []ArenaMessage,
	emit func(string),
) (int64, int64, error) {
	endpoint := buildOpenAIResponsesURL(col.BaseURL)
	var instructionsParts []string
	inputItems := make([]map[string]string, 0, len(messages))
	for _, m := range messages {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" || role == "developer" {
			instructionsParts = append(instructionsParts, strings.TrimSpace(m.Content))
			continue
		}
		if role != "assistant" {
			role = "user"
		}
		inputItems = append(inputItems, map[string]string{
			"role":    role,
			"content": m.Content,
		})
	}
	bodyMap := map[string]any{
		"model":  strings.TrimSpace(col.Model),
		"input":  inputItems,
		"stream": true,
	}
	if len(instructionsParts) > 0 {
		bodyMap["instructions"] = strings.Join(instructionsParts, "\n\n")
	}
	if col.Temperature > 0 {
		bodyMap["temperature"] = col.Temperature
	}
	if col.MaxTokens > 0 {
		bodyMap["max_output_tokens"] = col.MaxTokens
	}
	rawReq, err := json.Marshal(bodyMap)
	if err != nil {
		return 0, 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if key := strings.TrimSpace(col.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	applyExtraHeaders(req, col.ExtraHeaders)

	httpResp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer closeWithCancelWatch(ctx, httpResp.Body)()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return 0, 0, formatHTTPError(httpResp)
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
		if rerr != nil {
			return 0, 0, rerr
		}
		var parsed responsesPayload
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return 0, 0, fmt.Errorf("decode responses api response: %w", err)
		}
		if parsed.Error != nil && (strings.TrimSpace(parsed.Error.Message) != "" || strings.TrimSpace(parsed.Error.Code) != "") {
			return 0, 0, extractResponsesError(parsed.Error, nil, "", "responses api error")
		}
		if strings.EqualFold(strings.TrimSpace(parsed.Status), "failed") {
			return 0, 0, extractResponsesError(parsed.Error, nil, "", "responses api failed")
		}
		if text := extractResponsesPayloadText(&parsed); text != "" {
			emit(text)
		}
		var inTok, outTok int64
		applyResponsesUsage(parsed.Usage, &inTok, &outTok)
		return inTok, outTok, nil
	}

	var (
		inTok, outTok    int64
		emittedAny       bool
		sawTerminalEvent bool
	)
	emitText := func(s string) {
		if s == "" {
			return
		}
		emittedAny = true
		emit(s)
	}

	err = readSSEEvents(ctx, httpResp.Body, func(eventName string, data string) error {
		trimmed := strings.TrimSpace(data)
		if trimmed == "" {
			return nil
		}
		if trimmed == "[DONE]" {
			sawTerminalEvent = true
			return nil
		}
		var ev struct {
			Type     string             `json:"type"`
			Delta    string             `json:"delta"`
			Text     string             `json:"text"`
			Message  string             `json:"message"`
			Error    *responsesErrorObj `json:"error"`
			Usage    *responsesUsage    `json:"usage"`
			Response *responsesPayload  `json:"response"`
		}
		if uerr := json.Unmarshal([]byte(trimmed), &ev); uerr != nil {
			return nil
		}
		evType := strings.TrimSpace(ev.Type)
		if evType == "" {
			evType = strings.TrimSpace(eventName)
		}

		switch evType {
		case "response.output_text.delta":
			if ev.Delta != "" {
				emitText(ev.Delta)
			}
		case "response.output_text.done":
			if !emittedAny && ev.Text != "" {
				emitText(ev.Text)
			}
		case "response.refusal.delta":
			if ev.Delta != "" {
				emitText(ev.Delta)
			}
		case "response.completed", "response.done", "response.incomplete":
			sawTerminalEvent = true
			if ev.Response != nil {
				if ev.Response.Error != nil && (strings.TrimSpace(ev.Response.Error.Message) != "" || strings.TrimSpace(ev.Response.Error.Code) != "") {
					return extractResponsesError(ev.Response.Error, ev.Error, ev.Message, "responses stream error")
				}
				if strings.EqualFold(strings.TrimSpace(ev.Response.Status), "failed") {
					return extractResponsesError(ev.Response.Error, ev.Error, ev.Message, "responses stream failed")
				}
				applyResponsesUsage(ev.Response.Usage, &inTok, &outTok)
				if !emittedAny {
					if text := extractResponsesPayloadText(ev.Response); text != "" {
						emitText(text)
					}
				}
			}
			applyResponsesUsage(ev.Usage, &inTok, &outTok)
		case "response.failed":
			var respErr *responsesErrorObj
			if ev.Response != nil {
				respErr = ev.Response.Error
			}
			return extractResponsesError(respErr, ev.Error, ev.Message, "responses stream failed")
		case "error":
			var respErr *responsesErrorObj
			if ev.Response != nil {
				respErr = ev.Response.Error
			}
			return extractResponsesError(ev.Error, respErr, ev.Message, "responses stream error")
		default:
			if ev.Error != nil && (strings.TrimSpace(ev.Error.Message) != "" || strings.TrimSpace(ev.Error.Code) != "") {
				return extractResponsesError(ev.Error, nil, ev.Message, "responses stream error")
			}
			if ev.Response != nil && ev.Response.Usage != nil {
				applyResponsesUsage(ev.Response.Usage, &inTok, &outTok)
			}
			applyResponsesUsage(ev.Usage, &inTok, &outTok)
		}
		return nil
	})
	if err == nil && !sawTerminalEvent {
		return inTok, outTok, errors.New("responses stream ended prematurely before completion event")
	}
	return inTok, outTok, err
}

func streamAnthropicMessages(
	ctx context.Context,
	client *http.Client,
	col ArenaColumn,
	messages []ArenaMessage,
	emit func(string),
) (int64, int64, error) {
	endpoint := buildAnthropicMessagesURL(col.BaseURL)
	var systemParts []string
	payloadMsgs := make([]map[string]string, 0, len(messages))
	for _, m := range messages {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" {
			systemParts = append(systemParts, strings.TrimSpace(m.Content))
			continue
		}
		if role != "assistant" {
			role = "user"
		}
		payloadMsgs = append(payloadMsgs, map[string]string{
			"role":    role,
			"content": m.Content,
		})
	}
	maxTok := col.MaxTokens
	if maxTok <= 0 {
		maxTok = defaultAnthropicMaxTokens
	}
	bodyMap := map[string]any{
		"model":      strings.TrimSpace(col.Model),
		"messages":   payloadMsgs,
		"max_tokens": maxTok,
		"stream":     true,
	}
	if len(systemParts) > 0 {
		bodyMap["system"] = strings.Join(systemParts, "\n\n")
	}
	if col.Temperature > 0 {
		bodyMap["temperature"] = col.Temperature
	}
	rawReq, err := json.Marshal(bodyMap)
	if err != nil {
		return 0, 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("anthropic-version", defaultAnthropicVersion)
	if key := strings.TrimSpace(col.APIKey); key != "" {
		req.Header.Set("x-api-key", key)
	}
	applyExtraHeaders(req, col.ExtraHeaders)

	httpResp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer closeWithCancelWatch(ctx, httpResp.Body)()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return 0, 0, formatHTTPError(httpResp)
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
		if rerr != nil {
			return 0, 0, rerr
		}
		var parsed struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Usage struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return 0, 0, fmt.Errorf("decode anthropic response: %w", err)
		}
		for _, blk := range parsed.Content {
			if blk.Text != "" {
				emit(blk.Text)
			}
		}
		return parsed.Usage.InputTokens, parsed.Usage.OutputTokens, nil
	}

	var inTok, outTok int64
	err = readSSEEvents(ctx, httpResp.Body, func(eventName string, data string) error {
		trimmed := strings.TrimSpace(data)
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		var env struct {
			Type  string `json:"type"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Message *struct {
				Usage *struct {
					InputTokens              int64 `json:"input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Delta *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
			Usage *struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		}
		if uerr := json.Unmarshal([]byte(trimmed), &env); uerr != nil {
			return nil
		}
		evType := env.Type
		if evType == "" {
			evType = eventName
		}
		switch evType {
		case "error":
			if env.Error != nil && strings.TrimSpace(env.Error.Message) != "" {
				return errors.New(strings.TrimSpace(env.Error.Message))
			}
			return errors.New("anthropic stream error")
		case "message_start":
			if env.Message != nil && env.Message.Usage != nil {
				u := env.Message.Usage
				inTok = u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
				if u.OutputTokens > 0 {
					outTok = u.OutputTokens
				}
			}
		case "content_block_delta":
			if env.Delta != nil && env.Delta.Text != "" {
				emit(env.Delta.Text)
			}
		case "message_delta":
			if env.Usage != nil {
				if env.Usage.InputTokens > 0 && inTok == 0 {
					inTok = env.Usage.InputTokens
				}
				if env.Usage.OutputTokens > 0 {
					outTok = env.Usage.OutputTokens
				}
			}
		}
		return nil
	})
	return inTok, outTok, err
}

func streamGeminiGenerate(
	ctx context.Context,
	client *http.Client,
	col ArenaColumn,
	messages []ArenaMessage,
	emit func(string),
) (int64, int64, error) {
	endpoint := buildGeminiStreamURL(col.BaseURL, col.Model)
	var systemParts []string
	contents := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role == "system" {
			systemParts = append(systemParts, strings.TrimSpace(m.Content))
			continue
		}
		gemRole := "user"
		if role == "assistant" || role == "model" {
			gemRole = "model"
		}
		contents = append(contents, map[string]any{
			"role":  gemRole,
			"parts": []map[string]string{{"text": m.Content}},
		})
	}
	bodyMap := map[string]any{
		"contents": contents,
	}
	if len(systemParts) > 0 {
		bodyMap["systemInstruction"] = map[string]any{
			"parts": []map[string]string{{"text": strings.Join(systemParts, "\n\n")}},
		}
	}
	genCfg := map[string]any{}
	if col.Temperature > 0 {
		genCfg["temperature"] = col.Temperature
	}
	if col.MaxTokens > 0 {
		genCfg["maxOutputTokens"] = col.MaxTokens
	}
	if len(genCfg) > 0 {
		bodyMap["generationConfig"] = genCfg
	}
	rawReq, err := json.Marshal(bodyMap)
	if err != nil {
		return 0, 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if key := strings.TrimSpace(col.APIKey); key != "" {
		req.Header.Set("x-goog-api-key", key)
	}
	applyExtraHeaders(req, col.ExtraHeaders)

	httpResp, err := client.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer closeWithCancelWatch(ctx, httpResp.Body)()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return 0, 0, formatHTTPError(httpResp)
	}

	var inTok, outTok int64
	parseChunk := func(raw string) error {
		var chunk struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			UsageMetadata *struct {
				PromptTokenCount     int64 `json:"promptTokenCount"`
				CandidatesTokenCount int64 `json:"candidatesTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
			return nil
		}
		if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" {
			return errors.New(strings.TrimSpace(chunk.Error.Message))
		}
		if len(chunk.Candidates) > 0 {
			for _, part := range chunk.Candidates[0].Content.Parts {
				if part.Text != "" {
					emit(part.Text)
				}
			}
		}
		if chunk.UsageMetadata != nil {
			if chunk.UsageMetadata.PromptTokenCount > 0 {
				inTok = chunk.UsageMetadata.PromptTokenCount
			}
			if chunk.UsageMetadata.CandidatesTokenCount > 0 {
				outTok = chunk.UsageMetadata.CandidatesTokenCount
			}
		}
		return nil
	}

	ct := strings.ToLower(httpResp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		raw, rerr := io.ReadAll(io.LimitReader(httpResp.Body, 4<<20))
		if rerr != nil {
			return 0, 0, rerr
		}
		if err := parseChunk(string(raw)); err != nil {
			return inTok, outTok, err
		}
		return inTok, outTok, nil
	}

	err = readSSEEvents(ctx, httpResp.Body, func(_ string, data string) error {
		trimmed := strings.TrimSpace(data)
		if trimmed == "" || trimmed == "[DONE]" {
			return nil
		}
		return parseChunk(trimmed)
	})
	return inTok, outTok, err
}

func readSSEEvents(ctx context.Context, r io.Reader, handle func(eventName, data string) error) error {
	br := bufio.NewReaderSize(r, 32*1024)
	var eventName string
	var dataLines []string

	flush := func() error {
		if len(dataLines) == 0 {
			eventName = ""
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		ev := eventName
		eventName = ""
		dataLines = dataLines[:0]
		return handle(ev, payload)
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" {
				if ferr := flush(); ferr != nil {
					return ferr
				}
			} else if strings.HasPrefix(trimmed, ":") {
				// SSE keep-alive comment
			} else if strings.HasPrefix(trimmed, "event:") {
				eventName = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
			} else if strings.HasPrefix(trimmed, "data:") {
				val := strings.TrimPrefix(trimmed, "data:")
				if strings.HasPrefix(val, " ") {
					val = val[1:]
				}
				dataLines = append(dataLines, val)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return flush()
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}

func closeWithCancelWatch(ctx context.Context, body io.ReadCloser) func() {
	done := make(chan struct{})
	var closeOnce sync.Once
	closeBody := func() {
		closeOnce.Do(func() {
			_ = body.Close()
		})
	}
	go func() {
		select {
		case <-ctx.Done():
			closeBody()
		case <-done:
		}
	}()
	return func() {
		close(done)
		closeBody()
	}
}

func formatHTTPError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyPreviewBytes))
	var apiErr struct {
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &apiErr) == nil {
		if apiErr.Error != nil && strings.TrimSpace(apiErr.Error.Message) != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(apiErr.Error.Message))
		}
		if strings.TrimSpace(apiErr.Message) != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(apiErr.Message))
		}
	}
	bodyText := strings.TrimSpace(string(raw))
	if bodyText != "" {
		if len(bodyText) > 240 {
			bodyText = bodyText[:240] + "..."
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, bodyText)
	}
	return fmt.Errorf("HTTP %d %s", resp.StatusCode, resp.Status)
}

func applyExtraHeaders(req *http.Request, extra map[string]string) {
	for k, v := range extra {
		kk := strings.TrimSpace(k)
		vv := strings.TrimSpace(v)
		if kk == "" || vv == "" {
			continue
		}
		req.Header.Set(kk, vv)
	}
}

func buildOpenAIChatURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	low := strings.ToLower(base)
	if strings.HasSuffix(low, "/chat/completions") {
		return base
	}
	if hasVersionPathSuffix(low) {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

func buildOpenAIResponsesURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	low := strings.ToLower(base)
	if strings.HasSuffix(low, "/responses") {
		return base
	}
	pathLow := low
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		pathLow = strings.ToLower(strings.TrimRight(u.Path, "/"))
	}
	if hasVersionPathSuffix(pathLow) ||
		strings.HasSuffix(pathLow, "/v1alpha") ||
		strings.HasSuffix(pathLow, "/codex") ||
		strings.HasSuffix(pathLow, "/openai") ||
		strings.HasSuffix(pathLow, "/api/v3") ||
		strings.HasSuffix(pathLow, "/api/paas/v4") {
		return base + "/responses"
	}
	return base + "/v1/responses"
}

func buildAnthropicMessagesURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	low := strings.ToLower(base)
	if strings.HasSuffix(low, "/messages") {
		return base
	}
	if strings.HasSuffix(low, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

func buildGeminiStreamURL(baseURL, model string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.Contains(base, ":streamGenerateContent") {
		if strings.Contains(base, "alt=sse") {
			return base
		}
		sep := "?"
		if strings.Contains(base, "?") {
			sep = "&"
		}
		return base + sep + "alt=sse"
	}
	trimmed := strings.TrimSuffix(base, "/v1beta")
	trimmed = strings.TrimSuffix(trimmed, "/v1")
	m := strings.TrimPrefix(strings.TrimSpace(model), "models/")
	return trimmed + "/v1beta/models/" + url.PathEscape(m) + ":streamGenerateContent?alt=sse"
}

func hasVersionPathSuffix(lowerURL string) bool {
	if strings.HasSuffix(lowerURL, "/v1") ||
		strings.HasSuffix(lowerURL, "/v1beta") ||
		strings.HasSuffix(lowerURL, "/v2") ||
		strings.HasSuffix(lowerURL, "/v3") ||
		strings.HasSuffix(lowerURL, "/v4") {
		return true
	}
	return false
}

func firstPositive(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

func estimateMessagesTokens(messages []ArenaMessage) int64 {
	var total int64
	for _, m := range messages {
		total += estimateTextTokens(m.Content) + 4
	}
	return total
}

func estimateTextTokens(s string) int64 {
	runes := utf8.RuneCountInString(strings.TrimSpace(s))
	if runes == 0 {
		return 0
	}
	// Heuristic: ~3.5 chars per token on mixed English/CJK/code.
	est := int64((runes*10 + 34) / 35)
	if est < 1 {
		return 1
	}
	return est
}
