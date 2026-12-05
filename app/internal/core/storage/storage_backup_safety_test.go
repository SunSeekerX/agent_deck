package storage

import (
	"math"
	"path/filepath"
	"testing"
)

func TestAudit4LegacyLatencyWindowMigratesInOrder(t *testing.T) {
	for _, legacy := range []string{"unseeded", "reversed_slots"} {
		t.Run(legacy, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "metrics.duckdb")
			a, err := OpenAnalyticsDB(path, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Close() })
			if _, err = a.db.Exec(`INSERT INTO gateway_request_logs(timestamp_ms,latency_ms)
    SELECT i,CASE WHEN i<=100 THEN 10000 ELSE 0 END FROM range(1,2001) t(i)`); err != nil {
				t.Fatal(err)
			}
			if _, err = a.db.Exec(`INSERT INTO gateway_stats_hourly(hour_bucket_ms,agent_id,model,requests,successes,failures,input_tokens,output_tokens,total_latency_ms)
    VALUES(0,'','',2000,2000,0,0,0,1000000)`); err != nil {
				t.Fatal(err)
			}
			if legacy == "reversed_slots" {
				if _, err = a.db.Exec(`INSERT INTO gateway_recent_latencies SELECT 2000-id,id,timestamp_ms,latency_ms FROM gateway_request_logs`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = a.db.Exec(`DROP TABLE gateway_recent_state`); err != nil {
				t.Fatal(err)
			}
			if err = a.Close(); err != nil {
				t.Fatal(err)
			}
			a, err = OpenAnalyticsDB(path, "")
			if err != nil {
				t.Fatal(err)
			}
			first, err := a.GatewayStats()
			if err != nil || math.Abs(first.P95LatencyMs-500) > 0.001 {
				t.Fatalf("legacy seed failed: %+v %v", first, err)
			}
			if err = a.AppendGatewayLog(GatewayLogRecord{Timestamp: 2001, LatencyMs: 0, StatusCode: 200}); err != nil {
				t.Fatal(err)
			}
			assertAudit4Window(t, a, 2, 2000)
			fresh, err := a.GatewayStats()
			if err != nil || fresh.P95LatencyMs != 0 {
				t.Fatalf("newest samples evicted: %+v %v", fresh, err)
			}
			if err = a.Close(); err != nil {
				t.Fatal(err)
			}
			a, err = OpenAnalyticsDB(path, "")
			if err != nil {
				t.Fatal(err)
			}
			// 回滚消耗序列号也不能跳过应被淘汰的最旧成功记录。
			tx, err := a.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(`INSERT INTO gateway_request_logs(timestamp_ms,latency_ms) VALUES(2002,99999)`); err != nil {
				t.Fatal(err)
			}
			if err = tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err = a.AppendGatewayLog(GatewayLogRecord{Timestamp: 2003, LatencyMs: 0, StatusCode: 200}); err != nil {
				t.Fatal(err)
			}
			assertAudit4Window(t, a, 3, 2000)
			after, err := a.GatewayStats()
			if err != nil || after.P95LatencyMs != 0 {
				t.Fatalf("reopened cursor incorrect: %+v %v", after, err)
			}
		})
	}
}

func assertAudit4Window(t *testing.T, a *AnalyticsDB, minimumID, count int) {
	t.Helper()
	var minID, gotCount int
	if err := a.db.QueryRow(`SELECT MIN(id), COUNT(*) FROM gateway_recent_latencies`).Scan(&minID, &gotCount); err != nil {
		t.Fatal(err)
	}
	if minID != minimumID || gotCount != count {
		t.Fatalf("window min=%d count=%d, want %d/%d", minID, gotCount, minimumID, count)
	}
	var mismatch int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM (
  (SELECT id FROM gateway_recent_latencies EXCEPT SELECT id FROM (SELECT id FROM gateway_request_logs ORDER BY id DESC LIMIT 2000))
  UNION ALL
  (SELECT id FROM (SELECT id FROM gateway_request_logs ORDER BY id DESC LIMIT 2000) EXCEPT SELECT id FROM gateway_recent_latencies)
 ) differences`).Scan(&mismatch); err != nil {
		t.Fatal(err)
	}
	if mismatch != 0 {
		t.Fatalf("recent window differs from latest successful requests: %d", mismatch)
	}
}
