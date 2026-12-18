package grokresponses

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"agent_deck/internal/drivers/protocols/ir"
	openairesponses "agent_deck/internal/drivers/protocols/openai_responses"
)

// Codec 实现 xAI Grok Responses 协议驱动，与 OpenAI Responses 共享 responses 协议族并在出站执行官方字段清理。
type Codec struct {
	base *openairesponses.Codec
}

func (c *Codec) ResponseIdentityPaths() [][]string { return c.base.ResponseIdentityPaths() }

// New 创建 Grok Responses 协议驱动实例。
func New() *Codec {
	return &Codec{base: openairesponses.New()}
}

func (c *Codec) ID() ir.ProtocolID {
	return ir.ProtocolGrokResponses
}

func (c *Codec) Family() ir.ProtocolFamily {
	return ir.FamilyResponses
}

func (c *Codec) MatchInbound(method, subPath string, _ url.Values) (ir.InboundMatch, bool) {
	if method != http.MethodPost {
		return ir.InboundMatch{}, false
	}
	if subPath == "/v1/grok/responses" || subPath == "/v1/responses" || subPath == "/responses" {
		return ir.InboundMatch{
			Protocol: ir.ProtocolGrokResponses,
			Matched:  true,
		}, true
	}
	return ir.InboundMatch{}, false
}

func (c *Codec) BuildUpstreamURL(spec ir.UpstreamSpec, _ string, _, _ bool, _ string) string {
	return openairesponses.BuildURL(spec.BaseURL)
}

func isGrokCLIProxyBaseURL(rawBase string) bool {
	u, err := url.Parse(strings.TrimSpace(rawBase))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "cli-chat-proxy.grok.com")
}

func (c *Codec) ApplyUpstreamHeaders(req *http.Request, incoming http.Header, spec ir.UpstreamSpec, sameProto, isStream bool) {
	c.base.ApplyUpstreamHeaders(req, incoming, spec, sameProto, isStream)
	for k, vals := range incoming {
		lk := strings.ToLower(k)
		if !strings.HasPrefix(lk, "x-grok-") && lk != "x-xai-token-auth" && lk != "x-authenticateresponse" {
			continue
		}
		if req.Header.Get(k) != "" || len(vals) == 0 {
			continue
		}
		if v := strings.TrimSpace(vals[0]); v != "" {
			req.Header.Set(k, v)
		}
	}
	if isGrokCLIProxyBaseURL(spec.BaseURL) {
		if req.Header.Get("X-XAI-Token-Auth") == "" {
			req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
		}
		if req.Header.Get("x-authenticateresponse") == "" {
			req.Header.Set("x-authenticateresponse", "authenticate-response")
		}
		if req.Header.Get("x-grok-client-version") == "" {
			req.Header.Set("x-grok-client-version", "1.0.45")
		}
		if req.Header.Get("x-grok-client-identifier") == "" {
			req.Header.Set("x-grok-client-identifier", "grok-shell")
		}
		if req.Header.Get("x-grok-client-mode") == "" {
			req.Header.Set("x-grok-client-mode", "headless")
		}
	}
}

var (
	grokKeyPromptCacheRetention = []byte("prompt_cache_retention")
	grokKeySafetyIdentifier     = []byte("safety_identifier")
	grokKeyPresencePenalty      = []byte("presence_penalty")
	grokKeyFrequencyPenalty     = []byte("frequency_penalty")
	grokKeyStop                 = []byte(`"stop"`)
	grokValOutputEncrypted      = []byte("output.encrypted_content")
	grokKeyExternalWebAccess    = []byte("external_web_access")
	grokTypeReasoning           = []byte(`"reasoning"`)
	grokNullLiteral             = []byte("null")
)

func needsGrokSanitization(body []byte, model string) bool {
	if bytes.Contains(body, grokKeyPromptCacheRetention) ||
		bytes.Contains(body, grokKeySafetyIdentifier) ||
		bytes.Contains(body, grokValOutputEncrypted) ||
		bytes.Contains(body, grokKeyExternalWebAccess) {
		return true
	}
	baseModel := ir.BaseModelName(model)
	if model == "" || strings.HasPrefix(baseModel, "grok-4.5") || strings.HasPrefix(baseModel, "grok-4.6") {
		if bytes.Contains(body, grokKeyPresencePenalty) ||
			bytes.Contains(body, grokKeyFrequencyPenalty) ||
			bytes.Contains(body, grokKeyStop) {
			return true
		}
	}
	if bytes.Contains(body, grokTypeReasoning) {
		return true
	}
	return false
}

// PatchSameProtocolBody 在同协议透传时强制执行 Grok 官方字段清理，并按需替换目标模型名。
func (c *Codec) PatchSameProtocolBody(body []byte, reqModel, targetModel string) []byte {
	if len(body) == 0 {
		return body
	}
	body = openairesponses.StripForeignAnthropicReasoningItems(body)
	effectiveModel := targetModel
	if effectiveModel == "" {
		effectiveModel = reqModel
	}
	if !needsGrokSanitization(body, effectiveModel) {
		return ir.PatchModelInBody(body, reqModel, targetModel)
	}
	m, err := ir.DecodeJSONMap(body)
	if err != nil {
		return body
	}
	if targetModel != "" {
		m["model"] = targetModel
	}
	ir.SanitizeGrokResponsesBody(m)
	patched, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return patched
}

func (c *Codec) ExtractUsage(body []byte) ir.Usage {
	return c.base.ExtractUsage(body)
}

// MergeStreamUsage 复用 Responses SSE 用量提取逻辑。
func (c *Codec) MergeStreamUsage(data []byte, dst *ir.Usage) {
	c.base.MergeStreamUsage(data, dst)
}

func (c *Codec) DecodeRequest(body []byte, model string, isStream bool) (*ir.CanonicalRequest, error) {
	return openairesponses.DecodeRequestWithSource(body, model, isStream, ir.ProtocolGrokResponses)
}

func (c *Codec) EncodeRequest(req *ir.CanonicalRequest, targetModel string) ([]byte, error) {
	return openairesponses.EncodeRequestWithOptions(req, targetModel, true)
}

func (c *Codec) DecodeResponse(body []byte, reqModel string) (*ir.CanonicalResponse, error) {
	return c.base.DecodeResponse(body, reqModel)
}

func (c *Codec) EncodeResponse(resp *ir.CanonicalResponse, reqModel string) ([]byte, error) {
	return c.base.EncodeResponse(resp, reqModel)
}

var (
	_ ir.Codec                = (*Codec)(nil)
	_ ir.StreamUsageExtractor = (*Codec)(nil)
	_ ir.ResponseCodec        = (*Codec)(nil)
)
