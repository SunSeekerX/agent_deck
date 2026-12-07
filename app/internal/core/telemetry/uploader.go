package telemetry

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agent_deck/internal/core/config"
)

// UploadPendingBatch 将本地待上传事件队列以 gzip JSON 批量推送至配置的分析服务端；
// 仅在收到 2xx 响应后才原子裁剪已确认上传的队首事件，失败时完整保留等待下次重试。
func (c *Collector) UploadPendingBatch(ctx context.Context, cfg UploadConfig, client *http.Client) (UploadResult, error) {
	if c == nil {
		return UploadResult{Skipped: true, Message: "collector not initialized"}, nil
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return UploadResult{Skipped: true, Message: "upload endpoint is empty"}, fmt.Errorf("upload endpoint is empty")
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return UploadResult{}, fmt.Errorf("invalid upload endpoint: must be http:// or https://")
	}

	c.Flush()
	if c.dir == "" {
		return UploadResult{Skipped: true, Message: "in-memory demo mode"}, nil
	}

	pendingPath := filepath.Join(c.dir, pendingFileName)
	c.pendingMu.Lock()
	lines, err := readJSONLLines(pendingPath)
	c.pendingMu.Unlock()
	if err != nil {
		return UploadResult{}, err
	}
	batchSize := cfg.BatchSize
	if batchSize <= 0 || batchSize > 1000 {
		batchSize = DefaultBatchSize
	}

	take := len(lines)
	if take > batchSize {
		take = batchSize
	}
	uploadedLines := append([]string(nil), lines[:take]...)
	events := make([]Event, 0, take)
	for i := 0; i < take; i++ {
		var ev Event
		if json.Unmarshal([]byte(uploadedLines[i]), &ev) == nil && ev.TargetID != "" {
			events = append(events, ev)
		}
	}
	snap := c.Snapshot()
	if len(events) == 0 && len(snap.Features) == 0 {
		return UploadResult{Uploaded: 0, Remaining: 0, Skipped: true, Message: "no events pending"}, nil
	}

	// 附带 Top 50 热力汇总，方便轻量服务端免全量重建即可出图
	topSummary := snap.Features
	if len(topSummary) > 50 {
		topSummary = topSummary[:50]
	}
	payload := UploadBatchPayload{
		SchemaVersion:  SchemaVersion,
		AppVersion:     firstNonEmpty(c.appVersion, "dev"),
		InstallID:      snap.InstallID,
		UserRole:       snap.UserRole,
		Platform:       runtime.GOOS + "/" + runtime.GOARCH,
		SentAt:         time.Now().UTC(),
		Events:         events,
		Summary:        topSummary,
		ModuleDwellSec: snap.ModuleDwellSec,
	}

	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return UploadResult{}, err
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	if _, err := gz.Write(rawJSON); err != nil {
		_ = gz.Close()
		return UploadResult{}, err
	}
	if err := gz.Close(); err != nil {
		return UploadResult{}, err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &gzBuf)
	if err != nil {
		return UploadResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("X-AgentDeck-Schema", SchemaVersion)
	req.Header.Set("User-Agent", "AgentDeck/"+firstNonEmpty(c.appVersion, "dev"))
	if tok := strings.TrimSpace(cfg.AuthToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		c.recordUploadOutcome(0, err.Error())
		return UploadResult{Remaining: len(lines)}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16*1024))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("server returned HTTP %d", resp.StatusCode)
		c.recordUploadOutcome(0, msg)
		return UploadResult{Remaining: len(lines), Status: resp.StatusCode}, fmt.Errorf("%s", msg)
	}

	// 2xx 确认后先冲刷上传期间可能新入队的内存事件，再在锁内重读最新磁盘队列并只移除本次已上传条目（绝不覆盖/丢失在途新事件）
	c.Flush()
	c.pendingMu.Lock()
	curLines, rerr := readJSONLLines(pendingPath)
	if rerr != nil {
		c.pendingMu.Unlock()
		return UploadResult{Uploaded: len(events), Remaining: len(lines), Status: resp.StatusCode}, rerr
	}
	remaining := removeUploadedPendingLines(curLines, uploadedLines)
	if len(remaining) == 0 {
		_ = os.Remove(pendingPath)
	} else {
		var buf strings.Builder
		for _, l := range remaining {
			buf.WriteString(l)
			buf.WriteByte('\n')
		}
		if werr := appcfg.AtomicWriteFile(pendingPath, []byte(buf.String()), 0o600); werr != nil {
			c.pendingMu.Unlock()
			return UploadResult{Uploaded: len(events), Remaining: len(curLines), Status: resp.StatusCode}, werr
		}
	}
	c.mu.Lock()
	c.pendingCount = len(remaining)
	c.version.Add(1)
	c.mu.Unlock()
	c.pendingMu.Unlock()
	c.recordUploadOutcome(len(events), "")

	return UploadResult{
		Uploaded:  len(events),
		Remaining: len(remaining),
		Status:    resp.StatusCode,
	}, nil
}

// removeUploadedPendingLines 从最新磁盘队列中精确剔除本次已成功上传的条目，完整保留上传期间后台新增的事件
func removeUploadedPendingLines(current, uploaded []string) []string {
	if len(uploaded) == 0 || len(current) == 0 {
		return current
	}
	// 快速路径：队首前缀完全一致（常规追加场景 O(take)）
	if len(current) >= len(uploaded) {
		prefixMatch := true
		for i := range uploaded {
			if current[i] != uploaded[i] {
				prefixMatch = false
				break
			}
		}
		if prefixMatch {
			return current[len(uploaded):]
		}
	}
	// 兜底路径（例如上传期间触发过队首上限裁剪）：按行频次精确扣除已上传条目，保留其余全部未上传行顺序
	counts := make(map[string]int, len(uploaded))
	for _, l := range uploaded {
		counts[l]++
	}
	out := make([]string, 0, len(current))
	for _, l := range current {
		if n := counts[l]; n > 0 {
			counts[l] = n - 1
			continue
		}
		out = append(out, l)
	}
	return out
}

func (c *Collector) recordUploadOutcome(count int, errMsg string) {
	c.mu.Lock()
	c.lastUploadAt = time.Now().UTC()
	c.lastUploadErr = errMsg
	if errMsg == "" {
		c.lastUploadCount = count
	}
	c.version.Add(1)
	c.mu.Unlock()
}
