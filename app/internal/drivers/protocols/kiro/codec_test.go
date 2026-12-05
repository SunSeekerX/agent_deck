package kiro_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
)

func TestAWSEventStreamFrameEncodeDecodeAndCRC32Verification(t *testing.T) {
	uuidVal := [16]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	frame := kiro.EventStreamFrame{
		Headers: []kiro.EventStreamHeader{
			kiro.StringHeader(":message-type", "event"),
			kiro.StringHeader(":event-type", "assistantResponseEvent"),
			kiro.StringHeader(":content-type", "application/json"),
			{Name: "h-true", Type: kiro.HeaderTypeBoolTrue, Value: true},
			{Name: "h-false", Type: kiro.HeaderTypeBoolFalse, Value: false},
			{Name: "h-byte", Type: kiro.HeaderTypeByte, Value: int8(-7)},
			{Name: "h-short", Type: kiro.HeaderTypeShort, Value: int16(1234)},
			{Name: "h-int32", Type: kiro.HeaderTypeInt32, Value: int32(987654)},
			{Name: "h-int64", Type: kiro.HeaderTypeInt64, Value: int64(1234567890123)},
			{Name: "h-bytes", Type: kiro.HeaderTypeBytes, Value: []byte{0xde, 0xad, 0xbe, 0xef}},
			{Name: "h-ts", Type: kiro.HeaderTypeTimestamp, Value: int64(1733300000000)},
			{Name: "h-uuid", Type: kiro.HeaderTypeUUID, Value: uuidVal},
		},
		Payload: []byte(`{"content":"hello from kiro"}`),
	}

	raw, err := kiro.EncodeEventStreamFrame(frame)
	if err != nil {
		t.Fatalf("EncodeEventStreamFrame failed: %v", err)
	}

	decoded, err := kiro.DecodeEventStreamFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("DecodeEventStreamFrame failed: %v", err)
	}
	if decoded.MessageType() != "event" || decoded.EventType() != "assistantResponseEvent" || decoded.ContentType() != "application/json" {
		t.Fatalf("unexpected decoded standard headers: %+v", decoded.Headers)
	}
	if string(decoded.Payload) != `{"content":"hello from kiro"}` {
		t.Fatalf("unexpected payload: %s", decoded.Payload)
	}
	if len(decoded.Headers) != len(frame.Headers) {
		t.Fatalf("header count mismatch: got %d want %d", len(decoded.Headers), len(frame.Headers))
	}
	if decoded.Headers[11].Value != uuidVal {
		t.Fatalf("uuid header mismatch: got %v", decoded.Headers[11].Value)
	}

	// 1. 篡改 Prelude 前 8 字节必须触发 ErrPreludeCRCMismatch
	badPrelude := append([]byte(nil), raw...)
	badPrelude[7] ^= 0x01
	if _, err := kiro.DecodeEventStreamFrame(bytes.NewReader(badPrelude)); !errors.Is(err, kiro.ErrPreludeCRCMismatch) {
		t.Fatalf("expected ErrPreludeCRCMismatch, got %v", err)
	}

	// 2. 篡改 Payload 字节必须触发 ErrMessageCRCMismatch
	badPayload := append([]byte(nil), raw...)
	badPayload[len(badPayload)-6] ^= 0xFF
	if _, err := kiro.DecodeEventStreamFrame(bytes.NewReader(badPayload)); !errors.Is(err, kiro.ErrMessageCRCMismatch) {
		t.Fatalf("expected ErrMessageCRCMismatch, got %v", err)
	}
}

func TestKiroCodecRequestResponseAndFastPath(t *testing.T) {
	c := kiro.New()

	if m, ok := c.MatchInbound(http.MethodPost, "/generateAssistantResponse", nil); !ok || m.Protocol != ir.ProtocolKiroEventStream {
		t.Fatalf("unexpected inbound match: ok=%v m=%+v", ok, m)
	}
	if got := c.BuildUpstreamURL(ir.UpstreamSpec{BaseURL: "https://q.us-east-1.amazonaws.com"}, "", false, false, ""); got != "https://q.us-east-1.amazonaws.com/generateAssistantResponse" {
		t.Fatalf("unexpected upstream URL: %q", got)
	}

	reqJSON := `{
		"profileArn": "arn:aws:codewhisperer:us-east-1:123456789012:profile/ABC",
		"conversationState": {
			"chatTriggerType": "MANUAL",
			"conversationId": "conv_99",
			"history": [
				{"userInputMessage": {"content": "list files", "modelId": "claude-sonnet-4", "origin": "AI_EDITOR"}},
				{"assistantResponseMessage": {"content": "sure", "toolUses": [{"toolUseId": "tu_1", "name": "ls", "input": {"dir": "."}}]}}
			],
			"currentMessage": {
				"userInputMessage": {
					"content": "now summarize",
					"modelId": "claude-sonnet-4",
					"origin": "AI_EDITOR",
					"userInputMessageContext": {
						"tools": [{"toolSpecification": {"name": "ls", "description": "List dir", "inputSchema": {"json": {"type": "object"}}}}],
						"toolResults": [{"toolUseId": "tu_1", "content": [{"text": "main.go"}], "status": "success"}]
					}
				}
			}
		}
	}`

	// 验证 Fast-Path modelId 替换
	patched := c.PatchSameProtocolBody([]byte(reqJSON), "claude-sonnet-4", "claude-sonnet-4.5")
	if !strings.Contains(string(patched), `"modelId":"claude-sonnet-4.5"`) {
		t.Fatalf("expected patched modelId in Kiro body: %s", patched)
	}

	// 验证 Request Decode -> Encode 保留 profileArn 与 conversationId
	canon, err := c.DecodeRequest([]byte(reqJSON), "", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if canon.Model != "claude-sonnet-4" || len(canon.Messages) != 3 || len(canon.Tools) != 1 {
		t.Fatalf("unexpected decoded Kiro request: %+v", canon)
	}
	reEncoded, err := c.EncodeRequest(canon, "claude-opus-4")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}
	var reDoc map[string]any
	if err := json.Unmarshal(reEncoded, &reDoc); err != nil {
		t.Fatal(err)
	}
	if reDoc["profileArn"] != "arn:aws:codewhisperer:us-east-1:123456789012:profile/ABC" {
		t.Fatalf("profileArn RawExtra lost: %s", reEncoded)
	}
	state := ir.AsMap(reDoc["conversationState"])
	if ir.AsString(state["conversationId"]) != "conv_99" {
		t.Fatalf("conversationId lost: %s", reEncoded)
	}

	// 验证 CanonicalResponse -> AWS EventStream 二进制帧 -> DecodeResponse 完整往返 + ExtractUsage
	wantResp := &ir.CanonicalResponse{
		ID:         "kiro_1",
		Model:      "claude-sonnet-4",
		Role:       "assistant",
		StopReason: "tool_use",
		Blocks: []ir.ContentBlock{
			{Kind: ir.BlockThinking, Thinking: "plan step"},
			{Kind: ir.BlockText, Text: "Found main.go"},
			{Kind: ir.BlockToolUse, ToolCallID: "tu_2", ToolName: "read_file", ToolInput: map[string]any{"path": "main.go"}},
		},
		Usage: ir.Usage{InputTokens: 120, OutputTokens: 45, CacheReadTokens: 30},
	}
	binStream, err := c.EncodeResponse(wantResp, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("EncodeResponse failed: %v", err)
	}
	gotUsage := c.ExtractUsage(binStream)
	if gotUsage.InputTokens != 120 || gotUsage.OutputTokens != 45 || gotUsage.CacheReadTokens != 30 {
		t.Fatalf("ExtractUsage from binary EventStream mismatch: %+v", gotUsage)
	}
	gotResp, err := c.DecodeResponse(binStream, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("DecodeResponse failed: %v", err)
	}
	if len(gotResp.Blocks) != 3 || gotResp.Blocks[0].Thinking != "plan step" || gotResp.Blocks[1].Text != "Found main.go" || gotResp.Blocks[2].ToolName != "read_file" {
		t.Fatalf("decoded Kiro response blocks mismatch: %+v", gotResp.Blocks)
	}
}
