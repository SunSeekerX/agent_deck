package gateway

import (
	"net/http/httptest"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/storage"
)

func TestToolCallIDsPebbleRestartAndCacheIsolation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	kv, err := storage.OpenKV(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kv.Close() })
	const originalID = "call_pebble_weather"
	signature := strings.Repeat("gemini-opaque-signature-", 40)
	legacyID := encodeGeminiCallIDWithSig(originalID, signature)
	srv := NewServer()
	srv.SetToolCallStore(kv)
	rec := httptest.NewRecorder()
	writer := &toolCallResponseWriter{ResponseWriter: rec, ids: srv.toolCalls, protocol: appcfg.ProtocolOpenAIResponses}
	if err := writeSSEEvent(writer, nil, "response.output_item.added", map[string]any{
		"type": "response.output_item.added", "output_index": 0,
		"item": map[string]any{"type": "function_call", "call_id": legacyID, "name": "weather", "arguments": ""},
	}); err != nil {
		t.Fatal(err)
	}
	events := parseSSEOutput(t, rec.Body.Bytes())
	if len(events) != 1 {
		t.Fatalf("expected one tool call event, got %d", len(events))
	}
	doc, err := decodeJSONMap([]byte(events[0].Data))
	if err != nil {
		t.Fatal(err)
	}
	alias := asString(asMap(doc["item"])["call_id"])
	if !strings.HasPrefix(alias, toolCallIDPrefix) || !validToolCallID(alias) {
		t.Fatalf("response exposed a noncanonical tool ID: %q", alias)
	}
	for _, ns := range []string{"sdet", "netcheck"} {
		if err := kv.PutSync(ns, alias, []byte("unrelated cached value")); err != nil {
			t.Fatal(err)
		}
	}
	if err := kv.Close(); err != nil {
		t.Fatal(err)
	}

	// 新存储句柄与新网关不共享旧实例，只从 Pebble WAL/SSTable 恢复映射。
	reopened, err := storage.OpenKV(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := NewServer()
	restarted.SetToolCallStore(reopened)
	continueGemini := func() {
		t.Helper()
		body, _, err := restarted.toolCalls.prepareOutboundBody(
			appcfg.ProtocolOpenAIResponses, appcfg.ProtocolGemini,
			toolCallHistory(t, appcfg.ProtocolOpenAIResponses, alias), "client-model", "gemini-3-pro", false, false,
		)
		if err != nil {
			t.Fatal(err)
		}
		assertGeminiRestoredCall(t, body, originalID, signature)
	}
	continueGemini()

	for _, ns := range []string{"sdet", "netcheck"} {
		if err := reopened.DeleteNamespace(ns); err != nil {
			t.Fatal(err)
		}
		if _, found, err := reopened.Get(ns, alias); err != nil || found {
			t.Fatalf("cache namespace %s was not cleared: found=%t err=%v", ns, found, err)
		}
	}
	if err := reopened.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, found, err := reopened.Get(toolCallIDNamespace, alias); err != nil || !found {
		t.Fatalf("cache cleanup affected durable tool identity: found=%t err=%v", found, err)
	}
	continueGemini()

	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.Get(toolCallIDNamespace, alias); err == nil {
		t.Fatal("closed Pebble must fail reads")
	}
	if err := reopened.PutSync(toolCallIDNamespace, alias, []byte("unwritten")); err == nil {
		t.Fatal("closed Pebble must fail writes")
	}
	if _, err := restarted.toolCalls.restore(alias); err == nil {
		t.Fatal("closed storage must not pretend to restore a Gemini signature")
	}
	newLegacyID := encodeGeminiCallIDWithSig("call_after_close", signature)
	if got, err := restarted.toolCalls.shorten(newLegacyID); err == nil || got != "" {
		t.Fatalf("closed storage returned a successful alias: %q, %v", got, err)
	}
	failed := httptest.NewRecorder()
	failedWriter := &toolCallResponseWriter{ResponseWriter: failed, ids: restarted.toolCalls, protocol: appcfg.ProtocolOpenAIResponses}
	err = writeSSEEvent(failedWriter, nil, "response.output_item.added", map[string]any{
		"type": "response.output_item.added", "output_index": 0,
		"item": map[string]any{"type": "function_call", "call_id": newLegacyID, "name": "weather", "arguments": ""},
	})
	if err == nil || failed.Body.Len() != 0 {
		t.Fatalf("sent tool identity despite closed storage: err=%v body=%s", err, failed.Body.String())
	}
}
