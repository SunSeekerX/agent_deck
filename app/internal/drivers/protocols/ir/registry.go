package ir

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// Registry 维护已注册官方协议驱动的线程安全注册表，并保持确定的匹配顺序。
type Registry struct {
	mu     sync.RWMutex
	codecs map[ProtocolID]Codec
	order  []ProtocolID
}

// NewRegistry 创建独立的协议驱动注册表实例。
func NewRegistry() *Registry {
	return &Registry{
		codecs: make(map[ProtocolID]Codec, 8),
		order:  make([]ProtocolID, 0, 8),
	}
}

// DefaultRegistry 为全局默认协议驱动注册表。
var DefaultRegistry = NewRegistry()

// Register 注册或替换指定协议驱动，首次注册按顺序参与 MatchInbound 匹配。
func (r *Registry) Register(c Codec) {
	if r == nil || c == nil {
		return
	}
	id := c.ID()
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.codecs[id]; !exists {
		r.order = append(r.order, id)
	}
	r.codecs[id] = c
}

func normalizeProtocolID(id ProtocolID) ProtocolID {
	if id == "kiro" {
		return ProtocolKiroEventStream
	}
	return id
}

// Get 按协议 ID 查询已注册驱动。
func (r *Registry) Get(id ProtocolID) (Codec, bool) {
	if r == nil || id == "" {
		return nil, false
	}
	id = normalizeProtocolID(id)
	r.mu.RLock()
	c, ok := r.codecs[id]
	r.mu.RUnlock()
	return c, ok
}

// MatchInbound 按注册顺序匹配首个认领该 HTTP 方法与路径的协议驱动。
func (r *Registry) MatchInbound(method, subPath string, query url.Values) (InboundMatch, bool) {
	if r == nil {
		return InboundMatch{}, false
	}
	r.mu.RLock()
	snapshot := make([]Codec, 0, len(r.order))
	for _, id := range r.order {
		if c := r.codecs[id]; c != nil {
			snapshot = append(snapshot, c)
		}
	}
	r.mu.RUnlock()

	for _, c := range snapshot {
		if m, ok := c.MatchInbound(method, subPath, query); ok && m.Matched {
			if m.Protocol == "" {
				m.Protocol = c.ID()
			}
			return m, true
		}
	}
	return InboundMatch{}, false
}

// SameFamily 判断两个协议 ID 是否同属一个原生线协议族（可走同协议 Fast-Path）。
func (r *Registry) SameFamily(a, b ProtocolID) bool {
	a = normalizeProtocolID(a)
	b = normalizeProtocolID(b)
	if a == b {
		return true
	}
	if r == nil || a == "" || b == "" {
		return false
	}
	r.mu.RLock()
	ca := r.codecs[a]
	cb := r.codecs[b]
	r.mu.RUnlock()
	if ca == nil || cb == nil {
		return false
	}
	return ca.Family() != "" && ca.Family() == cb.Family()
}

// Registered 返回按注册顺序排列的全部已注册协议 ID 列表副本。
func (r *Registry) Registered() []ProtocolID {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ProtocolID, len(r.order))
	copy(out, r.order)
	return out
}

// HasExplicitAPIVersionPath 判断 BaseURL 路径尾部是否已显式包含 API 版本段或专用端点路径，避免重复追加 /v1。
func HasExplicitAPIVersionPath(base string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(base), "/")
	if trimmed == "" {
		return false
	}
	pathPart := trimmed
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		pathPart = strings.TrimRight(u.Path, "/")
	}
	low := strings.ToLower(pathPart)
	if low == "" {
		return false
	}
	explicitSuffixes := []string{
		"/api/paas/v4",
		"/api/v3",
		"/v1beta/openai",
		"/backend-api/codex",
		"/v1beta",
		"/v1alpha",
		"/openai",
		"/v1",
		"/v2",
		"/v3",
		"/v4",
	}
	for _, suf := range explicitSuffixes {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

// HasCustomAuthorization 检测扩展头中是否已显式提供非空 Authorization 头。
func HasCustomAuthorization(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "Authorization") && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// CopyExtraHeaders 将上游配置中的非内部扩展头写入出站 HTTP 请求。
func CopyExtraHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		tk := strings.TrimSpace(k)
		if tk == "" || strings.EqualFold(tk, "X-Anthropic-Auth") {
			continue
		}
		req.Header.Set(tk, v)
	}
}

// ApplyDefaultUpstreamHeaders 为基础 JSON/SSE 上游注入通用内容类型、流式头与自定义扩展头。
func ApplyDefaultUpstreamHeaders(req *http.Request, spec UpstreamSpec, isStream bool) {
	req.Header.Set("Content-Type", "application/json")
	if isStream {
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Accept-Encoding", "identity")
	}
	if !HasCustomAuthorization(spec.ExtraHeaders) && spec.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+spec.APIKey)
	}
	CopyExtraHeaders(req, spec.ExtraHeaders)
}
