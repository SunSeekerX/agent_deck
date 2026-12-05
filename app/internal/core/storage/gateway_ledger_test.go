package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestGatewayLedgerExactWindowsAndArchivedReceipts(t *testing.T) {
	a, err := OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	now := time.Date(2026, 12, 5, 12, 37, 25, 123000000, time.FixedZone("half-hour", 5*3600+1800))
	cut := now.Add(-5 * time.Hour)
	rows := []GatewayLogRecord{
		{ResponseID: "resp_old", Timestamp: now.AddDate(0, 0, -40).UnixMilli(), AgentID: "codex", RequestModel: "alias", UpstreamModel: "gpt-5.4", StatusCode: 200, InputTokens: 400},
		{Timestamp: cut.Add(-time.Millisecond).UnixMilli(), AgentID: "codex", UpstreamModel: "gpt-5.4", StatusCode: 200, InputTokens: 900},
		{ResponseID: "resp_edge", Timestamp: cut.UnixMilli(), AgentID: "codex", UpstreamModel: "gpt-5.4", StatusCode: 200, InputTokens: 100, OutputTokens: 20},
		{Timestamp: now.Add(-7*24*time.Hour - time.Millisecond).UnixMilli(), AgentID: "codex", UpstreamModel: "gpt-5.4", StatusCode: 200, InputTokens: 999},
		{Timestamp: now.Add(-7 * 24 * time.Hour).UnixMilli(), AgentID: "codex", UpstreamModel: "gpt-5.4", StatusCode: 200, InputTokens: 200},
		{Timestamp: now.Add(time.Millisecond).UnixMilli(), AgentID: "codex", UpstreamModel: "gpt-5.4", StatusCode: 200, InputTokens: 888},
		{Timestamp: cut.UnixMilli(), AgentID: "codex", UpstreamModel: "gpt-5.4", StatusCode: 429},
	}
	if err := a.AppendGatewayLogsBatch(rows); err != nil {
		t.Fatal(err)
	}
	// A legacy archive has no response_id; include a hot/archive overlap to exercise deduplication.
	legacy := escapeDuckPath(filepath.Join(a.archiveDir, "gateway_logs_legacy.parquet"))
	if _, err := a.db.Exec(fmt.Sprintf(`COPY (SELECT * EXCLUDE(response_id) FROM gateway_request_logs WHERE id=2) TO '%s' (FORMAT PARQUET)`, legacy)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ArchiveColdDataToParquet(0); err != nil {
		t.Fatal(err)
	}
	s, err := a.ReadGatewayLedger(context.Background(), []string{"resp_old", "resp_edge"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Receipts) != 2 {
		t.Fatalf("archive receipts=%+v", s.Receipts)
	}
	byKind := map[string]GatewayUsageWindow{}
	for _, w := range s.Windows {
		byKind[w.Kind] = w
	}
	if w := byKind["5h"]; w.InputTokens != 100 || w.OutputTokens != 20 || w.Calls != 1 || w.EarliestMs != cut.UnixMilli() {
		t.Fatalf("5h boundary: %+v", w)
	}
	if w := byKind["7d"]; w.InputTokens != 1200 || w.OutputTokens != 20 || w.Calls != 3 || w.EarliestMs != now.Add(-7*24*time.Hour).UnixMilli() {
		t.Fatalf("7d boundary: %+v", w)
	}
	if w := byKind["today"]; w.InputTokens != 1000 || w.Calls != 2 {
		t.Fatalf("local date boundary: %+v", w)
	}
}

func TestGatewayLedgerWindowHasNoRowLimit(t *testing.T) {
	a, err := OpenAnalyticsDB(":memory:", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	now := time.Now()
	at := now.Add(-time.Hour).UnixMilli()
	// Set based insertion makes this large-cardinality regression bounded and independent of per-row fsync.
	_, err = a.db.Exec(`INSERT INTO gateway_request_logs (timestamp_ms,agent_id,route_mode,source_protocol,target_protocol,upstream_name,request_model,upstream_model,status_code,latency_ms,input_tokens,output_tokens,error_msg) SELECT ?, 'codex','','','','','gpt-5.4','gpt-5.4',200,1,100,20,'' FROM range(50001)`, at)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.ReadGatewayLedger(context.Background(), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"5h", "7d"} {
		found := false
		for _, w := range s.Windows {
			if w.Kind == kind {
				found = true
				if w.Calls != 50001 || w.InputTokens != 5000100 || w.OutputTokens != 1000020 || w.EarliestMs != at {
					t.Fatalf("%s truncated: %+v", kind, w)
				}
			}
		}
		if !found {
			t.Fatalf("missing %s", kind)
		}
	}
}
