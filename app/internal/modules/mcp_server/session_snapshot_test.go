package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"agent_deck/internal/core/storage"
)

func TestMemorySearchRejectsDeletedSessionEvenWithStaleSearchDocument(t *testing.T) {
	hub, store, key := newTestMemoryHubAndStore(t)
	if err := hub.Search.UpsertDoc(storage.SearchDoc{Key: key, DocType: "session", Title: "uniquedeletedterm", Body: "uniquedeletedterm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.Core.DB().Exec(`DELETE FROM sessions_meta WHERE session_key=?`, key); err != nil {
		t.Fatal(err)
	}
	s := New(Dependencies{Hub: hub, Store: store})
	r := s.toolSearchAgentMemory(context.Background(), json.RawMessage(`{"query":"uniquedeletedterm","doc_type":"session"}`))
	if r.IsError {
		t.Fatalf("search failed: %+v", r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), key) {
		t.Fatalf("deleted session leaked through old FTS metadata: %s", raw)
	}
}
