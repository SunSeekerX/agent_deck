// Package inference is a client of the registered wire codecs. It does not
// proxy, follow redirects, or persist provider credentials.
package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"agent_deck/internal/drivers/protocols/all"
	"agent_deck/internal/drivers/protocols/ir"
)

var registry = func() *ir.Registry { r := ir.NewRegistry(); all.RegisterInto(r); return r }()

type Model struct {
	ID       string
	Label    string
	Name     string
	Upstream ir.UpstreamSpec
	// Configured gateway routes only. Never accept a display label from disk.
	destinations         string
	endpointDestinations string
}

// Target shows the service origins without URL paths or credentials.
func (m Model) Target() string {
	u, err := url.Parse(m.Upstream.BaseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	target := u.Scheme + "://" + u.Host
	if m.destinations != "" {
		target += " → " + m.destinations
	}
	return target
}

// Endpoint shows the sanitized service URL including its route path (stripping userinfo, query, and fragment).
// For local gateway routes, it appends only the model's matched candidate upstream endpoints.
func (m Model) Endpoint() string {
	u, err := url.Parse(strings.TrimSpace(m.Upstream.BaseURL))
	if err != nil || u.Host == "" {
		return ""
	}
	if strings.HasPrefix(m.ID, "gateway:") {
		base := u.Scheme + "://" + u.Host
		if m.endpointDestinations != "" {
			return base + " → " + m.endpointDestinations
		}
		if m.destinations != "" {
			return base + " → " + m.destinations
		}
		return base
	}
	return sanitizeEndpointURL(m.Upstream.BaseURL)
}

func sanitizeEndpointURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	p := strings.TrimRight(u.EscapedPath(), "/")
	if p == "" || p == "/" {
		return u.Scheme + "://" + u.Host
	}
	return u.Scheme + "://" + u.Host + p
}

// resolveGatewayResponseTarget extracts the actual upstream hit from local AgentDeck gateway
// response headers, ignoring untrusted headers on non-gateway or non-loopback requests.
func (m Model) resolveGatewayResponseTarget(hdr http.Header, onResolved func(string, string)) (resolvedTarget, resolvedUpstream string) {
	if !strings.HasPrefix(m.ID, "gateway:") || hdr == nil {
		return "", ""
	}
	u, err := url.Parse(strings.TrimSpace(m.Upstream.BaseURL))
	if err != nil || u.Host == "" {
		return "", ""
	}
	host := u.Hostname()
	if !net.ParseIP(host).IsLoopback() && !strings.EqualFold(host, "localhost") {
		return "", ""
	}
	endpoints := hdr.Values("X-AgentDeck-Upstream-Endpoint")
	names := hdr.Values("X-AgentDeck-Upstream-Name")
	for i := len(endpoints) - 1; i >= 0; i-- {
		ep := sanitizeEndpointURL(endpoints[i])
		if ep == "" {
			continue
		}
		name := ""
		if i < len(names) {
			name = strings.TrimSpace(names[i])
			if len(name) > 128 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\x00") {
				name = ""
			}
		}
		target := u.Scheme + "://" + u.Host + " → " + ep
		if onResolved != nil {
			onResolved(target, name)
		}
		if i == 0 {
			resolvedTarget, resolvedUpstream = target, name
		}
	}
	return resolvedTarget, resolvedUpstream
}

// Message is one text turn in the approved conversation. System instructions
// are kept separate and never accepted from persisted user or assistant turns.
type Message struct {
	Role string
	Text string
}

var httpClient = &http.Client{
	Timeout:       3 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func newStreamTransport() *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		}
	}
	tr.ResponseHeaderTimeout = 90 * time.Second
	return tr
}

var streamHTTPClient = &http.Client{
	Transport:     newStreamTransport(),
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

var ErrResponse = errors.New("model response was unavailable or incomplete")

func (m Model) Valid() bool {
	u, e := url.Parse(m.Upstream.BaseURL)
	if e != nil || u.Hostname() == "" || u.User != nil || strings.ContainsAny(m.Upstream.BaseURL, "?#") {
		return false
	}
	name := strings.TrimSpace(m.Name)
	if name == "" || name == "*" || len(m.Name) > 512 || !utf8.ValidString(m.Name) || strings.ContainsAny(m.Name, "\r\n\x00") {
		return false
	}
	// The Gemini codec interpolates a single model name in its request path.
	if m.Upstream.Protocol == ir.ProtocolGemini {
		name = strings.TrimPrefix(name, "models/")
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\:#?% \t") {
			return false
		}
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (ip.IsLoopback() || strings.EqualFold(u.Hostname(), "localhost"))) {
		return false
	}
	c, ok := registry.Get(m.Upstream.Protocol)
	if !ok {
		return false
	}
	_, ok = c.(ir.ResponseCodec)
	return ok
}

func (m Model) Generate(ctx context.Context, system, user string) (string, int64, error) {
	return m.GenerateMessages(ctx, system, []Message{{Role: "user", Text: user}})
}

// GenerateMessages sends the complete selected window without provider-side
// history IDs. A malformed turn must never be promoted to a privileged role.
func (m Model) GenerateMessages(ctx context.Context, system string, messages []Message) (string, int64, error) {
	return m.StreamMessages(ctx, system, messages, nil)
}

// StreamMessagesWithMeta runs StreamMessages and also reports any resolved upstream target
// returned by a local AgentDeck gateway response header.
func (m Model) StreamMessagesWithMeta(ctx context.Context, system string, messages []Message, onText func(string)) (string, int64, string, string, error) {
	return m.streamMessages(ctx, system, messages, onText)
}

// StreamMessages makes a single request. onText receives visible text deltas
// synchronously, or a single validated reply for non-streaming endpoints.
// Only the final return value with a nil error is a completed reply.
func (m Model) StreamMessages(ctx context.Context, system string, messages []Message, onText func(string)) (string, int64, error) {
	text, tokens, _, _, err := m.streamMessages(ctx, system, messages, onText)
	return text, tokens, err
}

func (m Model) streamMessages(ctx context.Context, system string, messages []Message, onText func(string)) (string, int64, string, string, error) {
	if !m.Valid() || !utf8.ValidString(system) || len(messages)%2 == 0 {
		return "", 0, "", "", ErrResponse
	}
	spec := m.Upstream
	codec, _ := registry.Get(spec.Protocol)
	stream := onText != nil && streamDecoders[codec.Family()] != nil
	req := &ir.CanonicalRequest{
		Model: m.Name, MaxTokens: 4096, SourceProtocol: spec.Protocol, Stream: stream,
		SystemBlocks: []ir.SystemBlock{{Text: system}},
		Messages:     make([]ir.CanonicalMessage, len(messages)),
	}
	configureStatelessResponsesExtras(req, codec.Family(), spec.Protocol)
	for i, turn := range messages {
		want := "user"
		if i%2 != 0 {
			want = "assistant"
		}
		if turn.Role != want || !utf8.ValidString(turn.Text) || strings.TrimSpace(turn.Text) == "" {
			return "", 0, "", "", ErrResponse
		}
		req.Messages[i] = ir.CanonicalMessage{
			Role: turn.Role, Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: turn.Text}},
		}
	}
	data, err := codec.EncodeRequest(req, m.Name)
	if err != nil {
		return "", 0, "", "", ErrResponse
	}
	endpoint := codec.BuildUpstreamURL(spec, m.Name, stream, false, "")
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return "", 0, "", "", ErrResponse
	}
	codec.ApplyUpstreamHeaders(call, nil, spec, true, stream)
	call.Header.Set("Content-Type", "application/json")
	if call.Header.Get("Accept") == "" && codec.Family() != ir.FamilyKiro {
		call.Header.Set("Accept", "application/json")
	}
	client := httpClient
	if stream {
		client = streamHTTPClient
	}
	res, err := client.Do(call)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, "", "", ctx.Err()
		}
		return "", 0, "", "", ErrResponse
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 || res.StatusCode == http.StatusPartialContent {
		rawErr, _ := io.ReadAll(io.LimitReader(res.Body, maxAPIErrorBody))
		if ctx.Err() != nil {
			return "", 0, "", "", ctx.Err()
		}
		return "", 0, "", "", parseHTTPAPIError(res.StatusCode, rawErr)
	}
	resolvedTarget, resolvedUpstream := m.resolveGatewayResponseTarget(res.Header, nil)
	var body io.Reader = res.Body
	if stream {
		reader, isJSON := responseReader(res.Body)
		if ctx.Err() != nil {
			return "", 0, resolvedTarget, resolvedUpstream, ctx.Err()
		}
		if !isJSON {
			txt, toks, serr := readStream(ctx, reader, codec, onText)
			return txt, toks, resolvedTarget, resolvedUpstream, serr
		}
		body = reader
	}
	raw, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if ctx.Err() != nil {
		return "", 0, resolvedTarget, resolvedUpstream, ctx.Err()
	}
	if err != nil || len(raw) > maxResponse {
		return "", 0, resolvedTarget, resolvedUpstream, ErrResponse
	}
	decoded, err := codec.(ir.ResponseCodec).DecodeResponse(raw, m.Name)
	if err != nil || decoded == nil || decoded.Unfinished {
		return "", 0, resolvedTarget, resolvedUpstream, ErrResponse
	}
	if rawErr := decoded.RawExtras["error"]; len(rawErr) > 0 && string(rawErr) != "null" {
		return "", 0, resolvedTarget, resolvedUpstream, parseStreamAPIError(raw)
	}
	if decoded.StopReason != "end_turn" && decoded.StopReason != "stop_sequence" {
		return "", 0, resolvedTarget, resolvedUpstream, ErrResponse
	}
	var buf strings.Builder
	for _, part := range decoded.Blocks {
		switch part.Kind {
		case ir.BlockText:
			buf.WriteString(part.Text)
		case ir.BlockThinking:
			// Reasoning is never part of the user's deliverable or chat history.
		default:
			return "", 0, resolvedTarget, resolvedUpstream, ErrResponse
		}
	}
	text := strings.TrimSpace(buf.String())
	if text == "" {
		return "", 0, resolvedTarget, resolvedUpstream, ErrResponse
	}
	if onText != nil {
		onText(text)
		if ctx.Err() != nil {
			return "", 0, resolvedTarget, resolvedUpstream, ctx.Err()
		}
	}
	return text, decoded.Usage.InputTokens + decoded.Usage.OutputTokens, resolvedTarget, resolvedUpstream, nil
}

const responsesIncludeEncryptedReasoning = "reasoning.encrypted_content"

// configureStatelessResponsesExtras disables server-side response storage for all
// Responses-family requests and requests encrypted reasoning content on OpenAI
// Responses calls unless reasoning is explicitly disabled.
func configureStatelessResponsesExtras(canon *ir.CanonicalRequest, family ir.ProtocolFamily, proto ir.ProtocolID) {
	if canon == nil || family != ir.FamilyResponses {
		return
	}
	if canon.RawExtras == nil {
		canon.RawExtras = make(map[string]json.RawMessage, 2)
	}
	canon.RawExtras["store"] = json.RawMessage("false")
	if proto != ir.ProtocolOpenAIResponses {
		return
	}
	if canon.Reasoning != nil && canon.Reasoning.Enabled != nil && !*canon.Reasoning.Enabled {
		return
	}
	ensureResponsesInclude(canon.RawExtras, responsesIncludeEncryptedReasoning)
}

func ensureResponsesInclude(extras map[string]json.RawMessage, item string) {
	if extras == nil || item == "" {
		return
	}
	raw, ok := extras["include"]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		if item == responsesIncludeEncryptedReasoning {
			extras["include"] = json.RawMessage(`["reasoning.encrypted_content"]`)
			return
		}
		if encoded, err := json.Marshal([]string{item}); err == nil {
			extras["include"] = encoded
		}
		return
	}
	existing := ir.RawStringSlice(raw)
	for _, v := range existing {
		if v == item {
			return
		}
	}
	if encoded, err := json.Marshal(append(existing, item)); err == nil {
		extras["include"] = encoded
	}
}
