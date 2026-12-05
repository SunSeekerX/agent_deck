package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

type GatewayUsageWindow struct {
	Kind             string
	AgentID          string
	Model            string
	EarliestMs       int64
	Calls            int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

type GatewayLedgerSnapshot struct {
	Hours    []GatewayCostBucket
	Receipts []GatewayLogRecord
	Windows  []GatewayUsageWindow
}

func (a *AnalyticsDB) gatewayLedgerSource() (string, []any, error) {
	source := `SELECT * FROM gateway_request_logs`
	var args []any
	if a.archiveDir != "" {
		files, err := filepath.Glob(filepath.Join(a.archiveDir, "gateway_logs_*.parquet"))
		if err != nil {
			return "", nil, err
		}
		if len(files) > 0 {
			params := make([]string, len(files))
			for i, file := range files {
				params[i] = "?"
				args = append(args, filepath.ToSlash(file))
			}
			source += ` UNION ALL BY NAME SELECT * FROM read_parquet([` + strings.Join(params, ",") + `], union_by_name=true)`
		}
	}
	return `WITH ledger_logs AS (SELECT * FROM (` + source + `) QUALIFY ROW_NUMBER() OVER (PARTITION BY id ORDER BY COALESCE(response_id,'') DESC)=1) `, args, nil
}

const ledgerBillable = `(input_tokens>0 OR output_tokens>0 OR COALESCE(cache_read_tokens,0)>0 OR COALESCE(cache_write_tokens,0)>0 OR COALESCE(reasoning_tokens,0)>0 OR (status_code>=200 AND status_code<400))`

// ReadGatewayLedger reads exact window totals and requested receipts under the same writer lock.
// Archived requests remain queryable, including archives created before response IDs were recorded.
func (a *AnalyticsDB) ReadGatewayLedger(ctx context.Context, responseIDs []string, now time.Time) (GatewayLedgerSnapshot, error) {
	var out GatewayLedgerSnapshot
	if a == nil {
		return out, fmt.Errorf("gateway analytics unavailable")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return out, fmt.Errorf("gateway analytics closed")
	}
	source, sourceArgs, err := a.gatewayLedgerSource()
	if err != nil {
		return out, err
	}
	rows, err := a.db.QueryContext(ctx, `SELECT hour_bucket_ms,agent_id,model,requests,successes,failures,input_tokens,output_tokens,COALESCE(cache_read_tokens,0),COALESCE(cache_write_tokens,0),COALESCE(reasoning_tokens,0) FROM gateway_stats_hourly ORDER BY hour_bucket_ms,agent_id,model`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var b GatewayCostBucket
		if err := rows.Scan(&b.HourBucketMs, &b.AgentID, &b.Model, &b.Requests, &b.Successes, &b.Failures, &b.InputTokens, &b.OutputTokens, &b.CacheReadTokens, &b.CacheWriteTokens, &b.ReasoningTokens); err != nil {
			rows.Close()
			return out, err
		}
		b.Calls = b.Successes
		if b.InputTokens+b.OutputTokens+b.CacheReadTokens+b.CacheWriteTokens > 0 && b.Calls == 0 {
			b.Calls = b.Requests
		}
		out.Hours = append(out.Hours, b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}

	seen := map[string]bool{}
	ids := make([]string, 0, len(responseIDs))
	for _, id := range responseIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for start := 0; start < len(ids); start += 400 {
		batch := ids[start:min(start+400, len(ids))]
		args := append([]any(nil), sourceArgs...)
		for _, id := range batch {
			args = append(args, id)
		}
		query := source + `SELECT id,timestamp_ms,agent_id,route_mode,source_protocol,target_protocol,upstream_name,request_model,upstream_model,status_code,latency_ms,input_tokens,output_tokens,COALESCE(cache_read_tokens,0),COALESCE(cache_write_tokens,0),COALESCE(reasoning_tokens,0),error_msg,COALESCE(response_id,'') FROM ledger_logs WHERE response_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",") + `) AND ` + ledgerBillable
		r, err := a.db.QueryContext(ctx, query, args...)
		if err != nil {
			return out, err
		}
		for r.Next() {
			var v GatewayLogRecord
			if err := r.Scan(&v.ID, &v.Timestamp, &v.AgentID, &v.RouteMode, &v.SourceProtocol, &v.TargetProtocol, &v.UpstreamName, &v.RequestModel, &v.UpstreamModel, &v.StatusCode, &v.LatencyMs, &v.InputTokens, &v.OutputTokens, &v.CacheReadTokens, &v.CacheWriteTokens, &v.ReasoningTokens, &v.ErrorMsg, &v.ResponseID); err != nil {
				r.Close()
				return out, err
			}
			out.Receipts = append(out.Receipts, v)
		}
		err = r.Err()
		r.Close()
		if err != nil {
			return out, err
		}
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for _, window := range []struct {
		kind  string
		start time.Time
	}{{"5h", now.Add(-5 * time.Hour)}, {"7d", now.Add(-7 * 24 * time.Hour)}, {"today", today}, {"week", today.AddDate(0, 0, -6)}, {"month", today.AddDate(0, 0, -29)}} {
		args := append(append([]any(nil), sourceArgs...), window.start.UnixMilli(), now.UnixMilli())
		r, err := a.db.QueryContext(ctx, source+`SELECT agent_id,COALESCE(NULLIF(upstream_model,''),request_model),MIN(timestamp_ms),COUNT(*),COALESCE(SUM(input_tokens),0),COALESCE(SUM(output_tokens),0),COALESCE(SUM(cache_read_tokens),0),COALESCE(SUM(cache_write_tokens),0),COALESCE(SUM(reasoning_tokens),0) FROM ledger_logs WHERE timestamp_ms>=? AND timestamp_ms<=? AND `+ledgerBillable+` GROUP BY agent_id,COALESCE(NULLIF(upstream_model,''),request_model)`, args...)
		if err != nil {
			return out, err
		}
		for r.Next() {
			v := GatewayUsageWindow{Kind: window.kind}
			if err := r.Scan(&v.AgentID, &v.Model, &v.EarliestMs, &v.Calls, &v.InputTokens, &v.OutputTokens, &v.CacheReadTokens, &v.CacheWriteTokens, &v.ReasoningTokens); err != nil {
				r.Close()
				return out, err
			}
			out.Windows = append(out.Windows, v)
		}
		err = r.Err()
		r.Close()
		if err != nil {
			return out, err
		}
	}
	return out, nil
}
