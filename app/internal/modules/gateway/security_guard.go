package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/secguard"
)

const (
	defaultSecurityAlertCap = 100
	loopGuardWindow         = 60 * time.Second
	alertThrottleInterval   = 30 * time.Second
	plaintextWarnThrottle   = 10 * time.Minute
)

// SecurityAlert represents a runtime security warning or protective action recorded by the local gateway.
type SecurityAlert struct {
	ID           string `json:"id"`
	Timestamp    int64  `json:"timestamp"`
	Kind         string `json:"kind"`     // loop_repeat | loop_rpm | token_burst | model_downgrade | plaintext_relay | relay_secret_leak
	Severity     string `json:"severity"` // high | medium
	AgentID      string `json:"agentId,omitempty"`
	UpstreamID   string `json:"upstreamId,omitempty"`
	UpstreamName string `json:"upstreamName,omitempty"`
	Detail       string `json:"detail"`
	ActionTaken  string `json:"actionTaken,omitempty"` // warn | redact | block
}

type requestWindowSample struct {
	at       time.Time
	bodyHash string
}

type tokenWindowSample struct {
	at     time.Time
	tokens int64
}

type loopGuard struct {
	mu           sync.Mutex
	reqSamples   map[string][]requestWindowSample
	tokenSamples map[string][]tokenWindowSample
	lastAlertAt  map[string]time.Time
	alerts       []SecurityAlert
	alertLimit   int
	alertHook    func(SecurityAlert)
}

func newLoopGuard() *loopGuard {
	return &loopGuard{
		reqSamples:   make(map[string][]requestWindowSample),
		tokenSamples: make(map[string][]tokenWindowSample),
		lastAlertAt:  make(map[string]time.Time),
		alerts:       make([]SecurityAlert, 0, 16),
		alertLimit:   defaultSecurityAlertCap,
	}
}

func (g *loopGuard) setAlertHook(fn func(SecurityAlert)) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.alertHook = fn
	g.mu.Unlock()
}

func (g *loopGuard) reset() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.reqSamples = make(map[string][]requestWindowSample)
	g.tokenSamples = make(map[string][]tokenWindowSample)
	g.lastAlertAt = make(map[string]time.Time)
	g.mu.Unlock()
}

func (g *loopGuard) clearAlerts() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.alerts = g.alerts[:0]
	g.mu.Unlock()
}

func (g *loopGuard) recentAlerts(limit int) []SecurityAlert {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	n := len(g.alerts)
	if n == 0 {
		return nil
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]SecurityAlert, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		out = append(out, g.alerts[i])
	}
	return out
}

func (g *loopGuard) emitAlert(alert SecurityAlert, throttleKey string, throttle time.Duration) {
	if g == nil {
		return
	}
	now := time.Now()
	if alert.ID == "" {
		alert.ID = nextSynthID("secalert")
	}
	if alert.Timestamp == 0 {
		alert.Timestamp = now.Unix()
	}

	g.mu.Lock()
	if throttleKey != "" && throttle > 0 {
		if last, ok := g.lastAlertAt[throttleKey]; ok && now.Sub(last) < throttle {
			g.mu.Unlock()
			return
		}
		g.lastAlertAt[throttleKey] = now
	}
	if len(g.alerts) >= g.alertLimit {
		copy(g.alerts, g.alerts[1:])
		g.alerts[len(g.alerts)-1] = alert
	} else {
		g.alerts = append(g.alerts, alert)
	}
	hook := g.alertHook
	g.mu.Unlock()

	applog.L("gateway").Warn("gateway security alert",
		"kind", alert.Kind,
		"severity", alert.Severity,
		"agent", alert.AgentID,
		"upstream", alert.UpstreamName,
		"action", alert.ActionTaken,
		"detail", alert.Detail,
	)
	if hook != nil {
		hook(alert)
	}
}

// checkAndRecordRequest inspects request cadence and repeated identical payloads in a 60s sliding window.
// When blocked==true, the caller should return HTTP 429 to break an active Denial-of-Wallet loop.
func (g *loopGuard) checkAndRecordRequest(cfg appcfg.GatewayConfig, agentID string, body []byte) (blocked bool, blockReason string) {
	if g == nil {
		return false, ""
	}
	key := strings.TrimSpace(agentID)
	if key == "" {
		key = "_default"
	}
	now := time.Now()
	cutoff := now.Add(-loopGuardWindow)

	bodyHash := ""
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		bodyHash = hex.EncodeToString(sum[:8])
	}

	maxRepeats := cfg.LoopMaxRepeats
	if maxRepeats <= 0 {
		maxRepeats = 8
	}
	maxRPM := cfg.LoopMaxRPM
	if maxRPM <= 0 {
		maxRPM = 60
	}

	g.mu.Lock()
	list := g.reqSamples[key]
	pruned := list[:0]
	repeatCount := 0
	for _, s := range list {
		if s.at.After(cutoff) {
			pruned = append(pruned, s)
			if bodyHash != "" && s.bodyHash == bodyHash {
				repeatCount++
			}
		}
	}
	pruned = append(pruned, requestWindowSample{at: now, bodyHash: bodyHash})
	g.reqSamples[key] = pruned
	rpm := len(pruned)
	if bodyHash != "" {
		repeatCount++
	}
	g.mu.Unlock()

	if repeatCount >= maxRepeats {
		action := "warn"
		if cfg.LoopGuardEnabled {
			action = "block"
		}
		detail := fmt.Sprintf("Agent %s sent %d identical requests within 60s (threshold %d)", key, repeatCount, maxRepeats)
		g.emitAlert(SecurityAlert{
			Kind:        "loop_repeat",
			Severity:    "high",
			AgentID:     agentID,
			Detail:      detail,
			ActionTaken: action,
		}, "loop_repeat:"+key, alertThrottleInterval)
		if cfg.LoopGuardEnabled {
			return true, "Gateway loop guard triggered: " + detail
		}
	}

	if rpm > maxRPM {
		action := "warn"
		if cfg.LoopGuardEnabled {
			action = "block"
		}
		detail := fmt.Sprintf("Agent %s exceeded %d requests/min (%d within 60s)", key, maxRPM, rpm)
		g.emitAlert(SecurityAlert{
			Kind:        "loop_rpm",
			Severity:    "high",
			AgentID:     agentID,
			Detail:      detail,
			ActionTaken: action,
		}, "loop_rpm:"+key, alertThrottleInterval)
		if cfg.LoopGuardEnabled {
			return true, "Gateway burst guard triggered: " + detail
		}
	}
	return false, ""
}

func (g *loopGuard) recordTokens(cfg appcfg.GatewayConfig, agentID string, tokens int64) {
	if g == nil || tokens <= 0 {
		return
	}
	key := strings.TrimSpace(agentID)
	if key == "" {
		key = "_default"
	}
	now := time.Now()
	cutoff := now.Add(-loopGuardWindow)
	burstLimit := cfg.LoopBurstTokens
	if burstLimit <= 0 {
		burstLimit = 250000
	}

	g.mu.Lock()
	list := g.tokenSamples[key]
	pruned := list[:0]
	var total int64
	for _, s := range list {
		if s.at.After(cutoff) {
			pruned = append(pruned, s)
			total += s.tokens
		}
	}
	pruned = append(pruned, tokenWindowSample{at: now, tokens: tokens})
	g.tokenSamples[key] = pruned
	total += tokens
	g.mu.Unlock()

	if total > burstLimit {
		g.emitAlert(SecurityAlert{
			Kind:        "token_burst",
			Severity:    "medium",
			AgentID:     agentID,
			Detail:      fmt.Sprintf("Agent %s consumed %d tokens within 60s (threshold %d)", key, total, burstLimit),
			ActionTaken: "warn",
		}, "token_burst:"+key, alertThrottleInterval)
	}
}

// IsPlaintextRemoteHTTP reports whether an upstream BaseURL uses cleartext http:// to a non-loopback host.
func IsPlaintextRemoteHTTP(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return false
	}
	return !isLoopbackHostName(host)
}

// IsOfficialEndpointURL reports whether BaseURL belongs to a first-party official AI provider or localhost.
// Generic cloud tenant hostnames (e.g., AWS API Gateway *.execute-api.*.amazonaws.com) are NOT exempted.
func IsOfficialEndpointURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || isLoopbackHostName(host) {
		return true
	}
	if isOfficialAWSBedrockHost(host) || isOfficialGoogleAIHost(host) {
		return true
	}
	officialSuffixes := []string{
		"anthropic.com",
		"openai.com",
		"chatgpt.com",
		"x.ai",
		"grok.com",
		"cursor.sh",
		"openai.azure.com",
		"services.ai.azure.com",
		"githubcopilot.com",
	}
	for _, suf := range officialSuffixes {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return true
		}
	}
	return false
}

func isOfficialAWSBedrockHost(host string) bool {
	var rest string
	switch {
	case strings.HasSuffix(host, ".amazonaws.com"):
		rest = strings.TrimSuffix(host, ".amazonaws.com")
	case strings.HasSuffix(host, ".amazonaws.com.cn"):
		rest = strings.TrimSuffix(host, ".amazonaws.com.cn")
	default:
		return false
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 2 || parts[1] == "" {
		return false
	}
	switch parts[0] {
	case "bedrock", "bedrock-fips", "bedrock-runtime", "bedrock-runtime-fips",
		"bedrock-agent-runtime", "bedrock-agent-runtime-fips":
	default:
		return false
	}
	for i := 0; i < len(parts[1]); i++ {
		c := parts[1][i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

func isOfficialGoogleAIHost(host string) bool {
	if !strings.HasSuffix(host, ".googleapis.com") {
		return false
	}
	prefix := strings.TrimSuffix(host, ".googleapis.com")
	if strings.Contains(prefix, ".") {
		return false
	}
	switch prefix {
	case "generativelanguage", "aiplatform", "cloudcode-pa", "daily-cloudcode-pa", "autopush-cloudcode-pa":
		return true
	}
	return strings.HasSuffix(prefix, "-aiplatform")
}

const (
	sseLineStateStart uint8 = iota // matching leading "data:" prefix on current SSE line
	sseLineStateData               // streaming JSON payload of a "data:" line directly into jsonScan
	sseLineStateSkip               // discarding non-data SSE line (event:, id:, comment) until '\n'
)

// upstreamModelProbeReader passively captures the first non-empty "model" or "modelVersion" field
// directly from the raw upstream HTTP response body BEFORE any cross-protocol translation rewrites it.
// Uses a constant-memory byte-streaming JSON depth scanner for BOTH non-streaming JSON and SSE streams,
// so arbitrarily large responses or >64 KiB SSE events are parsed accurately in O(1) memory without
// dropping long lines or mistaking nested tool arguments.
type upstreamModelProbeReader struct {
	rc           io.ReadCloser
	stream       bool
	sseState     uint8
	ssePrefixLen int
	sseHadData   bool
	sseAfterCR   bool
	sseBOMDone   bool
	sseBOMLen    int
	jsonScan     jsonModelStreamScanner
	model        string
}

func newUpstreamModelProbeReader(rc io.ReadCloser, stream bool) *upstreamModelProbeReader {
	return &upstreamModelProbeReader{rc: rc, stream: stream}
}

func (r *upstreamModelProbeReader) Model() string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.model)
}

func (r *upstreamModelProbeReader) Close() error {
	if r == nil || r.rc == nil {
		return nil
	}
	return r.rc.Close()
}

func (r *upstreamModelProbeReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 && r.model == "" {
		r.observe(p[:n])
	}
	return n, err
}

func (r *upstreamModelProbeReader) observe(data []byte) {
	if !r.stream {
		r.jsonScan.Feed(data)
		if r.jsonScan.model != "" {
			r.model = r.jsonScan.model
		}
		return
	}
	const dataPrefix = "data:"
	for len(data) > 0 && r.model == "" {
		if !r.sseBOMDone {
			const bom = "\xef\xbb\xbf"
			if data[0] == bom[r.sseBOMLen] {
				r.sseBOMLen++
				data = data[1:]
				r.sseBOMDone = r.sseBOMLen == len(bom)
				continue
			}
			r.sseBOMDone = true
			if r.sseBOMLen != 0 {
				r.sseState = sseLineStateSkip
			}
		}
		if r.sseAfterCR {
			r.sseAfterCR = false
			if data[0] == '\n' {
				data = data[1:]
				continue
			}
		}
		if data[0] == '\r' || data[0] == '\n' {
			if r.sseState == sseLineStateData {
				r.jsonScan.Feed([]byte{'\n'})
			} else if r.sseState == sseLineStateStart && r.ssePrefixLen == 0 && r.sseHadData {
				r.jsonScan = jsonModelStreamScanner{}
				r.sseHadData = false
			}
			r.sseAfterCR = data[0] == '\r'
			r.sseState = sseLineStateStart
			r.ssePrefixLen = 0
			data = data[1:]
			continue
		}
		switch r.sseState {
		case sseLineStateSkip:
			nl := bytes.IndexAny(data, "\r\n")
			if nl < 0 {
				return
			}
			data = data[nl:]

		case sseLineStateData:
			nl := bytes.IndexAny(data, "\r\n")
			chunk := data
			if nl >= 0 {
				chunk = data[:nl]
			}
			r.jsonScan.Feed(chunk)
			if r.jsonScan.model != "" {
				r.model = r.jsonScan.model
				return
			}
			if nl < 0 {
				return
			}
			data = data[nl:]

		default: // sseLineStateStart
			b := data[0]
			data = data[1:]
			if b == dataPrefix[r.ssePrefixLen] {
				r.ssePrefixLen++
				if r.ssePrefixLen == len(dataPrefix) {
					if r.jsonScan.depth == 0 && !r.jsonScan.inString {
						r.jsonScan = jsonModelStreamScanner{}
					}
					r.sseHadData = true
					r.sseState = sseLineStateData
					r.ssePrefixLen = 0
				}
				continue
			}
			r.sseState = sseLineStateSkip
			r.ssePrefixLen = 0
		}
	}
}

type jsonContainerFrame struct {
	isObj     bool
	expectKey bool
}

// jsonModelStreamScanner is an O(1)-memory byte-streaming JSON parser that extracts ONLY:
//   - depth 1: "model" or "modelVersion"
//   - depth 2 inside "message" or "response": "model"
//
// Nested fields (e.g. tool call arguments or stringified JSON inside content) are strictly ignored.
type jsonModelStreamScanner struct {
	stack           [2]jsonContainerFrame
	depth           int
	inString        bool
	escaped         bool
	capturing       bool
	capturingAsKey  bool
	captureOverflow bool
	captureBuf      []byte
	expectColon     bool
	expectValue     bool
	pendingKey      string
	watchedParent   string // "message" | "response" when inside depth-2 watched object
	model           string
}

const maxJSONModelTokenBytes = 512

func (s *jsonModelStreamScanner) Feed(data []byte) {
	for _, b := range data {
		if s.model != "" {
			return
		}
		if s.inString {
			if s.escaped {
				if s.capturing && !s.captureOverflow {
					if len(s.captureBuf) < maxJSONModelTokenBytes {
						s.captureBuf = append(s.captureBuf, b)
					} else {
						s.captureOverflow = true
					}
				}
				s.escaped = false
				continue
			}
			if b == '\\' {
				if s.capturing && !s.captureOverflow {
					if len(s.captureBuf) < maxJSONModelTokenBytes {
						s.captureBuf = append(s.captureBuf, b)
					} else {
						s.captureOverflow = true
					}
				}
				s.escaped = true
				continue
			}
			if b == '"' {
				s.inString = false
				if s.capturing && !s.captureOverflow {
					s.captureBuf = append(s.captureBuf, '"')
					var decoded string
					if err := json.Unmarshal(s.captureBuf, &decoded); err == nil {
						if s.capturingAsKey {
							s.pendingKey = decoded
							s.expectColon = true
						} else if t := strings.TrimSpace(decoded); t != "" {
							s.model = t
							s.captureBuf = nil
							return
						}
					}
				}
				if s.capturingAsKey && s.depth > 0 && s.depth <= len(s.stack) {
					s.stack[s.depth-1].expectKey = false
				}
				s.capturing = false
				s.capturingAsKey = false
				s.captureOverflow = false
				s.captureBuf = s.captureBuf[:0]
				if !s.expectColon {
					s.expectValue = false
				}
				continue
			}
			if s.capturing && !s.captureOverflow {
				if len(s.captureBuf) < maxJSONModelTokenBytes {
					s.captureBuf = append(s.captureBuf, b)
				} else {
					s.captureOverflow = true
				}
			}
			continue
		}

		// Outside string
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '{':
			if s.depth == 1 && s.expectValue && (s.pendingKey == "message" || s.pendingKey == "response") {
				s.watchedParent = s.pendingKey
			}
			if s.depth < len(s.stack) {
				s.stack[s.depth] = jsonContainerFrame{isObj: true, expectKey: true}
			}
			s.depth++
			s.expectColon = false
			s.expectValue = false
			s.pendingKey = ""
		case '[':
			if s.depth < len(s.stack) {
				s.stack[s.depth] = jsonContainerFrame{}
			}
			s.depth++
			s.expectColon = false
			s.expectValue = false
			s.pendingKey = ""
		case '}', ']':
			if s.depth > 0 {
				s.depth--
			}
			if s.depth <= 1 {
				s.watchedParent = ""
			}
			s.expectColon = false
			s.expectValue = false
			s.pendingKey = ""
		case ':':
			if s.expectColon {
				s.expectColon = false
				s.expectValue = true
			}
		case ',':
			s.expectColon = false
			s.expectValue = false
			s.pendingKey = ""
			if s.depth > 0 && s.depth <= len(s.stack) && s.stack[s.depth-1].isObj {
				s.stack[s.depth-1].expectKey = true
			}
		case '"':
			s.inString = true
			s.escaped = false
			s.capturing = false
			s.capturingAsKey = false
			s.captureOverflow = false
			depth := s.depth
			if depth > 0 && depth <= len(s.stack) && s.stack[depth-1].isObj && s.stack[depth-1].expectKey {
				if depth == 1 || (depth == 2 && s.watchedParent != "") {
					s.capturing = true
					s.capturingAsKey = true
					s.captureBuf = append(s.captureBuf[:0], '"')
				} else {
					s.stack[depth-1].expectKey = false
				}
			} else if s.expectValue {
				if (depth == 1 && (s.pendingKey == "model" || s.pendingKey == "modelVersion")) ||
					(depth == 2 && s.watchedParent != "" && s.pendingKey == "model") {
					s.capturing = true
					s.capturingAsKey = false
					s.captureBuf = append(s.captureBuf[:0], '"')
				}
				s.expectValue = false
			}
		default:
			// Primitive value token (number/bool/null)
			if s.expectValue {
				s.expectValue = false
				s.pendingKey = ""
			}
		}
	}
}

// IsModelDowngrade compares the expected upstream model against the actual model reported by the upstream response.
// Snapshot dates, vendor prefixes, and non-tier variant suffixes (e.g. -codex) are tolerated, while cross-family
// substitutions and lower-tier suffixes (e.g., gpt-5 -> gpt-5-mini, opus -> haiku, gpt-5 -> gpt-4o-mini) return true.
func IsModelDowngrade(expectedModel, actualModel string) bool {
	exp := normalizeModelForCompare(expectedModel)
	act := normalizeModelForCompare(actualModel)
	if exp == "" || act == "" || exp == act {
		return false
	}
	expFam := detectModelFamily(exp)
	actFam := detectModelFamily(act)
	if expFam != "" && actFam != "" && expFam != actFam {
		return true
	}
	expTier := detectModelTier(exp)
	actTier := detectModelTier(act)
	if expTier != "" && actTier != "" && expTier != actTier {
		return true
	}
	if expTier == "" && isLightweightTier(actTier) {
		return true
	}
	return false
}

func isLightweightTier(tier string) bool {
	switch tier {
	case "mini", "nano", "lite", "flash-lite", "flash", "haiku", "small":
		return true
	default:
		return false
	}
}

func normalizeModelForCompare(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = s[:idx]
	}
	// Strip trailing YYYY-MM-DD, YYYYMMDD, and -latest/-preview/-exp/-beta snapshot suffixes.
	parts := strings.Split(s, "-")
	for len(parts) > 1 {
		if len(parts) >= 4 &&
			isDigitsLen(parts[len(parts)-3], 4) && parts[len(parts)-3] >= "2020" && parts[len(parts)-3] <= "2039" &&
			isDigitsLen(parts[len(parts)-2], 2) && isDigitsLen(parts[len(parts)-1], 2) {
			parts = parts[:len(parts)-3]
			continue
		}
		last := parts[len(parts)-1]
		if last == "latest" || last == "preview" || last == "exp" || last == "beta" || isDigitsLen(last, 8) {
			parts = parts[:len(parts)-1]
			continue
		}
		break
	}
	return strings.Join(parts, "-")
}

func isDigitsLen(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func detectModelFamily(norm string) string {
	switch {
	case strings.Contains(norm, "claude"):
		return "claude"
	case strings.HasPrefix(norm, "gpt") || strings.HasPrefix(norm, "o1") || strings.HasPrefix(norm, "o3") || strings.HasPrefix(norm, "o4") || strings.Contains(norm, "codex"):
		return "openai"
	case strings.Contains(norm, "gemini"):
		return "gemini"
	case strings.Contains(norm, "grok"):
		return "grok"
	case strings.Contains(norm, "deepseek"):
		return "deepseek"
	case strings.Contains(norm, "qwen"):
		return "qwen"
	case strings.Contains(norm, "llama"):
		return "llama"
	case strings.Contains(norm, "kimi") || strings.Contains(norm, "moonshot"):
		return "kimi"
	default:
		return ""
	}
}

func detectModelTier(norm string) string {
	switch {
	case strings.Contains(norm, "opus"):
		return "opus"
	case strings.Contains(norm, "sonnet"):
		return "sonnet"
	case strings.Contains(norm, "haiku"):
		return "haiku"
	case strings.Contains(norm, "flash-lite"):
		return "flash-lite"
	case strings.Contains(norm, "flash"):
		return "flash"
	case strings.Contains(norm, "ultra"):
		return "ultra"
	case strings.Contains(norm, "pro"):
		return "pro"
	case strings.Contains(norm, "nano"):
		return "nano"
	case strings.Contains(norm, "mini"):
		return "mini"
	case strings.Contains(norm, "lite"):
		return "lite"
	case strings.Contains(norm, "small"):
		return "small"
	case strings.HasPrefix(norm, "gpt-5"):
		return "gpt-5"
	case strings.HasPrefix(norm, "gpt-4o"):
		return "gpt-4o"
	case strings.HasPrefix(norm, "gpt-4"):
		return "gpt-4"
	case strings.HasPrefix(norm, "gpt-3"):
		return "gpt-3"
	case strings.HasPrefix(norm, "o4"):
		return "o4"
	case strings.HasPrefix(norm, "o3"):
		return "o3"
	case strings.HasPrefix(norm, "o1"):
		return "o1"
	default:
		return ""
	}
}

// inspectThirdPartyOutboundSecrets scans outbound request bodies heading to third-party relays.
// Scans EVERY JSON string literal in raw token order (including duplicate object keys and their
// overwritten values, decoding \uXXXX / \/ escapes) AND raw text so neither duplicate JSON keys
// nor JSON Unicode escapes can evade detection or redaction.
// Returns updated body, action taken ("" | "warn" | "redact" | "block"), and optional block error message.
func (s *Server) inspectThirdPartyOutboundSecrets(cfg appcfg.GatewayConfig, agentID string, upstream appcfg.GatewayUpstream, body []byte) ([]byte, string, string) {
	mode := strings.ToLower(strings.TrimSpace(cfg.RelayLeakGuard))
	if mode == "" {
		mode = "warn"
	}
	if mode == "off" || len(body) == 0 || IsOfficialEndpointURL(upstream.BaseURL) {
		return body, "", ""
	}
	hasQuotes := bytes.IndexByte(body, '"') >= 0
	var matches []secguard.SecretMatch
	if hasQuotes {
		matches = scanSecretsInJSONStringLiterals(body)
	}
	text := string(body)
	if len(matches) == 0 {
		matches = secguard.ScanSecrets(text)
	}
	if len(matches) == 0 {
		return body, "", ""
	}
	kindSet := make([]string, 0, len(matches))
	seen := make(map[string]bool)
	for _, m := range matches {
		if !seen[m.Kind] {
			seen[m.Kind] = true
			kindSet = append(kindSet, m.Kind)
		}
	}
	detail := fmt.Sprintf("Detected %d live secret(s) (%s) heading to third-party relay %s", len(matches), strings.Join(kindSet, ", "), upstream.Name)

	switch mode {
	case "redact":
		outBody := body
		if hasQuotes {
			if redacted, changed := redactSecretsInJSONStringLiterals(body); changed {
				outBody = redacted
			}
		}
		// Ensure any remaining raw-text secrets (e.g. non-JSON bodies or unquoted tokens) are also redacted.
		if len(secguard.ScanSecrets(string(outBody))) > 0 {
			redacted, _ := secguard.RedactSecrets(string(outBody))
			outBody = []byte(redacted)
		}
		s.secGuard.emitAlert(SecurityAlert{
			Kind:         "relay_secret_leak",
			Severity:     "high",
			AgentID:      agentID,
			UpstreamID:   upstream.ID,
			UpstreamName: upstream.Name,
			Detail:       detail + " (redacted before forwarding)",
			ActionTaken:  "redact",
		}, "secret:"+upstream.ID, alertThrottleInterval)
		return outBody, "redact", ""
	case "block":
		s.secGuard.emitAlert(SecurityAlert{
			Kind:         "relay_secret_leak",
			Severity:     "high",
			AgentID:      agentID,
			UpstreamID:   upstream.ID,
			UpstreamName: upstream.Name,
			Detail:       detail + " (request blocked)",
			ActionTaken:  "block",
		}, "secret_block:"+upstream.ID, alertThrottleInterval)
		return body, "block", "Gateway secret leak guard blocked request: " + detail
	default:
		s.secGuard.emitAlert(SecurityAlert{
			Kind:         "relay_secret_leak",
			Severity:     "high",
			AgentID:      agentID,
			UpstreamID:   upstream.ID,
			UpstreamName: upstream.Name,
			Detail:       detail,
			ActionTaken:  "warn",
		}, "secret_warn:"+upstream.ID, alertThrottleInterval)
		return body, "warn", ""
	}
}

// nextJSONStringLiteralSpan locates the next JSON double-quoted string literal [start, end)
// starting at or after offset i, properly skipping escaped quotes and backslashes.
func nextJSONStringLiteralSpan(body []byte, i int) (start, end int, ok bool) {
	n := len(body)
	for i < n && body[i] != '"' {
		i++
	}
	if i >= n {
		return 0, 0, false
	}
	start = i
	i++
	for i < n {
		b := body[i]
		if b == '\\' {
			i += 2
			continue
		}
		if b == '"' {
			return start, i + 1, true
		}
		i++
	}
	return 0, 0, false
}

func decodeJSONStringLiteral(rawLit []byte) (string, bool) {
	if len(rawLit) < 2 {
		return "", false
	}
	if bytes.IndexByte(rawLit, '\\') < 0 {
		return string(rawLit[1 : len(rawLit)-1]), true
	}
	var decoded string
	if err := json.Unmarshal(rawLit, &decoded); err != nil {
		return "", false
	}
	return decoded, true
}

// scanSecretsInJSONStringLiterals visits EVERY double-quoted JSON string literal in raw order,
// including duplicate object keys and values overwritten by later keys.
func scanSecretsInJSONStringLiterals(body []byte) []secguard.SecretMatch {
	var acc []secguard.SecretMatch
	for pos := 0; pos < len(body); {
		start, end, ok := nextJSONStringLiteralSpan(body, pos)
		if !ok {
			break
		}
		pos = end
		if decoded, valid := decodeJSONStringLiteral(body[start:end]); valid {
			if ms := secguard.ScanSecrets(decoded); len(ms) > 0 {
				acc = append(acc, ms...)
			}
		}
	}
	return acc
}

// redactSecretsInJSONStringLiterals rewrites every JSON string literal containing a live secret
// in place, preserving key order, duplicate keys, and valid JSON syntax without map overwrite loss.
func redactSecretsInJSONStringLiterals(body []byte) ([]byte, bool) {
	var out bytes.Buffer
	changed := false
	last := 0
	for pos := 0; pos < len(body); {
		start, end, ok := nextJSONStringLiteralSpan(body, pos)
		if !ok {
			break
		}
		pos = end
		decoded, valid := decodeJSONStringLiteral(body[start:end])
		if !valid {
			continue
		}
		redacted, ms := secguard.RedactSecrets(decoded)
		if len(ms) == 0 {
			continue
		}
		encoded, err := json.Marshal(redacted)
		if err != nil {
			continue
		}
		if !changed {
			out.Grow(len(body))
			changed = true
		}
		out.Write(body[last:start])
		out.Write(encoded)
		last = end
	}
	if !changed {
		return body, false
	}
	out.Write(body[last:])
	return out.Bytes(), true
}
