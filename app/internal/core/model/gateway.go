package model

// GatewayLogRow describes a single local proxy gateway request log entry.
type GatewayLogRow struct {
	ID               int64  `json:"id"`
	EventID          string `json:"eventId,omitempty"`
	ResponseID       string `json:"responseId,omitempty"`
	Timestamp        int64  `json:"timestamp"`
	AgentID          string `json:"agentId"`
	RouteMode        string `json:"routeMode"`
	SourceProtocol   string `json:"sourceProtocol"`
	TargetProtocol   string `json:"targetProtocol"`
	UpstreamName     string `json:"upstreamName"`
	RequestModel     string `json:"requestModel"`
	UpstreamModel    string `json:"upstreamModel"`
	StatusCode       int    `json:"statusCode"`
	LatencyMs        int64  `json:"latencyMs"`
	InputTokens      int64  `json:"inputTokens"`
	OutputTokens     int64  `json:"outputTokens"`
	CacheReadTokens  int64  `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64  `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  int64  `json:"reasoningTokens,omitempty"`
	ErrorMsg         string `json:"errorMsg"`
}

// GatewayStatsSummary describes aggregated proxy gateway throughput, token, and latency metrics.
type GatewayStatsSummary struct {
	TotalRequests         int64   `json:"totalRequests"`
	SuccessRequests       int64   `json:"successRequests"`
	FailedRequests        int64   `json:"failedRequests"`
	TotalInputTokens      int64   `json:"totalInputTokens"`
	TotalOutputTokens     int64   `json:"totalOutputTokens"`
	TotalCacheReadTokens  int64   `json:"totalCacheReadTokens,omitempty"`
	TotalCacheWriteTokens int64   `json:"totalCacheWriteTokens,omitempty"`
	TotalReasoningTokens  int64   `json:"totalReasoningTokens,omitempty"`
	AvgLatencyMs          float64 `json:"avgLatencyMs"`
	P50LatencyMs          float64 `json:"p50LatencyMs,omitempty"`
	P95LatencyMs          float64 `json:"p95LatencyMs,omitempty"`
}
