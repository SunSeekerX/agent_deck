package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	appcfg "agent_deck/internal/core/config"
)

const (
	AnalyticsSchemaVersion = 2
	// recentLatencyWindowSize 有界分位延迟窗口容量（固定最多 2000 行环形槽表 + 16KB 内存环，彻底杜绝全表 SEQ_SCAN）
	recentLatencyWindowSize = 2000
)

// GatewayLogRecord 描述写入 DuckDB 分析层的单条代理网关请求流水
type GatewayLogRecord struct {
	ID               int64
	EventID          string
	ResponseID       string
	Timestamp        int64
	AgentID          string
	RouteMode        string
	SourceProtocol   string
	TargetProtocol   string
	UpstreamName     string
	RequestModel     string
	UpstreamModel    string
	StatusCode       int
	LatencyMs        int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	ErrorMsg         string
}

// GatewayAnalyticsSummary 描述 DuckDB 列存聚合产出的全局指标（含 P50/P95 分位延迟）
type GatewayAnalyticsSummary struct {
	TotalRequests         int64
	SuccessRequests       int64
	FailedRequests        int64
	TotalInputTokens      int64
	TotalOutputTokens     int64
	TotalCacheReadTokens  int64
	TotalCacheWriteTokens int64
	TotalReasoningTokens  int64
	AvgLatencyMs          float64
	P50LatencyMs          float64
	P95LatencyMs          float64
}

// DimensionBreakdown 描述按 Agent / 模型 / 上游维度的聚合统计
type DimensionBreakdown struct {
	Key              string
	Requests         int64
	Successes        int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	AvgLatencyMs     float64
}

// HourlyBucket 描述按小时预聚合的网关吞吐与 Token 趋势点
type HourlyBucket struct {
	HourBucketMs     int64
	Requests         int64
	Successes        int64
	Failures         int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	AvgLatencyMs     float64
}

// GatewayCostBucket 描述从小时预聚合表读取的全量按 (hour_bucket_ms, agent_id, model) 维度费用统计桶（无行数截断）
type GatewayCostBucket struct {
	HourBucketMs     int64
	AgentID          string
	Model            string
	Calls            int64
	Requests         int64
	Successes        int64
	Failures         int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
}

// SSHMetricRecord 描述写入 DuckDB 时序表的远端 SSH 主机采样指标
type SSHMetricRecord struct {
	TimestampMs int64
	HostID      string
	CPUPercent  float64
	MemUsedMB   int64
	MemTotalMB  int64
	Load1       float64
	DiskPercent float64
}

// ArchiveResult 描述冷数据归档为 ZSTD Parquet 的执行结果
type ArchiveResult struct {
	GatewayRowsArchived int64
	SSHRowsArchived     int64
	Files               []string
}

// AnalyticsDB 封装基于 DuckDB 2.0 LTS 的列存分析与 Parquet 冷归档引擎
type AnalyticsDB struct {
	path       string
	archiveDir string
	db         *sql.DB
	mu         sync.RWMutex
	closed     bool

	statsCacheMu  sync.Mutex
	statsCached   GatewayAnalyticsSummary
	statsCachedAt time.Time
	statsHasCache bool
	statsDirty    atomic.Bool

	recentLatMu     sync.Mutex
	recentLatRing   []int64
	recentLatIdx    int
	recentLatLoaded bool
	recentNextSlot  int
}

func hasSQLDriver(name string) bool {
	for _, d := range sql.Drivers() {
		if d == name {
			return true
		}
	}
	return false
}

// OpenAnalyticsDB 打开或初始化 DuckDB 2.0 LTS 列存分析库
func OpenAnalyticsDB(dbPath, archiveDir string) (*AnalyticsDB, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("DuckDB analytics path cannot be empty")
	}
	if !hasSQLDriver("duckdb") {
		return nil, fmt.Errorf("failed to open DuckDB 2.0: sql driver \"duckdb\" is not registered (import _ \"agent_deck/internal/core/storage/duckdbdriver\")")
	}
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create analytics directory: %w", err)
		}
	}
	if strings.TrimSpace(archiveDir) != "" {
		if err := os.MkdirAll(archiveDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create Parquet archive directory: %w", err)
		}
	}

	dsn := dbPath
	if dbPath == ":memory:" {
		dsn = ""
	}
	db, err := sql.Open("duckdb", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open DuckDB 2.0: %w", err)
	}
	db.SetMaxOpenConns(1)

	a := &AnalyticsDB{
		path:       dbPath,
		archiveDir: archiveDir,
		db:         db,
	}
	if dbPath != ":memory:" {
		if duckTmp := strings.TrimSpace(appcfg.TempSubDir("duckdb")); duckTmp != "" {
			escaped := strings.ReplaceAll(filepath.ToSlash(duckTmp), "'", "''")
			_, _ = db.Exec("SET temp_directory = '" + escaped + "'")
		}
	}
	if err := a.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return a, nil
}

func (a *AnalyticsDB) migrate() error {
	stmts := []string{
		`CREATE SEQUENCE IF NOT EXISTS seq_gateway_logs START 1;`,
		`CREATE TABLE IF NOT EXISTS gateway_request_logs (
			id BIGINT PRIMARY KEY DEFAULT nextval('seq_gateway_logs'),
			timestamp_ms BIGINT NOT NULL,
			agent_id VARCHAR NOT NULL DEFAULT '',
			route_mode VARCHAR NOT NULL DEFAULT '',
			source_protocol VARCHAR NOT NULL DEFAULT '',
			target_protocol VARCHAR NOT NULL DEFAULT '',
			upstream_name VARCHAR NOT NULL DEFAULT '',
			request_model VARCHAR NOT NULL DEFAULT '',
			upstream_model VARCHAR NOT NULL DEFAULT '',
			status_code INTEGER NOT NULL DEFAULT 0,
			latency_ms BIGINT NOT NULL DEFAULT 0,
			input_tokens BIGINT NOT NULL DEFAULT 0,
			output_tokens BIGINT NOT NULL DEFAULT 0,
			cache_read_tokens BIGINT NOT NULL DEFAULT 0,
			cache_write_tokens BIGINT NOT NULL DEFAULT 0,
			reasoning_tokens BIGINT NOT NULL DEFAULT 0,
			error_msg VARCHAR NOT NULL DEFAULT ''
		);`,
		`ALTER TABLE gateway_request_logs ADD COLUMN IF NOT EXISTS cache_read_tokens BIGINT DEFAULT 0;`,
		`ALTER TABLE gateway_request_logs ADD COLUMN IF NOT EXISTS cache_write_tokens BIGINT DEFAULT 0;`,
		`ALTER TABLE gateway_request_logs ADD COLUMN IF NOT EXISTS reasoning_tokens BIGINT DEFAULT 0;`,
		`ALTER TABLE gateway_request_logs ADD COLUMN IF NOT EXISTS response_id VARCHAR DEFAULT '';`,
		`CREATE TABLE IF NOT EXISTS gateway_stats_hourly (
			hour_bucket_ms BIGINT NOT NULL,
			agent_id VARCHAR NOT NULL DEFAULT '',
			model VARCHAR NOT NULL DEFAULT '',
			requests BIGINT NOT NULL DEFAULT 0,
			successes BIGINT NOT NULL DEFAULT 0,
			failures BIGINT NOT NULL DEFAULT 0,
			input_tokens BIGINT NOT NULL DEFAULT 0,
			output_tokens BIGINT NOT NULL DEFAULT 0,
			cache_read_tokens BIGINT NOT NULL DEFAULT 0,
			cache_write_tokens BIGINT NOT NULL DEFAULT 0,
			reasoning_tokens BIGINT NOT NULL DEFAULT 0,
			total_latency_ms BIGINT NOT NULL DEFAULT 0,
			PRIMARY KEY (hour_bucket_ms, agent_id, model)
		);`,
		`ALTER TABLE gateway_stats_hourly ADD COLUMN IF NOT EXISTS cache_read_tokens BIGINT DEFAULT 0;`,
		`ALTER TABLE gateway_stats_hourly ADD COLUMN IF NOT EXISTS cache_write_tokens BIGINT DEFAULT 0;`,
		`ALTER TABLE gateway_stats_hourly ADD COLUMN IF NOT EXISTS reasoning_tokens BIGINT DEFAULT 0;`,
		`CREATE TABLE IF NOT EXISTS gateway_recent_latencies (
			slot INTEGER PRIMARY KEY,
			id BIGINT NOT NULL,
			timestamp_ms BIGINT NOT NULL,
			latency_ms BIGINT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS gateway_recent_state (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			schema_version INTEGER NOT NULL,
			next_slot INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS gateway_log_dedup (
			event_id VARCHAR PRIMARY KEY,
			timestamp_ms BIGINT
		);`,
		`CREATE TABLE IF NOT EXISTS gateway_archived_event_ids (event_id VARCHAR PRIMARY KEY);`,
		`CREATE VIEW IF NOT EXISTS gateway_seen_events AS
			SELECT event_id FROM gateway_log_dedup UNION ALL SELECT event_id FROM gateway_archived_event_ids;`,
		`CREATE TABLE IF NOT EXISTS ssh_host_metrics (
			timestamp_ms BIGINT NOT NULL,
			host_id VARCHAR NOT NULL,
			cpu_pct DOUBLE NOT NULL DEFAULT 0,
			mem_used_mb BIGINT NOT NULL DEFAULT 0,
			mem_total_mb BIGINT NOT NULL DEFAULT 0,
			load1 DOUBLE NOT NULL DEFAULT 0,
			disk_pct DOUBLE NOT NULL DEFAULT 0
		);`,
		`CREATE SEQUENCE IF NOT EXISTS seq_network_speed START 1;`,
		`CREATE TABLE IF NOT EXISTS network_speed_records (
			id BIGINT PRIMARY KEY DEFAULT nextval('seq_network_speed'),
			timestamp_ms BIGINT NOT NULL,
			node_id VARCHAR NOT NULL DEFAULT '',
			node_name VARCHAR NOT NULL DEFAULT '',
			node_region VARCHAR NOT NULL DEFAULT '',
			proxy_mode VARCHAR NOT NULL DEFAULT '',
			effective_proxy VARCHAR NOT NULL DEFAULT '',
			preset VARCHAR NOT NULL DEFAULT 'standard',
			ping_ms DOUBLE NOT NULL DEFAULT 0,
			min_ping_ms DOUBLE NOT NULL DEFAULT 0,
			jitter_ms DOUBLE NOT NULL DEFAULT 0,
			download_mbps DOUBLE NOT NULL DEFAULT 0,
			peak_down_mbps DOUBLE NOT NULL DEFAULT 0,
			upload_mbps DOUBLE NOT NULL DEFAULT 0,
			peak_up_mbps DOUBLE NOT NULL DEFAULT 0,
			downloaded_bytes BIGINT NOT NULL DEFAULT 0,
			uploaded_bytes BIGINT NOT NULL DEFAULT 0,
			server_edge VARCHAR NOT NULL DEFAULT '',
			client_ip VARCHAR NOT NULL DEFAULT '',
			dual_group_id VARCHAR NOT NULL DEFAULT '',
			error_msg VARCHAR NOT NULL DEFAULT ''
		);`,
	}
	for _, stmt := range stmts {
		if _, err := a.db.Exec(stmt); err != nil {
			return fmt.Errorf("failed to initialize DuckDB analytics tables: %w", err)
		}
	}
	if err := a.migrateRecentLatencies(); err != nil {
		return err
	}
	return ApplyRegisteredAnalyticsMigrations(a.db)
}

// 旧版本按倒序下标回填槽位。一次性重建窗口并持久化游标，后续查询只读有界表。
func (a *AnalyticsDB) migrateRecentLatencies() error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version, nextSlot int
	err = tx.QueryRow(`SELECT schema_version, next_slot FROM gateway_recent_state WHERE id = 1`).Scan(&version, &nextSlot)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if version > AnalyticsSchemaVersion {
		return fmt.Errorf("unsupported analytics schema version: %d", version)
	}
	if version == AnalyticsSchemaVersion {
		if nextSlot < 0 || nextSlot >= recentLatencyWindowSize {
			return fmt.Errorf("invalid recent latency cursor: %d", nextSlot)
		}
		a.recentNextSlot = nextSlot
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM gateway_recent_latencies`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO gateway_recent_latencies(slot, id, timestamp_ms, latency_ms)
		SELECT row_number() OVER (ORDER BY id ASC) - 1, id, timestamp_ms, latency_ms
		FROM (
			SELECT id, timestamp_ms, latency_ms FROM gateway_request_logs
			ORDER BY id DESC LIMIT ?
		) recent
	`, recentLatencyWindowSize); err != nil {
		return fmt.Errorf("rebuild recent latency window: %w", err)
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM gateway_recent_latencies`).Scan(&count); err != nil {
		return err
	}
	nextSlot = count % recentLatencyWindowSize
	if _, err := tx.Exec(`
		INSERT INTO gateway_recent_state(id, schema_version, next_slot) VALUES(1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET schema_version = excluded.schema_version, next_slot = excluded.next_slot
	`, AnalyticsSchemaVersion, nextSlot); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.recentNextSlot = nextSlot
	return nil
}

// EngineName 返回分析引擎展示标识
func (a *AnalyticsDB) EngineName() string {
	return "DuckDB 2.0 LTS"
}

// Path 返回分析库文件路径
func (a *AnalyticsDB) Path() string {
	if a == nil {
		return ""
	}
	return a.path
}

// AppendGatewayLog 写入单条网关流水并同步累加小时级预聚合表
func (a *AnalyticsDB) AppendGatewayLog(row GatewayLogRecord) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return fmt.Errorf("DuckDB analytics database is closed")
	}
	if row.Timestamp <= 0 {
		row.Timestamp = time.Now().UnixMilli()
	}
	model := strings.TrimSpace(row.UpstreamModel)
	if model == "" {
		model = strings.TrimSpace(row.RequestModel)
	}
	isSuccess := row.StatusCode >= 200 && row.StatusCode < 400 && strings.TrimSpace(row.ErrorMsg) == ""
	var succInc, failInc int64
	if isSuccess {
		succInc = 1
	} else {
		failInc = 1
	}
	hourBucket := (row.Timestamp / 3600000) * 3600000

	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if row.EventID != "" {
		var exists int
		derr := tx.QueryRow(`SELECT 1 FROM gateway_seen_events WHERE event_id = ?`, row.EventID).Scan(&exists)
		if derr == nil {
			return nil
		}
		if !errors.Is(derr, sql.ErrNoRows) {
			return derr
		}
	}

	var insertedID int64
	if err := tx.QueryRow(`
		INSERT INTO gateway_request_logs (
			timestamp_ms, agent_id, route_mode, source_protocol, target_protocol,
			upstream_name, request_model, upstream_model, status_code, latency_ms,
			input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
			error_msg, response_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id
	`,
		row.Timestamp, row.AgentID, row.RouteMode, row.SourceProtocol, row.TargetProtocol,
		row.UpstreamName, row.RequestModel, row.UpstreamModel, row.StatusCode, row.LatencyMs,
		row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens, row.ReasoningTokens,
		row.ErrorMsg, row.ResponseID,
	).Scan(&insertedID); err != nil {
		return err
	}

	if _, err := tx.Exec(`
		INSERT INTO gateway_stats_hourly (
			hour_bucket_ms, agent_id, model, requests, successes, failures,
			input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
			total_latency_ms
		) VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (hour_bucket_ms, agent_id, model) DO UPDATE SET
			requests = gateway_stats_hourly.requests + 1,
			successes = gateway_stats_hourly.successes + excluded.successes,
			failures = gateway_stats_hourly.failures + excluded.failures,
			input_tokens = gateway_stats_hourly.input_tokens + excluded.input_tokens,
			output_tokens = gateway_stats_hourly.output_tokens + excluded.output_tokens,
			cache_read_tokens = COALESCE(gateway_stats_hourly.cache_read_tokens, 0) + excluded.cache_read_tokens,
			cache_write_tokens = COALESCE(gateway_stats_hourly.cache_write_tokens, 0) + excluded.cache_write_tokens,
			reasoning_tokens = COALESCE(gateway_stats_hourly.reasoning_tokens, 0) + excluded.reasoning_tokens,
			total_latency_ms = gateway_stats_hourly.total_latency_ms + excluded.total_latency_ms
	`, hourBucket, row.AgentID, model, succInc, failInc, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens, row.ReasoningTokens, row.LatencyMs); err != nil {
		return err
	}

	// 写入固定最多 2000 行的环形槽表，保证冷重启与查询期分位数扫描行数严格 <= 2000（零全表 SEQ_SCAN）
	slot := a.recentNextSlot
	if _, err := tx.Exec(`
		INSERT INTO gateway_recent_latencies (slot, id, timestamp_ms, latency_ms)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (slot) DO UPDATE SET
			id = excluded.id,
			timestamp_ms = excluded.timestamp_ms,
			latency_ms = excluded.latency_ms
	`, slot, insertedID, row.Timestamp, row.LatencyMs); err != nil {
		return err
	}
	nextSlot := (slot + 1) % recentLatencyWindowSize
	if _, err := tx.Exec(`UPDATE gateway_recent_state SET next_slot = ? WHERE id = 1`, nextSlot); err != nil {
		return err
	}
	if row.EventID != "" {
		if _, err := tx.Exec(
			`INSERT INTO gateway_log_dedup (event_id, timestamp_ms) VALUES (?, ?) ON CONFLICT (event_id) DO NOTHING`,
			row.EventID, row.Timestamp,
		); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	a.recentNextSlot = nextSlot
	a.pushRecentLatencyLocked(row.LatencyMs)
	a.statsDirty.Store(true)
	return nil
}

type hourlyAggKey struct {
	hourBucket int64
	agentID    string
	model      string
}

type hourlyAggDelta struct {
	requests         int64
	successes        int64
	failures         int64
	inputTokens      int64
	outputTokens     int64
	cacheReadTokens  int64
	cacheWriteTokens int64
	reasoningTokens  int64
	totalLatencyMs   int64
}

type recentLatencyEntry struct {
	slot        int
	id          int64
	timestampMs int64
	latencyMs   int64
}

func buildGatewayBatchAgg(rows []GatewayLogRecord, nowMs int64) ([]int64, map[hourlyAggKey]*hourlyAggDelta, []hourlyAggKey) {
	timestamps := make([]int64, len(rows))
	hourlyCap := min(len(rows), 32)
	hourlyMap := make(map[hourlyAggKey]*hourlyAggDelta, hourlyCap)
	hourlyKeys := make([]hourlyAggKey, 0, hourlyCap)
	for i := range rows {
		row := &rows[i]
		ts := row.Timestamp
		if ts <= 0 {
			ts = nowMs
		}
		timestamps[i] = ts
		model := strings.TrimSpace(row.UpstreamModel)
		if model == "" {
			model = strings.TrimSpace(row.RequestModel)
		}
		isSuccess := row.StatusCode >= 200 && row.StatusCode < 400 && strings.TrimSpace(row.ErrorMsg) == ""
		key := hourlyAggKey{
			hourBucket: (ts / 3600000) * 3600000,
			agentID:    row.AgentID,
			model:      model,
		}
		delta := hourlyMap[key]
		if delta == nil {
			delta = &hourlyAggDelta{}
			hourlyMap[key] = delta
			hourlyKeys = append(hourlyKeys, key)
		}
		delta.requests++
		if isSuccess {
			delta.successes++
		} else {
			delta.failures++
		}
		delta.inputTokens += row.InputTokens
		delta.outputTokens += row.OutputTokens
		delta.cacheReadTokens += row.CacheReadTokens
		delta.cacheWriteTokens += row.CacheWriteTokens
		delta.reasoningTokens += row.ReasoningTokens
		delta.totalLatencyMs += row.LatencyMs
	}
	return timestamps, hourlyMap, hourlyKeys
}

// AppendGatewayLogsBatch 在单个 DuckDB 事务内批量写入多条网关流水并同步聚合小时表与延迟环，显著降低大批量写入开销。
// 当批次中包含非空 EventID 时，在同一事务内对 gateway_log_dedup 执行批内及跨重启幂等去重，杜绝重放重复记账；
// 若批次全部 EventID 为空，走零开销快路径避免额外查询。
func (a *AnalyticsDB) AppendGatewayLogsBatch(rows []GatewayLogRecord) error {
	if a == nil || len(rows) == 0 {
		return nil
	}

	hasEventID := false
	for i := range rows {
		if rows[i].EventID != "" {
			hasEventID = true
			break
		}
	}

	nowMs := time.Now().UnixMilli()
	var (
		activeRows []GatewayLogRecord
		uniqueIDs  []string
		timestamps []int64
		hourlyMap  map[hourlyAggKey]*hourlyAggDelta
		hourlyKeys []hourlyAggKey
	)
	if !hasEventID {
		activeRows = rows
		timestamps, hourlyMap, hourlyKeys = buildGatewayBatchAgg(activeRows, nowMs)
	} else {
		seen := make(map[string]struct{}, len(rows))
		activeRows = make([]GatewayLogRecord, 0, len(rows))
		uniqueIDs = make([]string, 0, len(rows))
		for i := range rows {
			id := rows[i].EventID
			if id != "" {
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				uniqueIDs = append(uniqueIDs, id)
			}
			activeRows = append(activeRows, rows[i])
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return fmt.Errorf("DuckDB analytics database is closed")
	}

	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	const (
		logBatchChunkSize     = 250
		hourlyBatchChunkSize  = 250
		latencyBatchChunkSize = 250
		dedupLookupChunkSize  = 500
		dedupInsertChunkSize  = 250
		logRowTuple           = "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
		hourlyRowTuple        = "(?,?,?,?,?,?,?,?,?,?,?,?)"
		latRowTuple           = "(?,?,?,?)"
	)

	if len(uniqueIDs) > 0 {
		var existing map[string]struct{}
		for start := 0; start < len(uniqueIDs); start += dedupLookupChunkSize {
			end := min(start+dedupLookupChunkSize, len(uniqueIDs))
			chunk := uniqueIDs[start:end]
			var sb strings.Builder
			sb.Grow(64 + len(chunk)*2)
			sb.WriteString(`SELECT event_id FROM gateway_seen_events WHERE event_id IN (`)
			args := make([]any, len(chunk))
			for i, id := range chunk {
				if i > 0 {
					sb.WriteByte(',')
				}
				sb.WriteByte('?')
				args[i] = id
			}
			sb.WriteByte(')')
			r, qerr := tx.Query(sb.String(), args...)
			if qerr != nil {
				return qerr
			}
			for r.Next() {
				var foundID string
				if serr := r.Scan(&foundID); serr != nil {
					_ = r.Close()
					return serr
				}
				if existing == nil {
					existing = make(map[string]struct{}, len(chunk))
				}
				existing[foundID] = struct{}{}
			}
			rErr := r.Err()
			_ = r.Close()
			if rErr != nil {
				return rErr
			}
		}
		if len(existing) > 0 {
			filtered := make([]GatewayLogRecord, 0, len(activeRows))
			for i := range activeRows {
				id := activeRows[i].EventID
				if id != "" {
					if _, dup := existing[id]; dup {
						continue
					}
				}
				filtered = append(filtered, activeRows[i])
			}
			activeRows = filtered
			if len(activeRows) == 0 {
				return nil
			}
		}
		timestamps, hourlyMap, hourlyKeys = buildGatewayBatchAgg(activeRows, nowMs)
	}

	startLatIdx := len(activeRows) - recentLatencyWindowSize
	if startLatIdx < 0 {
		startLatIdx = 0
	}
	baseSlot := a.recentNextSlot
	recentEntries := make([]recentLatencyEntry, 0, len(activeRows)-startLatIdx)

	// 1. 分块多行 INSERT 写入 gateway_request_logs；仅对落入最近 2000 延迟环尾部的分块请求 RETURNING id
	for start := 0; start < len(activeRows); start += logBatchChunkSize {
		end := min(start+logBatchChunkSize, len(activeRows))
		chunkLen := end - start
		needIDs := end > startLatIdx

		var sb strings.Builder
		sb.Grow(320 + chunkLen*(len(logRowTuple)+1))
		sb.WriteString(`INSERT INTO gateway_request_logs (
			timestamp_ms, agent_id, route_mode, source_protocol, target_protocol,
			upstream_name, request_model, upstream_model, status_code, latency_ms,
			input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
			error_msg, response_id
		) VALUES `)
		args := make([]any, 0, chunkLen*17)
		for i := start; i < end; i++ {
			if i > start {
				sb.WriteByte(',')
			}
			sb.WriteString(logRowTuple)
			row := &activeRows[i]
			args = append(args,
				timestamps[i], row.AgentID, row.RouteMode, row.SourceProtocol, row.TargetProtocol,
				row.UpstreamName, row.RequestModel, row.UpstreamModel, row.StatusCode, row.LatencyMs,
				row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens, row.ReasoningTokens,
				row.ErrorMsg, row.ResponseID,
			)
		}
		if needIDs {
			sb.WriteString(" RETURNING id")
			r, err := tx.Query(sb.String(), args...)
			if err != nil {
				return err
			}
			idx := start
			for r.Next() {
				var insertedID int64
				if err := r.Scan(&insertedID); err != nil {
					_ = r.Close()
					return err
				}
				if idx < end && idx >= startLatIdx {
					recentEntries = append(recentEntries, recentLatencyEntry{
						slot:        (baseSlot + idx) % recentLatencyWindowSize,
						id:          insertedID,
						timestampMs: timestamps[idx],
						latencyMs:   activeRows[idx].LatencyMs,
					})
				}
				idx++
			}
			rErr := r.Err()
			_ = r.Close()
			if rErr != nil {
				return rErr
			}
			if idx != end {
				return fmt.Errorf("gateway_request_logs bulk insert returned %d ids, expected %d", idx-start, chunkLen)
			}
		} else {
			if _, err := tx.Exec(sb.String(), args...); err != nil {
				return err
			}
		}
	}

	// 2. 分块多行 UPSERT 内存预聚合后的唯一 (hour_bucket_ms, agent_id, model) 增量桶
	for start := 0; start < len(hourlyKeys); start += hourlyBatchChunkSize {
		end := min(start+hourlyBatchChunkSize, len(hourlyKeys))
		chunkLen := end - start

		var sb strings.Builder
		sb.Grow(640 + chunkLen*(len(hourlyRowTuple)+1))
		sb.WriteString(`INSERT INTO gateway_stats_hourly (
			hour_bucket_ms, agent_id, model, requests, successes, failures,
			input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
			total_latency_ms
		) VALUES `)
		args := make([]any, 0, chunkLen*12)
		for i := start; i < end; i++ {
			if i > start {
				sb.WriteByte(',')
			}
			sb.WriteString(hourlyRowTuple)
			k := hourlyKeys[i]
			d := hourlyMap[k]
			args = append(args,
				k.hourBucket, k.agentID, k.model, d.requests, d.successes, d.failures,
				d.inputTokens, d.outputTokens, d.cacheReadTokens, d.cacheWriteTokens, d.reasoningTokens,
				d.totalLatencyMs,
			)
		}
		sb.WriteString(` ON CONFLICT (hour_bucket_ms, agent_id, model) DO UPDATE SET
			requests = gateway_stats_hourly.requests + excluded.requests,
			successes = gateway_stats_hourly.successes + excluded.successes,
			failures = gateway_stats_hourly.failures + excluded.failures,
			input_tokens = gateway_stats_hourly.input_tokens + excluded.input_tokens,
			output_tokens = gateway_stats_hourly.output_tokens + excluded.output_tokens,
			cache_read_tokens = COALESCE(gateway_stats_hourly.cache_read_tokens, 0) + excluded.cache_read_tokens,
			cache_write_tokens = COALESCE(gateway_stats_hourly.cache_write_tokens, 0) + excluded.cache_write_tokens,
			reasoning_tokens = COALESCE(gateway_stats_hourly.reasoning_tokens, 0) + excluded.reasoning_tokens,
			total_latency_ms = gateway_stats_hourly.total_latency_ms + excluded.total_latency_ms`)
		if _, err := tx.Exec(sb.String(), args...); err != nil {
			return err
		}
	}

	// 3. 分块多行 UPSERT 折叠后的唯一环形延迟槽位（最多 recentLatencyWindowSize 条）
	for start := 0; start < len(recentEntries); start += latencyBatchChunkSize {
		end := min(start+latencyBatchChunkSize, len(recentEntries))
		chunkLen := end - start

		var sb strings.Builder
		sb.Grow(240 + chunkLen*(len(latRowTuple)+1))
		sb.WriteString(`INSERT INTO gateway_recent_latencies (slot, id, timestamp_ms, latency_ms) VALUES `)
		args := make([]any, 0, chunkLen*4)
		for i := start; i < end; i++ {
			if i > start {
				sb.WriteByte(',')
			}
			sb.WriteString(latRowTuple)
			e := recentEntries[i]
			args = append(args, e.slot, e.id, e.timestampMs, e.latencyMs)
		}
		sb.WriteString(` ON CONFLICT (slot) DO UPDATE SET
			id = excluded.id,
			timestamp_ms = excluded.timestamp_ms,
			latency_ms = excluded.latency_ms`)
		if _, err := tx.Exec(sb.String(), args...); err != nil {
			return err
		}
	}

	// 4. 在同一事务内固化新入库记录的 EventID，保证崩溃重启续排绝对幂等
	if hasEventID {
		type dedupEntry struct {
			eventID     string
			timestampMs int64
		}
		dedupEntries := make([]dedupEntry, 0, len(activeRows))
		for i := range activeRows {
			if activeRows[i].EventID != "" {
				dedupEntries = append(dedupEntries, dedupEntry{
					eventID:     activeRows[i].EventID,
					timestampMs: timestamps[i],
				})
			}
		}
		for start := 0; start < len(dedupEntries); start += dedupInsertChunkSize {
			end := min(start+dedupInsertChunkSize, len(dedupEntries))
			chunkLen := end - start
			var sb strings.Builder
			sb.Grow(96 + chunkLen*6)
			sb.WriteString(`INSERT INTO gateway_log_dedup (event_id, timestamp_ms) VALUES `)
			args := make([]any, 0, chunkLen*2)
			for i := start; i < end; i++ {
				if i > start {
					sb.WriteByte(',')
				}
				sb.WriteString(`(?,?)`)
				args = append(args, dedupEntries[i].eventID, dedupEntries[i].timestampMs)
			}
			sb.WriteString(` ON CONFLICT (event_id) DO NOTHING`)
			if _, err := tx.Exec(sb.String(), args...); err != nil {
				return err
			}
		}
	}

	nextSlot := (baseSlot + len(activeRows)) % recentLatencyWindowSize
	if _, err := tx.Exec(`UPDATE gateway_recent_state SET next_slot = ? WHERE id = 1`, nextSlot); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.recentNextSlot = nextSlot
	a.pushRecentLatencyEntriesLocked(recentEntries)
	a.statsDirty.Store(true)
	return nil
}

// ListGatewayLogs 按时间倒序返回最近 limit 条代理网关请求流水
func (a *AnalyticsDB) ListGatewayLogs(limit int) ([]GatewayLogRecord, error) {
	if a == nil {
		return nil, nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 120
	}
	rows, err := a.db.Query(`
		SELECT
			id, timestamp_ms, agent_id, route_mode, source_protocol, target_protocol,
			upstream_name, request_model, upstream_model, status_code, latency_ms,
			input_tokens, output_tokens,
			COALESCE(cache_read_tokens, 0), COALESCE(cache_write_tokens, 0), COALESCE(reasoning_tokens, 0),
			error_msg, COALESCE(response_id,'')
		FROM gateway_request_logs
		ORDER BY timestamp_ms DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []GatewayLogRecord
	for rows.Next() {
		var r GatewayLogRecord
		if err := rows.Scan(
			&r.ID, &r.Timestamp, &r.AgentID, &r.RouteMode, &r.SourceProtocol, &r.TargetProtocol,
			&r.UpstreamName, &r.RequestModel, &r.UpstreamModel, &r.StatusCode, &r.LatencyMs,
			&r.InputTokens, &r.OutputTokens,
			&r.CacheReadTokens, &r.CacheWriteTokens, &r.ReasoningTokens,
			&r.ErrorMsg, &r.ResponseID,
		); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// ListGatewayLogsSince 按时间倒序返回 timestamp_ms >= sinceMs 的代理网关请求流水（供 5h/7d 滚动配额精确计算）
func (a *AnalyticsDB) ListGatewayLogsSince(sinceMs int64, limit int) ([]GatewayLogRecord, error) {
	if a == nil {
		return nil, nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}
	if sinceMs < 0 {
		sinceMs = 0
	}
	if limit <= 0 {
		limit = 50000
	}
	rows, err := a.db.Query(`
		SELECT
			id, timestamp_ms, agent_id, route_mode, source_protocol, target_protocol,
			upstream_name, request_model, upstream_model, status_code, latency_ms,
			input_tokens, output_tokens,
			COALESCE(cache_read_tokens, 0), COALESCE(cache_write_tokens, 0), COALESCE(reasoning_tokens, 0),
			error_msg, COALESCE(response_id,'')
		FROM gateway_request_logs
		WHERE timestamp_ms >= ?
		ORDER BY timestamp_ms DESC, id DESC
		LIMIT ?
	`, sinceMs, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []GatewayLogRecord
	for rows.Next() {
		var r GatewayLogRecord
		if err := rows.Scan(
			&r.ID, &r.Timestamp, &r.AgentID, &r.RouteMode, &r.SourceProtocol, &r.TargetProtocol,
			&r.UpstreamName, &r.RequestModel, &r.UpstreamModel, &r.StatusCode, &r.LatencyMs,
			&r.InputTokens, &r.OutputTokens,
			&r.CacheReadTokens, &r.CacheWriteTokens, &r.ReasoningTokens,
			&r.ErrorMsg, &r.ResponseID,
		); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// GatewayStats 利用小时预聚合表与有界最近窗口分位函数返回全局汇总与 P50/P95 延迟（不扫描全历史流水）
func (a *AnalyticsDB) GatewayStats() (GatewayAnalyticsSummary, error) {
	if a == nil {
		return GatewayAnalyticsSummary{}, nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return GatewayAnalyticsSummary{}, nil
	}
	stats, err := a.queryGatewayStatsLocked()
	if err == nil {
		a.statsCacheMu.Lock()
		a.statsCached = stats
		a.statsCachedAt = time.Now()
		a.statsHasCache = true
		a.statsDirty.Store(false)
		a.statsCacheMu.Unlock()
	}
	return stats, err
}

// GatewayStatsCached 在 maxAge 内优先返回内存缓存，避免高频网关热路径和 4 秒后台轮询频繁争用 DuckDB 单连接
func (a *AnalyticsDB) GatewayStatsCached(maxAge time.Duration) (GatewayAnalyticsSummary, error) {
	if a == nil {
		return GatewayAnalyticsSummary{}, nil
	}
	if maxAge <= 0 {
		maxAge = 2 * time.Second
	}
	a.statsCacheMu.Lock()
	if a.statsHasCache && (!a.statsDirty.Load() || time.Since(a.statsCachedAt) < maxAge) {
		cached := a.statsCached
		a.statsCacheMu.Unlock()
		return cached, nil
	}
	a.statsCacheMu.Unlock()
	return a.GatewayStats()
}

func (a *AnalyticsDB) queryGatewayStatsLocked() (GatewayAnalyticsSummary, error) {
	var stats GatewayAnalyticsSummary
	var totalLatency int64
	err := a.db.QueryRow(`
		SELECT
			COALESCE(SUM(requests), 0),
			COALESCE(SUM(successes), 0),
			COALESCE(SUM(failures), 0),
			COALESCE(SUM(input_tokens), 0),
			COALESCE(SUM(output_tokens), 0),
			COALESCE(SUM(cache_read_tokens), 0),
			COALESCE(SUM(cache_write_tokens), 0),
			COALESCE(SUM(reasoning_tokens), 0),
			COALESCE(SUM(total_latency_ms), 0)
		FROM gateway_stats_hourly
	`).Scan(
		&stats.TotalRequests,
		&stats.SuccessRequests,
		&stats.FailedRequests,
		&stats.TotalInputTokens,
		&stats.TotalOutputTokens,
		&stats.TotalCacheReadTokens,
		&stats.TotalCacheWriteTokens,
		&stats.TotalReasoningTokens,
		&totalLatency,
	)
	if err != nil {
		return stats, err
	}
	if stats.TotalRequests > 0 {
		stats.AvgLatencyMs = float64(totalLatency) / float64(stats.TotalRequests)
		stats.P50LatencyMs, stats.P95LatencyMs, err = a.queryRecentQuantilesLocked()
		if err != nil {
			return stats, err
		}
	}
	return stats, nil
}

func (a *AnalyticsDB) pushRecentLatencyLocked(latMs int64) {
	a.recentLatMu.Lock()
	defer a.recentLatMu.Unlock()
	if !a.recentLatLoaded {
		// 尚未从磁盘环形表冷加载过历史数据：等首次查询统一从 gateway_recent_latencies 加载，避免丢弃重开前的样本
		return
	}
	if len(a.recentLatRing) < recentLatencyWindowSize {
		a.recentLatRing = append(a.recentLatRing, latMs)
	} else {
		a.recentLatRing[a.recentLatIdx] = latMs
		a.recentLatIdx = (a.recentLatIdx + 1) % recentLatencyWindowSize
	}
}

func (a *AnalyticsDB) pushRecentLatencyEntriesLocked(entries []recentLatencyEntry) {
	if len(entries) == 0 {
		return
	}
	a.recentLatMu.Lock()
	defer a.recentLatMu.Unlock()
	if !a.recentLatLoaded {
		return
	}
	if len(entries) >= recentLatencyWindowSize {
		tail := entries[len(entries)-recentLatencyWindowSize:]
		if cap(a.recentLatRing) < recentLatencyWindowSize {
			a.recentLatRing = make([]int64, recentLatencyWindowSize)
		} else {
			a.recentLatRing = a.recentLatRing[:recentLatencyWindowSize]
		}
		for i, e := range tail {
			a.recentLatRing[i] = e.latencyMs
		}
		a.recentLatIdx = 0
		return
	}
	for _, e := range entries {
		if len(a.recentLatRing) < recentLatencyWindowSize {
			a.recentLatRing = append(a.recentLatRing, e.latencyMs)
		} else {
			a.recentLatRing[a.recentLatIdx] = e.latencyMs
			a.recentLatIdx = (a.recentLatIdx + 1) % recentLatencyWindowSize
		}
	}
}

// queryRecentQuantilesLocked 严格通过最多 2000 行的内存环 / gateway_recent_latencies 表计算 P50/P95，
// 完全避免对 gateway_request_logs 执行全历史 SEQ_SCAN。
func (a *AnalyticsDB) queryRecentQuantilesLocked() (float64, float64, error) {
	a.recentLatMu.Lock()
	if a.recentLatLoaded {
		snap := make([]int64, len(a.recentLatRing))
		copy(snap, a.recentLatRing)
		a.recentLatMu.Unlock()
		return computeContQuantile(snap, 0.50), computeContQuantile(snap, 0.95), nil
	}
	a.recentLatMu.Unlock()

	samples := make([]int64, 0, recentLatencyWindowSize)
	rows, err := a.db.Query(`SELECT latency_ms FROM gateway_recent_latencies ORDER BY id ASC`)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var lat int64
		if err := rows.Scan(&lat); err != nil {
			return 0, 0, err
		}
		samples = append(samples, lat)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}

	a.recentLatMu.Lock()
	a.recentLatRing = make([]int64, len(samples))
	copy(a.recentLatRing, samples)
	a.recentLatIdx = 0
	a.recentLatLoaded = true
	a.recentLatMu.Unlock()

	return computeContQuantile(samples, 0.50), computeContQuantile(samples, 0.95), nil
}

func computeContQuantile(samples []int64, q float64) float64 {
	n := len(samples)
	if n == 0 {
		return 0
	}
	cp := make([]int64, n)
	copy(cp, samples)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if n == 1 {
		return float64(cp[0])
	}
	pos := q * float64(n-1)
	lo := int(pos)
	hi := lo + 1
	if hi >= n {
		return float64(cp[n-1])
	}
	frac := pos - float64(lo)
	return float64(cp[lo])*(1-frac) + float64(cp[hi])*frac
}

// GatewayBreakdownByAgent 按 Agent 维度聚合请求量、成功率与 Token 消耗
func (a *AnalyticsDB) GatewayBreakdownByAgent(limit int) ([]DimensionBreakdown, error) {
	return a.gatewayBreakdown("agent_id", limit)
}

// GatewayBreakdownByModel 按模型维度聚合请求量、成功率与 Token 消耗
func (a *AnalyticsDB) GatewayBreakdownByModel(limit int) ([]DimensionBreakdown, error) {
	return a.gatewayBreakdown("model", limit)
}

func (a *AnalyticsDB) gatewayBreakdown(col string, limit int) ([]DimensionBreakdown, error) {
	if a == nil {
		return nil, nil
	}
	if col != "agent_id" && col != "model" {
		return nil, fmt.Errorf("unsupported aggregation dimension: %s", col)
	}
	if limit <= 0 {
		limit = 20
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}
	q := fmt.Sprintf(`
		SELECT
			CASE WHEN %s = '' THEN 'direct' ELSE %s END AS dim_key,
			CAST(SUM(requests) AS BIGINT),
			CAST(SUM(successes) AS BIGINT),
			CAST(SUM(input_tokens) AS BIGINT),
			CAST(SUM(output_tokens) AS BIGINT),
			CAST(COALESCE(SUM(cache_read_tokens), 0) AS BIGINT),
			CAST(COALESCE(SUM(cache_write_tokens), 0) AS BIGINT),
			CAST(COALESCE(SUM(reasoning_tokens), 0) AS BIGINT),
			CASE WHEN SUM(requests) > 0 THEN CAST(SUM(total_latency_ms) AS DOUBLE) / CAST(SUM(requests) AS DOUBLE) ELSE 0 END
		FROM gateway_stats_hourly
		GROUP BY dim_key
		ORDER BY SUM(input_tokens) + SUM(output_tokens) DESC, SUM(requests) DESC
		LIMIT ?
	`, col, col)
	rows, err := a.db.Query(q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DimensionBreakdown
	for rows.Next() {
		var d DimensionBreakdown
		if err := rows.Scan(
			&d.Key, &d.Requests, &d.Successes, &d.InputTokens, &d.OutputTokens,
			&d.CacheReadTokens, &d.CacheWriteTokens, &d.ReasoningTokens, &d.AvgLatencyMs,
		); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GatewayHourlySeries 返回最近 hours 小时的小时级聚合趋势
func (a *AnalyticsDB) GatewayHourlySeries(hours int) ([]HourlyBucket, error) {
	if a == nil {
		return nil, nil
	}
	if hours <= 0 {
		hours = 24
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}
	sinceMs := time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	rows, err := a.db.Query(`
		SELECT
			hour_bucket_ms,
			CAST(SUM(requests) AS BIGINT),
			CAST(SUM(successes) AS BIGINT),
			CAST(SUM(failures) AS BIGINT),
			CAST(SUM(input_tokens) AS BIGINT),
			CAST(SUM(output_tokens) AS BIGINT),
			CAST(COALESCE(SUM(cache_read_tokens), 0) AS BIGINT),
			CAST(COALESCE(SUM(cache_write_tokens), 0) AS BIGINT),
			CAST(COALESCE(SUM(reasoning_tokens), 0) AS BIGINT),
			CASE WHEN SUM(requests) > 0 THEN CAST(SUM(total_latency_ms) AS DOUBLE) / CAST(SUM(requests) AS DOUBLE) ELSE 0 END
		FROM gateway_stats_hourly
		WHERE hour_bucket_ms >= ?
		GROUP BY hour_bucket_ms
		ORDER BY hour_bucket_ms ASC
	`, sinceMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []HourlyBucket
	for rows.Next() {
		var b HourlyBucket
		if err := rows.Scan(
			&b.HourBucketMs, &b.Requests, &b.Successes, &b.Failures, &b.InputTokens, &b.OutputTokens,
			&b.CacheReadTokens, &b.CacheWriteTokens, &b.ReasoningTokens, &b.AvgLatencyMs,
		); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GatewayCostHourlyAgg 从小时预聚合表返回全量（sinceMs <= 0）或指定时间之后按 (hour_bucket_ms, agent_id, model) 分组的完整账本聚合桶，
// 无固定行数 LIMIT 截断，且在冷数据归档至 Parquet 清理热表后依然完整保留全部历史统计。
func (a *AnalyticsDB) GatewayCostHourlyAgg(sinceMs int64) ([]GatewayCostBucket, error) {
	if a == nil {
		return nil, nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}

	const baseSelect = `
		SELECT
			hour_bucket_ms,
			agent_id,
			model,
			CAST(requests AS BIGINT),
			CAST(successes AS BIGINT),
			CAST(failures AS BIGINT),
			CAST(input_tokens AS BIGINT),
			CAST(output_tokens AS BIGINT),
			CAST(COALESCE(cache_read_tokens, 0) AS BIGINT),
			CAST(COALESCE(cache_write_tokens, 0) AS BIGINT),
			CAST(COALESCE(reasoning_tokens, 0) AS BIGINT)
		FROM gateway_stats_hourly
	`
	const billableFilter = `(input_tokens > 0 OR output_tokens > 0 OR COALESCE(cache_read_tokens, 0) > 0 OR COALESCE(cache_write_tokens, 0) > 0 OR COALESCE(reasoning_tokens, 0) > 0 OR successes > 0)`

	var (
		rows *sql.Rows
		err  error
	)
	if sinceMs > 0 {
		sinceBucket := (sinceMs / 3600000) * 3600000
		rows, err = a.db.Query(
			baseSelect+` WHERE hour_bucket_ms >= ? AND `+billableFilter+` ORDER BY hour_bucket_ms ASC, agent_id ASC, model ASC`,
			sinceBucket,
		)
	} else {
		rows, err = a.db.Query(
			baseSelect + ` WHERE ` + billableFilter + ` ORDER BY hour_bucket_ms ASC, agent_id ASC, model ASC`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []GatewayCostBucket
	for rows.Next() {
		var b GatewayCostBucket
		if err := rows.Scan(
			&b.HourBucketMs, &b.AgentID, &b.Model,
			&b.Requests, &b.Successes, &b.Failures,
			&b.InputTokens, &b.OutputTokens,
			&b.CacheReadTokens, &b.CacheWriteTokens, &b.ReasoningTokens,
		); err != nil {
			return nil, err
		}
		if b.Successes > 0 {
			b.Calls = b.Successes
		} else {
			b.Calls = b.Requests
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GatewayEarliestTimestampsSince 返回 timestamp_ms >= sinceMs 以来每个 agent_id 最早一条有效计费请求的毫秒时间戳。
// 使用全表 SQL MIN 聚合，不受明细查询条数 LIMIT 截断影响，供 7 日滚动配额窗口精准计算 ResetAt。
func (a *AnalyticsDB) GatewayEarliestTimestampsSince(sinceMs int64) (map[string]int64, error) {
	if a == nil {
		return nil, nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}
	if sinceMs < 0 {
		sinceMs = 0
	}
	rows, err := a.db.Query(`
		SELECT agent_id, CAST(MIN(timestamp_ms) AS BIGINT)
		FROM gateway_request_logs
		WHERE timestamp_ms >= ?
		  AND (
			input_tokens > 0 OR output_tokens > 0
			OR COALESCE(cache_read_tokens, 0) > 0
			OR COALESCE(cache_write_tokens, 0) > 0
			OR COALESCE(reasoning_tokens, 0) > 0
			OR (status_code > 0 AND status_code < 400)
		  )
		GROUP BY agent_id
	`, sinceMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]int64)
	for rows.Next() {
		var agentID string
		var earliestMs int64
		if err := rows.Scan(&agentID, &earliestMs); err != nil {
			return nil, err
		}
		if earliestMs > 0 {
			out[agentID] = earliestMs
		}
	}
	return out, rows.Err()
}

// AppendSSHMetric 写入一条远端 SSH 主机监控时序点
func (a *AnalyticsDB) AppendSSHMetric(m SSHMetricRecord) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return nil
	}
	if m.TimestampMs <= 0 {
		m.TimestampMs = time.Now().UnixMilli()
	}
	_, err := a.db.Exec(`
		INSERT INTO ssh_host_metrics (
			timestamp_ms, host_id, cpu_pct, mem_used_mb, mem_total_mb, load1, disk_pct
		) VALUES (?, ?, ?, ?, ?, ?, ?)
	`, m.TimestampMs, m.HostID, m.CPUPercent, m.MemUsedMB, m.MemTotalMB, m.Load1, m.DiskPercent)
	return err
}

// ListSSHMetrics 按时间倒序读取指定 SSH 主机最近的监控采样点
func (a *AnalyticsDB) ListSSHMetrics(hostID string, limit int) ([]SSHMetricRecord, error) {
	if a == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 60
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}
	rows, err := a.db.Query(`
		SELECT timestamp_ms, host_id, cpu_pct, mem_used_mb, mem_total_mb, load1, disk_pct
		FROM ssh_host_metrics
		WHERE host_id = ?
		ORDER BY timestamp_ms DESC
		LIMIT ?
	`, hostID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SSHMetricRecord
	for rows.Next() {
		var m SSHMetricRecord
		if err := rows.Scan(&m.TimestampMs, &m.HostID, &m.CPUPercent, &m.MemUsedMB, &m.MemTotalMB, &m.Load1, &m.DiskPercent); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ArchiveColdDataToParquet 将早于 olderThanDays 天的流水与监控数据以 ZSTD Parquet 归档并清理热表
func (a *AnalyticsDB) ArchiveColdDataToParquet(olderThanDays int) (ArchiveResult, error) {
	var res ArchiveResult
	if a == nil || a.archiveDir == "" {
		return res, nil
	}
	if olderThanDays < 0 {
		olderThanDays = 30
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return res, fmt.Errorf("DuckDB analytics database is closed")
	}
	if err := os.MkdirAll(a.archiveDir, 0o755); err != nil {
		return res, err
	}

	cutoffMs := time.Now().Add(-time.Duration(olderThanDays) * 24 * time.Hour).UnixMilli()
	stamp := time.Now().UTC().Format("20060102_150405")

	var gwCnt int64
	_ = a.db.QueryRow(`SELECT COUNT(*) FROM gateway_request_logs WHERE timestamp_ms <= ?`, cutoffMs).Scan(&gwCnt)
	if gwCnt > 0 {
		outPath := filepath.Join(a.archiveDir, fmt.Sprintf("gateway_logs_%s.parquet", stamp))
		quoted := escapeDuckPath(outPath)
		copySQL := fmt.Sprintf(
			`COPY (SELECT * FROM gateway_request_logs WHERE timestamp_ms <= %d ORDER BY timestamp_ms ASC) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD)`,
			cutoffMs, quoted,
		)
		if _, err := a.db.Exec(copySQL); err != nil {
			return res, fmt.Errorf("failed to archive gateway logs to Parquet: %w", err)
		}
		if _, err := a.db.Exec(`DELETE FROM gateway_request_logs WHERE timestamp_ms <= ?`, cutoffMs); err != nil {
			return res, err
		}
		res.GatewayRowsArchived = gwCnt
		res.Files = append(res.Files, outPath)
	}

	// A replay can predate the retention window. Keep exact IDs without the
	// timestamp after archiving, so a lost queue ACK cannot bill a second time.
	dedupCutoffMs := cutoffMs
	recentDedupGuardMs := time.Now().Add(-24 * time.Hour).UnixMilli()
	if dedupCutoffMs > recentDedupGuardMs {
		dedupCutoffMs = recentDedupGuardMs
	}
	tx, err := a.db.Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO gateway_archived_event_ids (event_id)
		SELECT event_id FROM gateway_log_dedup WHERE timestamp_ms <= ? ON CONFLICT DO NOTHING`, dedupCutoffMs); err != nil {
		return res, err
	}
	if _, err := tx.Exec(`DELETE FROM gateway_log_dedup WHERE timestamp_ms <= ?`, dedupCutoffMs); err != nil {
		return res, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}

	var sshCnt int64
	_ = a.db.QueryRow(`SELECT COUNT(*) FROM ssh_host_metrics WHERE timestamp_ms <= ?`, cutoffMs).Scan(&sshCnt)
	if sshCnt > 0 {
		outPath := filepath.Join(a.archiveDir, fmt.Sprintf("ssh_metrics_%s.parquet", stamp))
		quoted := escapeDuckPath(outPath)
		copySQL := fmt.Sprintf(
			`COPY (SELECT * FROM ssh_host_metrics WHERE timestamp_ms <= %d ORDER BY timestamp_ms ASC) TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD)`,
			cutoffMs, quoted,
		)
		if _, err := a.db.Exec(copySQL); err != nil {
			return res, fmt.Errorf("failed to archive SSH metrics to Parquet: %w", err)
		}
		if _, err := a.db.Exec(`DELETE FROM ssh_host_metrics WHERE timestamp_ms <= ?`, cutoffMs); err != nil {
			return res, err
		}
		res.SSHRowsArchived = sshCnt
		res.Files = append(res.Files, outPath)
	}

	if res.GatewayRowsArchived > 0 || res.SSHRowsArchived > 0 {
		_, _ = a.db.Exec(`CHECKPOINT;`)
	}
	return res, nil
}

// CountArchivedParquetRows 统计归档目录中已落盘的 Parquet 文件总行数
func (a *AnalyticsDB) CountArchivedParquetRows(prefix string) (int64, error) {
	if a == nil || a.archiveDir == "" {
		return 0, nil
	}
	matches, err := filepath.Glob(filepath.Join(a.archiveDir, prefix+"*.parquet"))
	if err != nil || len(matches) == 0 {
		return 0, err
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return 0, nil
	}
	globExpr := escapeDuckPath(filepath.Join(a.archiveDir, prefix+"*.parquet"))
	var cnt int64
	if err := a.db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM read_parquet('%s')`, globExpr)).Scan(&cnt); err != nil {
		return 0, err
	}
	return cnt, nil
}

// Checkpoint 主动刷盘并压缩 DuckDB WAL
func (a *AnalyticsDB) Checkpoint() error {
	if a == nil || a.path == ":memory:" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return nil
	}
	_, err := a.db.Exec(`CHECKPOINT;`)
	return err
}

// WithQuiescedFile 在写锁保护下执行 CHECKPOINT 并临时关闭 DuckDB 连接释放 Windows 独占文件锁，
// 供 fn 安全一致地读取/复制主库与 WAL 文件，执行完毕后立即无缝重连。
func (a *AnalyticsDB) WithQuiescedFile(fn func() error) error {
	if a == nil || a.path == "" || a.path == ":memory:" {
		return fn()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return fmt.Errorf("DuckDB analytics database is closed")
	}
	if a.db != nil {
		_, _ = a.db.Exec(`CHECKPOINT;`)
		if err := a.db.Close(); err != nil {
			return fmt.Errorf("failed to close DuckDB for online backup: %w", err)
		}
		a.db = nil
	}

	reopen := func() error {
		if !hasSQLDriver("duckdb") {
			return fmt.Errorf("failed to reopen DuckDB after online backup: sql driver \"duckdb\" is not registered")
		}
		db, err := sql.Open("duckdb", a.path)
		if err != nil {
			return fmt.Errorf("failed to reopen DuckDB after online backup: %w", err)
		}
		db.SetMaxOpenConns(1)
		a.db = db
		return nil
	}

	fnErr := fn()
	reopenErr := reopen()
	if fnErr != nil {
		return fnErr
	}
	return reopenErr
}

// DiskBytes 返回 DuckDB 主文件与归档 Parquet 目录总占用字节数
func (a *AnalyticsDB) DiskBytes() int64 {
	if a == nil {
		return 0
	}
	var total int64
	if a.path != "" && a.path != ":memory:" {
		for _, suffix := range []string{"", ".wal"} {
			if info, err := os.Stat(a.path + suffix); err == nil {
				total += info.Size()
			}
		}
	}
	if a.archiveDir != "" {
		total += dirSizeBytes(a.archiveDir)
	}
	return total
}

// Close 刷盘并关闭 DuckDB 分析库
func (a *AnalyticsDB) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	if a.db != nil {
		if a.path != ":memory:" {
			_, _ = a.db.Exec(`CHECKPOINT;`)
		}
		return a.db.Close()
	}
	return nil
}

func escapeDuckPath(p string) string {
	return strings.ReplaceAll(filepath.ToSlash(p), "'", "''")
}
