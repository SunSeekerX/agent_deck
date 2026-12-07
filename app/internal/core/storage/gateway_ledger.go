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

const ledgerBillable = `(input_tokens>0 OR output_tokens>0 OR COALESCE(cache_read_tokens,0)>0 OR COALESCE(cache_write_tokens,0)>0 OR COALESCE(reasoning_tokens,0)>0 OR (status_code>=200 AND status_code<400))`

func (a *AnalyticsDB) parquetHasColumn(ctx context.Context, parquetPlaceholders string, parquetArgs []any, colName string) (bool, error) {
	rows, err := a.db.QueryContext(ctx, `SELECT * FROM read_parquet([`+parquetPlaceholders+`], union_by_name=true) LIMIT 0`, parquetArgs...)
	if err != nil {
		return false, err
	}
	cols, colErr := rows.Columns()
	closeErr := rows.Close()
	if colErr != nil {
		return false, colErr
	}
	if closeErr != nil {
		return false, closeErr
	}
	for _, c := range cols {
		if strings.EqualFold(c, colName) {
			return true, nil
		}
	}
	return false, nil
}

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

	var parquetFiles []string
	if a.archiveDir != "" {
		files, err := filepath.Glob(filepath.Join(a.archiveDir, "gateway_logs_*.parquet"))
		if err != nil {
			return out, err
		}
		parquetFiles = files
	}
	var parquetPlaceholders string
	var parquetArgs []any
	if len(parquetFiles) > 0 {
		params := make([]string, len(parquetFiles))
		parquetArgs = make([]any, len(parquetFiles))
		for i, file := range parquetFiles {
			params[i] = "?"
			parquetArgs[i] = filepath.ToSlash(file)
		}
		parquetPlaceholders = strings.Join(params, ",")
	}

	rows, err := a.db.QueryContext(ctx, `SELECT hour_bucket_ms,agent_id,model,requests,successes,failures,input_tokens,output_tokens,COALESCE(cache_read_tokens,0),COALESCE(cache_write_tokens,0),COALESCE(reasoning_tokens,0) FROM gateway_stats_hourly ORDER BY hour_bucket_ms,agent_id,model`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var b GatewayCostBucket
		if err := rows.Scan(&b.HourBucketMs, &b.AgentID, &b.Model, &b.Requests, &b.Successes, &b.Failures, &b.InputTokens, &b.OutputTokens, &b.CacheReadTokens, &b.CacheWriteTokens, &b.ReasoningTokens); err != nil {
			_ = rows.Close()
			return out, err
		}
		b.Calls = b.Successes
		if b.InputTokens+b.OutputTokens+b.CacheReadTokens+b.CacheWriteTokens > 0 && b.Calls == 0 {
			b.Calls = b.Requests
		}
		out.Hours = append(out.Hours, b)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return out, err
	}

	seen := make(map[string]struct{}, len(responseIDs))
	ids := make([]string, 0, len(responseIDs))
	for _, id := range responseIDs {
		if id != "" {
			if _, ok := seen[id]; !ok {
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
		}
	}
	if len(ids) > 0 {
		parquetHasResponseID := false
		if len(parquetFiles) > 0 {
			hasCol, colErr := a.parquetHasColumn(ctx, parquetPlaceholders, parquetArgs, "response_id")
			if colErr != nil {
				return out, colErr
			}
			parquetHasResponseID = hasCol
		}
		const receiptCols = `id,timestamp_ms,agent_id,route_mode,source_protocol,target_protocol,upstream_name,request_model,upstream_model,status_code,latency_ms,input_tokens,output_tokens,COALESCE(cache_read_tokens,0),COALESCE(cache_write_tokens,0),COALESCE(reasoning_tokens,0),error_msg,COALESCE(response_id,'')`
		const receiptChunkSize = 2000
		for start := 0; start < len(ids); start += receiptChunkSize {
			batch := ids[start:min(start+receiptChunkSize, len(ids))]
			inPlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
			var query string
			var args []any
			if !parquetHasResponseID {
				// Zero-Parquet 或全旧版无 response_id 归档快路径：直查热表，零 UNION / 零 QUALIFY
				args = make([]any, 0, len(batch))
				for _, id := range batch {
					args = append(args, id)
				}
				query = `SELECT ` + receiptCols + ` FROM gateway_request_logs WHERE response_id IN (` + inPlaceholders + `) AND ` + ledgerBillable
			} else {
				// 谓词下推：先在热表与含 response_id 的 Parquet 分支各自过滤，再仅对命中行去重
				args = make([]any, 0, len(batch)*2+len(parquetArgs))
				for _, id := range batch {
					args = append(args, id)
				}
				args = append(args, parquetArgs...)
				for _, id := range batch {
					args = append(args, id)
				}
				query = `WITH matched_logs AS (` +
					`SELECT * FROM (` +
					`SELECT * FROM gateway_request_logs WHERE response_id IN (` + inPlaceholders + `) AND ` + ledgerBillable +
					` UNION ALL BY NAME ` +
					`SELECT * FROM read_parquet([` + parquetPlaceholders + `], union_by_name=true) WHERE response_id IN (` + inPlaceholders + `)` +
					`) WHERE ` + ledgerBillable +
					` QUALIFY ROW_NUMBER() OVER (PARTITION BY id ORDER BY COALESCE(response_id,'') DESC)=1` +
					`) SELECT ` + receiptCols + ` FROM matched_logs`
			}
			r, err := a.db.QueryContext(ctx, query, args...)
			if err != nil {
				return out, err
			}
			for r.Next() {
				var v GatewayLogRecord
				if err := r.Scan(&v.ID, &v.Timestamp, &v.AgentID, &v.RouteMode, &v.SourceProtocol, &v.TargetProtocol, &v.UpstreamName, &v.RequestModel, &v.UpstreamModel, &v.StatusCode, &v.LatencyMs, &v.InputTokens, &v.OutputTokens, &v.CacheReadTokens, &v.CacheWriteTokens, &v.ReasoningTokens, &v.ErrorMsg, &v.ResponseID); err != nil {
					_ = r.Close()
					return out, err
				}
				out.Receipts = append(out.Receipts, v)
			}
			err = r.Err()
			_ = r.Close()
			if err != nil {
				return out, err
			}
		}
	}

	type ledgerWindowSpec struct {
		kind    string
		startMs int64
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	nowMs := now.UnixMilli()
	windowSpecs := [5]ledgerWindowSpec{
		{kind: "5h", startMs: now.Add(-5 * time.Hour).UnixMilli()},
		{kind: "7d", startMs: now.Add(-7 * 24 * time.Hour).UnixMilli()},
		{kind: "today", startMs: today.UnixMilli()},
		{kind: "week", startMs: today.AddDate(0, 0, -6).UnixMilli()},
		{kind: "month", startMs: today.AddDate(0, 0, -29).UnixMilli()},
	}
	minStartMs := windowSpecs[0].startMs
	for _, ws := range windowSpecs[1:] {
		if ws.startMs < minStartMs {
			minStartMs = ws.startMs
		}
	}

	const windowAggExpr = `,` +
		`CAST(COALESCE(MIN(timestamp_ms) FILTER (WHERE timestamp_ms>=?),0) AS BIGINT),` +
		`CAST(COUNT(*) FILTER (WHERE timestamp_ms>=?) AS BIGINT),` +
		`CAST(COALESCE(SUM(input_tokens) FILTER (WHERE timestamp_ms>=?),0) AS BIGINT),` +
		`CAST(COALESCE(SUM(output_tokens) FILTER (WHERE timestamp_ms>=?),0) AS BIGINT),` +
		`CAST(COALESCE(SUM(cache_read_tokens) FILTER (WHERE timestamp_ms>=?),0) AS BIGINT),` +
		`CAST(COALESCE(SUM(cache_write_tokens) FILTER (WHERE timestamp_ms>=?),0) AS BIGINT),` +
		`CAST(COALESCE(SUM(reasoning_tokens) FILTER (WHERE timestamp_ms>=?),0) AS BIGINT)`

	var selectSB strings.Builder
	selectSB.WriteString(`SELECT agent_id,COALESCE(NULLIF(upstream_model,''),COALESCE(request_model,''))`)
	aggArgs := make([]any, 0, len(windowSpecs)*7)
	for _, ws := range windowSpecs {
		selectSB.WriteString(windowAggExpr)
		aggArgs = append(aggArgs, ws.startMs, ws.startMs, ws.startMs, ws.startMs, ws.startMs, ws.startMs, ws.startMs)
	}

	var winQuery string
	var winArgs []any
	if len(parquetFiles) == 0 {
		// Zero-Parquet 单趟 5 窗口快路径：跳过 UNION ALL 与 QUALIFY ROW_NUMBER
		winQuery = selectSB.String() +
			` FROM gateway_request_logs WHERE timestamp_ms>=? AND timestamp_ms<=? AND ` + ledgerBillable +
			` GROUP BY agent_id,COALESCE(NULLIF(upstream_model,''),COALESCE(request_model,''))`
		winArgs = append(aggArgs, minStartMs, nowMs)
	} else {
		// 谓词下推至热表与 Parquet 分支（利用 Parquet 行组 zone map 裁剪冷归档），仅对有效窗口内记录去重并单趟完成 5 窗口聚合
		cteSQL := `WITH ledger_logs AS (` +
			`SELECT id,timestamp_ms,agent_id,request_model,upstream_model,status_code,` +
			`input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,response_id ` +
			`FROM (` +
			`SELECT id,timestamp_ms,agent_id,request_model,upstream_model,status_code,` +
			`input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,response_id ` +
			`FROM gateway_request_logs WHERE timestamp_ms>=? AND timestamp_ms<=? AND ` + ledgerBillable +
			` UNION ALL BY NAME ` +
			`SELECT * FROM read_parquet([` + parquetPlaceholders + `], union_by_name=true) WHERE timestamp_ms>=? AND timestamp_ms<=?` +
			`) WHERE ` + ledgerBillable +
			` QUALIFY ROW_NUMBER() OVER (PARTITION BY id ORDER BY COALESCE(response_id,'') DESC)=1) `
		winQuery = cteSQL + selectSB.String() +
			` FROM ledger_logs GROUP BY agent_id,COALESCE(NULLIF(upstream_model,''),COALESCE(request_model,''))`
		winArgs = make([]any, 0, 2+len(parquetArgs)+2+len(aggArgs))
		winArgs = append(winArgs, minStartMs, nowMs)
		winArgs = append(winArgs, parquetArgs...)
		winArgs = append(winArgs, minStartMs, nowMs)
		winArgs = append(winArgs, aggArgs...)
	}

	type windowAggRow struct {
		earliestMs       int64
		calls            int64
		inputTokens      int64
		outputTokens     int64
		cacheReadTokens  int64
		cacheWriteTokens int64
		reasoningTokens  int64
	}
	r, err := a.db.QueryContext(ctx, winQuery, winArgs...)
	if err != nil {
		return out, err
	}
	for r.Next() {
		var agentID, model string
		var vals [5]windowAggRow
		if err := r.Scan(
			&agentID, &model,
			&vals[0].earliestMs, &vals[0].calls, &vals[0].inputTokens, &vals[0].outputTokens, &vals[0].cacheReadTokens, &vals[0].cacheWriteTokens, &vals[0].reasoningTokens,
			&vals[1].earliestMs, &vals[1].calls, &vals[1].inputTokens, &vals[1].outputTokens, &vals[1].cacheReadTokens, &vals[1].cacheWriteTokens, &vals[1].reasoningTokens,
			&vals[2].earliestMs, &vals[2].calls, &vals[2].inputTokens, &vals[2].outputTokens, &vals[2].cacheReadTokens, &vals[2].cacheWriteTokens, &vals[2].reasoningTokens,
			&vals[3].earliestMs, &vals[3].calls, &vals[3].inputTokens, &vals[3].outputTokens, &vals[3].cacheReadTokens, &vals[3].cacheWriteTokens, &vals[3].reasoningTokens,
			&vals[4].earliestMs, &vals[4].calls, &vals[4].inputTokens, &vals[4].outputTokens, &vals[4].cacheReadTokens, &vals[4].cacheWriteTokens, &vals[4].reasoningTokens,
		); err != nil {
			_ = r.Close()
			return out, err
		}
		for i, ws := range windowSpecs {
			v := vals[i]
			if v.calls <= 0 {
				continue
			}
			out.Windows = append(out.Windows, GatewayUsageWindow{
				Kind:             ws.kind,
				AgentID:          agentID,
				Model:            model,
				EarliestMs:       v.earliestMs,
				Calls:            v.calls,
				InputTokens:      v.inputTokens,
				OutputTokens:     v.outputTokens,
				CacheReadTokens:  v.cacheReadTokens,
				CacheWriteTokens: v.cacheWriteTokens,
				ReasoningTokens:  v.reasoningTokens,
			})
		}
	}
	err = r.Err()
	_ = r.Close()
	if err != nil {
		return out, err
	}
	return out, nil
}
