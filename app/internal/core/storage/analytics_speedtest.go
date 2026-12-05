package storage

import (
	"fmt"
	"time"
)

// SpeedTestRecord 描述写入 DuckDB 分析层的单次网络带宽测速历史记录
type SpeedTestRecord struct {
	ID              int64
	TimestampMs     int64
	NodeID          string
	NodeName        string
	NodeRegion      string
	ProxyMode       string // auto | direct | custom
	EffectiveProxy  string
	Preset          string // light | standard | high
	PingMs          float64
	MinPingMs       float64
	JitterMs        float64
	DownloadMbps    float64
	PeakDownMbps    float64
	UploadMbps      float64
	PeakUpMbps      float64
	DownloadedBytes int64
	UploadedBytes   int64
	ServerEdge      string
	ClientIP        string
	DualGroupID     string // 非空表示属于一次「直连 vs 代理」双测对比组
	ErrorMsg        string
}

// AppendSpeedTestRecord 写入单条网络带宽测速记录并返回自增主键 ID
func (a *AnalyticsDB) AppendSpeedTestRecord(rec SpeedTestRecord) (int64, error) {
	if a == nil {
		return 0, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return 0, fmt.Errorf("DuckDB analytics database is closed")
	}
	if rec.TimestampMs <= 0 {
		rec.TimestampMs = time.Now().UnixMilli()
	}
	if rec.Preset == "" {
		rec.Preset = "standard"
	}

	var id int64
	err := a.db.QueryRow(`
		INSERT INTO network_speed_records (
			timestamp_ms, node_id, node_name, node_region, proxy_mode, effective_proxy,
			preset, ping_ms, min_ping_ms, jitter_ms, download_mbps, peak_down_mbps,
			upload_mbps, peak_up_mbps, downloaded_bytes, uploaded_bytes,
			server_edge, client_ip, dual_group_id, error_msg
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id
	`,
		rec.TimestampMs, rec.NodeID, rec.NodeName, rec.NodeRegion, rec.ProxyMode, rec.EffectiveProxy,
		rec.Preset, rec.PingMs, rec.MinPingMs, rec.JitterMs, rec.DownloadMbps, rec.PeakDownMbps,
		rec.UploadMbps, rec.PeakUpMbps, rec.DownloadedBytes, rec.UploadedBytes,
		rec.ServerEdge, rec.ClientIP, rec.DualGroupID, rec.ErrorMsg,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("failed to write speed test record: %w", err)
	}
	return id, nil
}

// ListSpeedTestRecords 按最新在前读取历史带宽测速记录
func (a *AnalyticsDB) ListSpeedTestRecords(limit int) ([]SpeedTestRecord, error) {
	if a == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.closed || a.db == nil {
		return nil, nil
	}

	rows, err := a.db.Query(`
		SELECT
			id, timestamp_ms, node_id, node_name, node_region, proxy_mode, effective_proxy,
			preset, ping_ms, min_ping_ms, jitter_ms, download_mbps, peak_down_mbps,
			upload_mbps, peak_up_mbps, downloaded_bytes, uploaded_bytes,
			server_edge, client_ip, dual_group_id, error_msg
		FROM network_speed_records
		ORDER BY timestamp_ms DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query speed test history: %w", err)
	}
	defer rows.Close()

	out := make([]SpeedTestRecord, 0, limit)
	for rows.Next() {
		var r SpeedTestRecord
		if err := rows.Scan(
			&r.ID, &r.TimestampMs, &r.NodeID, &r.NodeName, &r.NodeRegion, &r.ProxyMode, &r.EffectiveProxy,
			&r.Preset, &r.PingMs, &r.MinPingMs, &r.JitterMs, &r.DownloadMbps, &r.PeakDownMbps,
			&r.UploadMbps, &r.PeakUpMbps, &r.DownloadedBytes, &r.UploadedBytes,
			&r.ServerEdge, &r.ClientIP, &r.DualGroupID, &r.ErrorMsg,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteSpeedTestRecord 删除单条历史测速记录
func (a *AnalyticsDB) DeleteSpeedTestRecord(id int64) error {
	if a == nil || id <= 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return fmt.Errorf("DuckDB analytics database is closed")
	}
	_, err := a.db.Exec(`DELETE FROM network_speed_records WHERE id = ?`, id)
	return err
}

// ClearSpeedTestRecords 清空全部历史测速记录
func (a *AnalyticsDB) ClearSpeedTestRecords() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.db == nil {
		return fmt.Errorf("DuckDB analytics database is closed")
	}
	_, err := a.db.Exec(`DELETE FROM network_speed_records`)
	return err
}
