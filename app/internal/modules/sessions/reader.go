package sessions

import (
	"fmt"
	"io"
)

// LoadJSONLDetail parses a discovered remote JSONL session without treating its URI as a local file.
func LoadJSONLDetail(meta SessionMeta, source io.Reader) (SessionDetail, error) {
	readers := map[string]func(SessionMeta, io.Reader) (SessionDetail, error){
		claudeAgentID: loadClaudeReader,
		codexAgentID:  loadCodexReader,
	}
	read := readers[meta.AgentID]
	if read == nil {
		return SessionDetail{}, fmt.Errorf("remote JSONL session reader unavailable for %s", meta.AgentID)
	}
	return read(meta, source)
}
