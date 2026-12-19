package agentrpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	envscan "agent_deck/internal/core/env"
)

const agyTrajectoryTailBytes = 256 << 10

// DiagnoseAGYTrajectory performs read-only inspection of the tail of an Antigravity
// conversation's transcript.jsonl (checking both antigravity-acp and antigravity-cli brain dirs)
// to detect 429 compaction locks, quota exhaustion, and capture the last PLANNER_RESPONSE.
func DiagnoseAGYTrajectory(env envscan.Environment, conversationID string) (AGYTrajectoryDiag, error) {
	convID := strings.TrimSpace(conversationID)
	diag := AGYTrajectoryDiag{ConversationID: convID}
	if convID == "" {
		return diag, errors.New("agentrpc: empty conversation ID")
	}
	if strings.ContainsAny(convID, `/\`) || convID == "." || convID == ".." {
		return diag, fmt.Errorf("agentrpc: invalid conversation ID %q", convID)
	}
	if strings.TrimSpace(env.HomeDir) == "" {
		return diag, errors.New("agentrpc: environment missing home directory")
	}

	candidates := []string{
		env.JoinHome(".gemini", "antigravity-cli", "brain", convID, ".system_generated", "logs", "transcript.jsonl"),
		env.JoinHome(".gemini", "antigravity-acp", "brain", convID, ".system_generated", "logs", "transcript.jsonl"),
	}

	var bestPath string
	var bestMod time.Time
	for _, p := range candidates {
		if p == "" {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		if bestPath == "" || info.ModTime().After(bestMod) {
			bestPath = p
			bestMod = info.ModTime()
		}
	}
	if bestPath == "" {
		return diag, os.ErrNotExist
	}

	raw, err := readFileTail(bestPath, agyTrajectoryTailBytes)
	if err != nil {
		return diag, err
	}

	lines := bytes.Split(raw, []byte{'\n'})
	sawGoodResponse := false

	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var rec map[string]any
		if json.Unmarshal(line, &rec) != nil {
			continue
		}

		stepType := strings.ToUpper(strings.TrimSpace(jsonString(rec["type"])))
		source := strings.ToUpper(strings.TrimSpace(jsonString(rec["source"])))
		status := strings.ToUpper(strings.TrimSpace(jsonString(rec["status"])))
		errText := strings.TrimSpace(extractTrajectoryError(rec))
		content := strings.TrimSpace(jsonString(rec["content"]))

		switch {
		case stepType == "ERROR_MESSAGE" || errText != "" || status == "ERROR" || status == "FAILED" || status == "INVALID":
			msg := errText
			if msg == "" {
				msg = content
			}
			if msg == "" {
				msg = strings.TrimSpace(jsonString(rec["message"]))
			}
			if diag.LastError == "" && msg != "" {
				diag.LastError = msg
			}
			if !sawGoodResponse && msg != "" {
				is429, isQuota := classifyAGYErrorText(msg)
				if is429 {
					diag.Is429Locked = true
				}
				if isQuota {
					diag.QuotaExhausted = true
				}
			}

		case stepType == "PLANNER_RESPONSE" || source == "MODEL":
			if content != "" {
				if diag.LastResponse == "" {
					diag.LastResponse = content
				}
				if status != "CANCELLED" && status != "CANCELED" && status != "INTERRUPTED" {
					sawGoodResponse = true
				}
			}
		}
	}

	return diag, nil
}

func readFileTail(filePath string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size <= 0 {
		return nil, nil
	}
	truncated := false
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return nil, err
		}
		truncated = true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if truncated {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	return data, nil
}

func extractTrajectoryError(rec map[string]any) string {
	switch v := rec["error"].(type) {
	case string:
		return v
	case map[string]any:
		if msg := jsonString(v["message"]); msg != "" {
			return msg
		}
		if code := jsonString(v["status"]); code != "" {
			return code
		}
		return compactJSONString(v)
	}
	return ""
}

func jsonString(v any) string {
	s, _ := v.(string)
	return s
}

func classifyAGYErrorText(text string) (is429 bool, isQuota bool) {
	upper := strings.ToUpper(text)
	if strings.Contains(upper, "QUOTA_EXHAUSTED") ||
		strings.Contains(upper, "QUOTA EXHAUSTED") ||
		strings.Contains(upper, "QUOTA EXCEEDED") ||
		strings.Contains(upper, "USAGE_LIMIT") ||
		strings.Contains(upper, "USAGE LIMIT") {
		isQuota = true
	}
	if strings.Contains(upper, "RESOURCE_EXHAUSTED") {
		isQuota = true
		is429 = true
	}
	if strings.Contains(upper, "429") || strings.Contains(upper, "TOO MANY REQUESTS") {
		is429 = true
	}
	return is429, isQuota
}
