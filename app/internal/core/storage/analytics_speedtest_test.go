package storage

import (
	"testing"
	"time"
)

func TestAnalyticsSpeedTestRecordsCRUD(t *testing.T) {
	t.Parallel()
	db, err := OpenAnalyticsDB(":memory:", "")
	if err != nil {
		t.Fatalf("OpenAnalyticsDB failed: %v", err)
	}
	defer db.Close()

	now := time.Now().UnixMilli()
	id1, err := db.AppendSpeedTestRecord(SpeedTestRecord{
		TimestampMs:     now - 2000,
		NodeID:          "cloudflare",
		NodeName:        "Cloudflare 全球边缘",
		NodeRegion:      "全球 / 代理首选",
		ProxyMode:       "direct",
		Preset:          "standard",
		PingMs:          142.5,
		MinPingMs:       128.0,
		JitterMs:        11.4,
		DownloadMbps:    88.6,
		PeakDownMbps:    112.4,
		UploadMbps:      34.2,
		PeakUpMbps:      41.0,
		DownloadedBytes: 66 * 1024 * 1024,
		UploadedBytes:   22 * 1024 * 1024,
		ServerEdge:      "LAX",
		DualGroupID:     "dual-1",
	})
	if err != nil || id1 <= 0 {
		t.Fatalf("append #1 failed: id=%d err=%v", id1, err)
	}

	id2, err := db.AppendSpeedTestRecord(SpeedTestRecord{
		TimestampMs:     now,
		NodeID:          "cloudflare",
		NodeName:        "Cloudflare 全球边缘",
		NodeRegion:      "全球 / 代理首选",
		ProxyMode:       "auto",
		EffectiveProxy:  "http://127.0.0.1:7897",
		Preset:          "standard",
		PingMs:          48.2,
		MinPingMs:       44.1,
		JitterMs:        3.1,
		DownloadMbps:    326.8,
		PeakDownMbps:    380.2,
		UploadMbps:      118.4,
		PeakUpMbps:      134.9,
		DownloadedBytes: 185 * 1024 * 1024,
		UploadedBytes:   64 * 1024 * 1024,
		ServerEdge:      "HKG",
		DualGroupID:     "dual-1",
	})
	if err != nil || id2 <= id1 {
		t.Fatalf("append #2 failed: id=%d err=%v", id2, err)
	}

	list, err := db.ListSpeedTestRecords(10)
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 records, got %d err=%v", len(list), err)
	}
	if list[0].ID != id2 || list[0].ServerEdge != "HKG" || list[0].DualGroupID != "dual-1" {
		t.Fatalf("expected latest record first, got %+v", list[0])
	}

	if err := db.DeleteSpeedTestRecord(id1); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	list2, err := db.ListSpeedTestRecords(10)
	if err != nil || len(list2) != 1 || list2[0].ID != id2 {
		t.Fatalf("expected 1 record after delete, got %+v err=%v", list2, err)
	}

	if err := db.ClearSpeedTestRecords(); err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	list3, err := db.ListSpeedTestRecords(10)
	if err != nil || len(list3) != 0 {
		t.Fatalf("expected 0 records after clear, got %d err=%v", len(list3), err)
	}
}
