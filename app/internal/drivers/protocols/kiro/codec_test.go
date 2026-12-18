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

func TestKiroEncodeAndDecodeMultimodalImagesAndJSONStopReason(t *testing.T) {
	t.Parallel()
	c := kiro.New()

	req := &ir.CanonicalRequest{
		Model: "claude-sonnet-4",
		Messages: []ir.CanonicalMessage{
			{
				Role: "user",
				Blocks: []ir.ContentBlock{
					{Kind: ir.BlockText, Text: "Look at the history image."},
					{Kind: ir.BlockImage, SourceType: "base64", MediaType: "image/jpg", Data: "data:image/jpg;base64,/9j/4AAQHist=="},
				},
			},
			{
				Role: "assistant",
				Blocks: []ir.ContentBlock{
					{Kind: ir.BlockText, Text: "I see it."},
				},
			},
			{
				Role: "user",
				Blocks: []ir.ContentBlock{
					{Kind: ir.BlockText, Text: "Now compare these."},
					{Kind: ir.BlockImage, SourceType: "base64", MediaType: "image/png", Data: "iVBORw0KGgoPNG=="},
					{Kind: ir.BlockImage, Data: "data:image/webp;base64,UklGRWebP=="},
					{Kind: ir.BlockImage, URL: "data:image/gif;base64,R0lGODGif=="},
					// Unsupported SVG and non-data URL should be ignored without failing.
					{Kind: ir.BlockImage, MediaType: "image/svg+xml", Data: "PHN2Zz48L3N2Zz4="},
					{Kind: ir.BlockImage, SourceType: "url", URL: "https://example.com/remote.png"},
				},
			},
		},
	}

	encoded, err := c.EncodeRequest(req, "claude-sonnet-4")
	if err != nil {
		t.Fatalf("EncodeRequest failed: %v", err)
	}

	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatalf("unmarshal encoded kiro request: %v", err)
	}
	state := ir.AsMap(doc["conversationState"])
	if state == nil {
		t.Fatalf("missing conversationState: %s", encoded)
	}

	// Verify history userInputMessage.images (image/jpg normalized -> jpeg, data URI prefix stripped)
	history := ir.AsSlice(state["history"])
	if len(history) != 2 {
		t.Fatalf("expected 2 history items, got %d: %s", len(history), encoded)
	}
	histUser := ir.AsMap(ir.AsMap(history[0])["userInputMessage"])
	histImgs := ir.AsSlice(histUser["images"])
	if len(histImgs) != 1 {
		t.Fatalf("expected 1 history image, got %#v", histUser["images"])
	}
	hImg0 := ir.AsMap(histImgs[0])
	if hImg0["format"] != "jpeg" || ir.AsString(ir.AsMap(hImg0["source"])["bytes"]) != "/9j/4AAQHist==" {
		t.Fatalf("unexpected history image wire format: %#v", hImg0)
	}

	// Verify currentMessage.userInputMessage.images
	curUser := ir.AsMap(ir.AsMap(state["currentMessage"])["userInputMessage"])
	curImgs := ir.AsSlice(curUser["images"])
	if len(curImgs) != 3 {
		t.Fatalf("expected 3 current images (png, webp, gif), got %d: %#v", len(curImgs), curUser["images"])
	}
	wantCur := []struct {
		format string
		bytes  string
	}{
		{"png", "iVBORw0KGgoPNG=="},
		{"webp", "UklGRWebP=="},
		{"gif", "R0lGODGif=="},
	}
	for i, want := range wantCur {
		got := ir.AsMap(curImgs[i])
		gotBytes := ir.AsString(ir.AsMap(got["source"])["bytes"])
		if got["format"] != want.format || gotBytes != want.bytes {
			t.Fatalf("current image[%d] got (%v, %q), want (%q, %q)", i, got["format"], gotBytes, want.format, want.bytes)
		}
	}

	// Verify DecodeRequest round-trips images back into ir.BlockImage.
	decodedReq, err := c.DecodeRequest(encoded, "", false)
	if err != nil {
		t.Fatalf("DecodeRequest failed: %v", err)
	}
	if len(decodedReq.Messages) != 3 {
		t.Fatalf("expected 3 decoded messages, got %d", len(decodedReq.Messages))
	}
	var histImgBlocks, curImgBlocks []ir.ContentBlock
	for _, b := range decodedReq.Messages[0].Blocks {
		if b.Kind == ir.BlockImage {
			histImgBlocks = append(histImgBlocks, b)
		}
	}
	for _, b := range decodedReq.Messages[2].Blocks {
		if b.Kind == ir.BlockImage {
			curImgBlocks = append(curImgBlocks, b)
		}
	}
	if len(histImgBlocks) != 1 || histImgBlocks[0].MediaType != "image/jpeg" || histImgBlocks[0].Data != "/9j/4AAQHist==" {
		t.Fatalf("unexpected decoded history image blocks: %+v", histImgBlocks)
	}
	if len(curImgBlocks) != 3 || curImgBlocks[0].MediaType != "image/png" || curImgBlocks[1].MediaType != "image/webp" || curImgBlocks[2].MediaType != "image/gif" {
		t.Fatalf("unexpected decoded current image blocks: %+v", curImgBlocks)
	}

	// Verify Kiro JSON fallback preserves MAX_TOKENS stopReason and Unfinished=true.
	jsonResp, err := c.DecodeResponse([]byte(`{"content":"cut off","stopReason":"MAX_TOKENS","inputTokens":12,"outputTokens":34}`), "claude-sonnet-4")
	if err != nil {
		t.Fatalf("DecodeResponse JSON failed: %v", err)
	}
	if !jsonResp.Unfinished || jsonResp.StopReason != "max_tokens" || len(jsonResp.Blocks) != 1 || jsonResp.Blocks[0].Text != "cut off" {
		t.Fatalf("unexpected Kiro JSON MAX_TOKENS decode: %+v", jsonResp)
	}
}

func TestKiroOfficialComplianceFixes(t *testing.T) {
	t.Parallel()
	c := kiro.New()

	// 1. ApplyUpstreamHeaders must NOT send Accept: application/vnd.amazon.eventstream.
	req, _ := http.NewRequest(http.MethodPost, "https://q.eu-central-1.amazonaws.com/generateAssistantResponse", nil)
	c.ApplyUpstreamHeaders(req, http.Header{}, ir.UpstreamSpec{APIKey: "tok"}, false, true)
	if req.Header.Get("Accept") != "" {
		t.Fatalf("expected empty Accept header for Kiro upstream, got %q", req.Header.Get("Accept"))
	}

	// 2. EncodeRequest emits agentTaskType="vibe", UUID conversationId, and normalizes Anthropic model IDs.
	enc, err := c.EncodeRequest(&ir.CanonicalRequest{
		SourceProtocol: ir.ProtocolAnthropicMessages,
		Messages:       []ir.CanonicalMessage{{Role: "user", Blocks: []ir.ContentBlock{{Kind: ir.BlockText, Text: "hi"}}}},
	}, "claude-sonnet-4-5-20250929")
	if err != nil {
		t.Fatal(err)
	}
	sEnc := string(enc)
	if !strings.Contains(sEnc, `"agentTaskType":"vibe"`) || !strings.Contains(sEnc, `"modelId":"claude-sonnet-4.5"`) {
		t.Fatalf("unexpected Kiro encoded request: %s", sEnc)
	}

	// 3. metadataEvent.tokenUsage + float meteringEvent.usage + HTML unescape in assistantResponseEvent.
	var stream bytes.Buffer
	writeEv := func(evType, payload string) {
		b, err := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
			Headers: []kiro.EventStreamHeader{
				kiro.StringHeader(":message-type", "event"),
				kiro.StringHeader(":event-type", evType),
				kiro.StringHeader(":content-type", "application/json"),
			},
			Payload: []byte(payload),
		})
		if err != nil {
			t.Fatal(err)
		}
		stream.Write(b)
	}
	writeEv("assistantResponseEvent", `{"content":"a &lt; b &amp; c"}`)
	writeEv("meteringEvent", `{"usage":0.042,"unit":"credit"}`)
	writeEv("metadataEvent", `{"tokenUsage":{"uncachedInputTokens":40,"cacheReadInputTokens":60,"cacheWriteInputTokens":10,"outputTokens":25}}`)
	decoded, err := c.DecodeResponse(stream.Bytes(), "claude-sonnet-4.5")
	if err != nil {
		t.Fatalf("DecodeResponse failed: %v", err)
	}
	if len(decoded.Blocks) != 1 || decoded.Blocks[0].Text != "a < b & c" {
		t.Fatalf("HTML unescape mismatch: %+v", decoded.Blocks)
	}
	if decoded.Usage.InputTokens != 110 || decoded.Usage.CacheReadTokens != 60 || decoded.Usage.CacheWriteTokens != 10 || decoded.Usage.OutputTokens != 25 {
		t.Fatalf("metadataEvent.tokenUsage mismatch: %+v", decoded.Usage)
	}

	// 4. invalidStateEvent returns an error instead of silently succeeding.
	var invStream bytes.Buffer
	invBytes, _ := kiro.EncodeEventStreamFrame(kiro.EventStreamFrame{
		Headers: []kiro.EventStreamHeader{
			kiro.StringHeader(":message-type", "event"),
			kiro.StringHeader(":event-type", "invalidStateEvent"),
			kiro.StringHeader(":content-type", "application/json"),
		},
		Payload: []byte(`{"reason":"CONTENT_LENGTH_EXCEEDS_THRESHOLD","message":"too long"}`),
	})
	invStream.Write(invBytes)
	if _, err := c.DecodeResponse(invStream.Bytes(), "claude-sonnet-4.5"); err == nil || !strings.Contains(err.Error(), "CONTENT_LENGTH_EXCEEDS_THRESHOLD") {
		t.Fatalf("expected invalidStateEvent error, got %v", err)
	}
}
