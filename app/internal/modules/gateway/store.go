package gateway

import (
	"time"

	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
)

// Store wraps the shared storage hub to provide gateway-owned request log and analytics persistence.
type Store struct {
	hub *storage.Hub
}

// OpenStore creates a gateway analytics store backed by the given storage hub.
func OpenStore(hub *storage.Hub) *Store {
	if hub == nil {
		return nil
	}
	return &Store{hub: hub}
}

// Hub returns the underlying unified storage hub.
func (s *Store) Hub() *storage.Hub {
	if s == nil {
		return nil
	}
	return s.hub
}

func toGatewayLogRecord(row model.GatewayLogRow) storage.GatewayLogRecord {
	return storage.GatewayLogRecord{
		EventID:          row.EventID,
		ResponseID:       row.ResponseID,
		Timestamp:        row.Timestamp,
		AgentID:          row.AgentID,
		RouteMode:        row.RouteMode,
		SourceProtocol:   row.SourceProtocol,
		TargetProtocol:   row.TargetProtocol,
		UpstreamName:     row.UpstreamName,
		RequestModel:     row.RequestModel,
		UpstreamModel:    row.UpstreamModel,
		StatusCode:       row.StatusCode,
		LatencyMs:        row.LatencyMs,
		InputTokens:      row.InputTokens,
		OutputTokens:     row.OutputTokens,
		CacheReadTokens:  row.CacheReadTokens,
		CacheWriteTokens: row.CacheWriteTokens,
		ReasoningTokens:  row.ReasoningTokens,
		ErrorMsg:         row.ErrorMsg,
	}
}

// AppendLog writes a single gateway request log entry into DuckDB analytics storage.
func (s *Store) AppendLog(row model.GatewayLogRow) error {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil
	}
	return s.hub.Analytics.AppendGatewayLog(toGatewayLogRecord(row))
}

// AppendLogsBatch writes a batch of gateway request log entries into DuckDB analytics storage in a single transaction.
func (s *Store) AppendLogsBatch(rows []model.GatewayLogRow) error {
	if s == nil || s.hub == nil || s.hub.Analytics == nil || len(rows) == 0 {
		return nil
	}
	recs := make([]storage.GatewayLogRecord, len(rows))
	for i, row := range rows {
		recs[i] = toGatewayLogRecord(row)
	}
	return s.hub.Analytics.AppendGatewayLogsBatch(recs)
}

// RecentLogs returns up to limit recent gateway request logs in reverse chronological order.
func (s *Store) RecentLogs(limit int) ([]model.GatewayLogRow, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	recs, err := s.hub.Analytics.ListGatewayLogs(limit)
	if err != nil {
		return nil, err
	}
	list := make([]model.GatewayLogRow, 0, len(recs))
	for _, r := range recs {
		list = append(list, model.GatewayLogRow{
			ResponseID:       r.ResponseID,
			ID:               r.ID,
			Timestamp:        r.Timestamp,
			AgentID:          r.AgentID,
			RouteMode:        r.RouteMode,
			SourceProtocol:   r.SourceProtocol,
			TargetProtocol:   r.TargetProtocol,
			UpstreamName:     r.UpstreamName,
			RequestModel:     r.RequestModel,
			UpstreamModel:    r.UpstreamModel,
			StatusCode:       r.StatusCode,
			LatencyMs:        r.LatencyMs,
			InputTokens:      r.InputTokens,
			OutputTokens:     r.OutputTokens,
			CacheReadTokens:  r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens,
			ReasoningTokens:  r.ReasoningTokens,
			ErrorMsg:         r.ErrorMsg,
		})
	}
	return list, nil
}

// Stats queries uncached gateway aggregate metrics including P50 and P95 latencies.
func (s *Store) Stats() (model.GatewayStatsSummary, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return model.GatewayStatsSummary{}, nil
	}
	st, err := s.hub.Analytics.GatewayStats()
	if err != nil {
		return model.GatewayStatsSummary{}, err
	}
	return toGatewayStatsSummary(st), nil
}

// StatsCached returns gateway aggregate metrics using an in-memory TTL cache to avoid hot-path contention.
func (s *Store) StatsCached(ttl time.Duration) (model.GatewayStatsSummary, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return model.GatewayStatsSummary{}, nil
	}
	st, err := s.hub.Analytics.GatewayStatsCached(ttl)
	if err != nil {
		return model.GatewayStatsSummary{}, err
	}
	return toGatewayStatsSummary(st), nil
}

// BreakdownByAgent returns aggregated request and token breakdowns grouped by agent ID.
func (s *Store) BreakdownByAgent(limit int) ([]storage.DimensionBreakdown, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	return s.hub.Analytics.GatewayBreakdownByAgent(limit)
}

// BreakdownByModel returns aggregated request and token breakdowns grouped by model ID.
func (s *Store) BreakdownByModel(limit int) ([]storage.DimensionBreakdown, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	return s.hub.Analytics.GatewayBreakdownByModel(limit)
}

// HourlyBuckets returns hourly pre-aggregated gateway traffic buckets for the last hours window.
func (s *Store) HourlyBuckets(hours int) ([]storage.HourlyBucket, error) {
	if s == nil || s.hub == nil || s.hub.Analytics == nil {
		return nil, nil
	}
	return s.hub.Analytics.GatewayHourlySeries(hours)
}

func toGatewayStatsSummary(st storage.GatewayAnalyticsSummary) model.GatewayStatsSummary {
	return model.GatewayStatsSummary{
		TotalRequests:         st.TotalRequests,
		SuccessRequests:       st.SuccessRequests,
		FailedRequests:        st.FailedRequests,
		TotalInputTokens:      st.TotalInputTokens,
		TotalOutputTokens:     st.TotalOutputTokens,
		TotalCacheReadTokens:  st.TotalCacheReadTokens,
		TotalCacheWriteTokens: st.TotalCacheWriteTokens,
		TotalReasoningTokens:  st.TotalReasoningTokens,
		AvgLatencyMs:          st.AvgLatencyMs,
		P50LatencyMs:          st.P50LatencyMs,
		P95LatencyMs:          st.P95LatencyMs,
	}
}
