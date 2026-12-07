package ir_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"agent_deck/internal/drivers/protocols/ir"
)

type stubCodec struct {
	id     ir.ProtocolID
	family ir.ProtocolFamily
	path   string
}

func (s *stubCodec) ID() ir.ProtocolID         { return s.id }
func (s *stubCodec) Family() ir.ProtocolFamily { return s.family }
func (s *stubCodec) MatchInbound(method, subPath string, _ url.Values) (ir.InboundMatch, bool) {
	if method == http.MethodPost && subPath == s.path {
		return ir.InboundMatch{Protocol: s.id, Matched: true}, true
	}
	return ir.InboundMatch{}, false
}
func (s *stubCodec) BuildUpstreamURL(spec ir.UpstreamSpec, _ string, _, _ bool, _ string) string {
	return spec.BaseURL
}
func (s *stubCodec) ApplyUpstreamHeaders(*http.Request, http.Header, ir.UpstreamSpec, bool, bool) {}
func (s *stubCodec) PatchSameProtocolBody(body []byte, _, _ string) []byte                        { return body }
func (s *stubCodec) ExtractUsage([]byte) ir.Usage                                                 { return ir.Usage{} }
func (s *stubCodec) DecodeRequest([]byte, string, bool) (*ir.CanonicalRequest, error) {
	return &ir.CanonicalRequest{SourceProtocol: s.id}, nil
}
func (s *stubCodec) EncodeRequest(*ir.CanonicalRequest, string) ([]byte, error) { return []byte("{}"), nil }

func TestRegistryOrderSameFamilyAndConcurrency(t *testing.T) {
	reg := ir.NewRegistry()
	c1 := &stubCodec{id: "proto_a", family: "fam_x", path: "/v1/shared"}
	c2 := &stubCodec{id: "proto_b", family: "fam_x", path: "/v1/shared"}
	c3 := &stubCodec{id: "proto_c", family: "fam_y", path: "/v1/other"}

	reg.Register(c1)
	reg.Register(c2)
	reg.Register(c3)
	// 重复注册不得破坏既有顺序或产生重复条目
	reg.Register(c1)

	gotOrder := reg.Registered()
	if len(gotOrder) != 3 || gotOrder[0] != "proto_a" || gotOrder[1] != "proto_b" || gotOrder[2] != "proto_c" {
		t.Fatalf("unexpected registered order: %v", gotOrder)
	}

	if !reg.SameFamily("proto_a", "proto_b") {
		t.Fatal("expected proto_a and proto_b in same family")
	}
	if reg.SameFamily("proto_a", "proto_c") {
		t.Fatal("expected proto_a and proto_c in different families")
	}
	if !reg.SameFamily("unknown_id", "unknown_id") {
		t.Fatal("expected identical IDs to share family")
	}

	m, ok := reg.MatchInbound(http.MethodPost, "/v1/shared", nil)
	if !ok || m.Protocol != "proto_a" {
		t.Fatalf("expected deterministic first match proto_a, got ok=%v match=%+v", ok, m)
	}

	// 并发读写压力测试验证无数据竞争
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			reg.Register(&stubCodec{id: "proto_c", family: "fam_y", path: "/v1/other"})
		}()
		go func() {
			defer wg.Done()
			_, _ = reg.Get("proto_a")
			_, _ = reg.MatchInbound(http.MethodPost, "/v1/other", nil)
			_ = reg.SameFamily("proto_a", "proto_b")
			_ = reg.Registered()
		}()
	}
	wg.Wait()
}

func TestHasExplicitAPIVersionPath(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{"https://api.openai.com", false},
		{"https://v1.example.com", false},
		{"https://api.openai.com/v1", true},
		{"https://api.example.com/v2/", true},
		{"https://ark.cn-beijing.volces.com/api/v3", true},
		{"https://open.bigmodel.cn/api/paas/v4/", true},
		{"https://generativelanguage.googleapis.com/v1beta/openai", true},
		{"https://chatgpt.com/backend-api/codex", true},
		{"https://proxy.example.com/openai", true},
		{"https://generativelanguage.googleapis.com/v1beta", true},
		{"", false},
	}
	for _, tc := range cases {
		if got := ir.HasExplicitAPIVersionPath(tc.base); got != tc.want {
			t.Errorf("HasExplicitAPIVersionPath(%q) = %v, want %v", tc.base, got, tc.want)
		}
	}
}

func TestRawExtrasAndPatchModelInBody(t *testing.T) {
	raw := []byte(`{"model":"m1","custom_nested":{"a":1,"b":[true,"x"]},"keep_num":9007199254740993}`)

	// 未改模型时零拷贝返回原切片
	unchanged := ir.PatchModelInBody(raw, "m1", "m1")
	if string(unchanged) != string(raw) {
		t.Fatalf("expected unchanged body, got %s", unchanged)
	}

	// 改模型时保持未知字段与大整数无损
	patched := ir.PatchModelInBody(raw, "m1", "m2")
	rawMap, err := ir.DecodeRawMap(patched)
	if err != nil {
		t.Fatalf("DecodeRawMap failed: %v", err)
	}
	if string(rawMap["model"]) != `"m2"` {
		t.Fatalf("expected patched model m2, got %s", rawMap["model"])
	}
	if string(rawMap["keep_num"]) != "9007199254740993" {
		t.Fatalf("large integer precision lost: %s", rawMap["keep_num"])
	}

	extras := ir.ExtractRawExtras(rawMap, "model")
	if len(extras) != 2 {
		t.Fatalf("expected 2 extras, got %d", len(extras))
	}
	dst := map[string]any{"model": "m3"}
	ir.MergeRawExtras(dst, extras, "model")
	reEncoded, err := json.Marshal(dst)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var check map[string]json.RawMessage
	if err := json.Unmarshal(reEncoded, &check); err != nil {
		t.Fatal(err)
	}
	if string(check["keep_num"]) != "9007199254740993" {
		t.Fatalf("RawExtras merge altered field: %s", check["keep_num"])
	}
}

func TestContainsJSONEscapedIdent(t *testing.T) {
	if !ir.ContainsJSONEscapedIdent([]byte(`{"us\u0061ge":{"input_tokens":1}}`)) {
		t.Fatal("expected \\u0061 ('a') to trigger escaped-ident guard")
	}
	if !ir.ContainsJSONEscapedIdent([]byte(`{"\u0069d":"bad id"}`)) {
		t.Fatal("expected \\u0069 ('i') to trigger escaped-ident guard")
	}
	if !ir.ContainsJSONEscapedIdent([]byte(`{"type":"tool\u005fuse"}`)) {
		t.Fatal("expected \\u005f ('_') to trigger escaped-ident guard")
	}
	if ir.ContainsJSONEscapedIdent([]byte(`{"html":"\u003cdiv\u003ea \u0026 b\u003c/div\u003e","cn":"\u4e2d\u6587"}`)) {
		t.Fatal("standard HTML and non-ASCII \\u escapes must not trigger escaped-ident fallback")
	}
}
