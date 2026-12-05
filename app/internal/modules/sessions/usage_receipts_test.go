package sessions

import (
	"strings"
	"testing"
)

func TestClaudeUsageReceiptIncludesAllInputComponents(t *testing.T) {
	line := `{"type":"assistant","uuid":"a1","timestamp":"2026-12-05T10:00:00Z","message":{"id":"msg_cost","role":"assistant","model":"claude-sonnet-4-5","usage":{"input_tokens":100,"cache_read_input_tokens":900,"cache_creation_input_tokens":200,"output_tokens":50},"content":[{"type":"text","text":"ready"}]}}`
	d, err := loadClaudeReader(SessionMeta{Key: "claude"}, strings.NewReader(line+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.UsageRecords) != 1 {
		t.Fatalf("usage receipts=%d", len(d.UsageRecords))
	}
	u := d.UsageRecords[0]
	if u.ResponseID != "msg_cost" || u.InputTokens != 1200 || u.CacheReadTokens != 900 || u.CacheWriteTokens != 200 || u.OutputTokens != 50 {
		t.Fatalf("inclusive receipt: %+v", u)
	}
	if d.Messages[0].Meta.InputTokens != 100 {
		t.Fatal("native transcript semantics changed")
	}
}

func TestCodexUsageReceiptsUsePerResponseNotCumulativeTotals(t *testing.T) {
	lines := []string{
		`{"type":"turn_context","timestamp":"2026-12-05T10:00:00Z","payload":{"turn_id":"t1","model":"gpt-5.4"}}`,
		`{"type":"token_usage_record","timestamp":"2026-12-05T10:00:01Z","payload":{"turn_id":"t1","response_id":"resp_one","model":"gpt-5.4","usage":{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":200,"reasoning_output_tokens":100},"turn_token_usage":{"input_tokens":1000,"output_tokens":200},"thread_token_usage":{"input_tokens":1000,"output_tokens":200}}}`,
		`{"type":"token_usage_record","timestamp":"2026-12-05T10:00:02Z","payload":{"turn_id":"t1","response_id":"resp_two","model":"gpt-5.4","usage":{"input_tokens":500,"output_tokens":50},"turn_token_usage":{"input_tokens":1500,"output_tokens":250},"thread_token_usage":{"input_tokens":1500,"output_tokens":250}}}`,
	}
	d, err := loadCodexReader(SessionMeta{Key: "codex"}, strings.NewReader(strings.Join(append(lines, lines[2]), "\n")+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.UsageRecords) != 2 {
		t.Fatalf("receipts=%+v", d.UsageRecords)
	}
	a, b := d.UsageRecords[0], d.UsageRecords[1]
	if a.ResponseID != "resp_one" || a.InputTokens != 1000 || a.CacheReadTokens != 900 || a.ReasoningTokens != 100 || b.ResponseID != "resp_two" || b.InputTokens != 500 || b.OutputTokens != 50 {
		t.Fatalf("cumulative totals used: %+v", d.UsageRecords)
	}
}
