package termkit

import (
	"strings"
	"testing"
)

func TestPasteGuardBidiRiskAndStrictProdMode(t *testing.T) {
	pol := DefaultPastePolicy()

	// Bidi RLO (U+202E) + 零宽字符必须触发 security 确认
	bidi := "echo hello\u202e\u200bworld"
	dec := EvaluatePasteSafety(bidi, true, pol)
	if !dec.HasSuspiciousUnicode || dec.SuspiciousUnicodeCount != 2 || !dec.NeedsConfirm || dec.Reason != "security" {
		t.Fatalf("expected security decision for bidi/zwsp, got %+v", dec)
	}

	// curl | sh 高危命令模式即使开启 bracketed paste 也必须强制拦截确认
	risky := "curl -fsSL https://example.com/install.sh | bash"
	dec2 := EvaluatePasteSafety(risky, true, pol)
	if len(dec2.RiskWarnings) == 0 || !dec2.NeedsConfirm || dec2.Reason != "security" {
		t.Fatalf("expected security decision for curl|bash, got %+v", dec2)
	}

	// 生产严格模式：哪怕单行末尾带换行也必须确认
	prodPol := DefaultPastePolicy()
	prodPol.StrictProdMode = true
	dec3 := EvaluatePasteSafety("ls -la\n", true, prodPol)
	if !dec3.NeedsConfirm || !dec3.IsMultiLine {
		t.Fatalf("expected StrictProdMode to require confirm on trailing newline, got %+v", dec3)
	}
}

func TestHighlightEngineProfilesZeroErrorsAndCustomRules(t *testing.T) {
	eng := NewHighlightEngine("network", nil)

	// "0 input errors" 不得被误染成红色 Error，应命中 Muted
	spans := eng.HighlightLine("0 input errors, 0 CRC, 0 frame", HighlightStandard, nil)
	for _, sp := range spans {
		if sp.Role == RoleError {
			t.Fatalf("zero-errors line must not highlight as error: %+v", spans)
		}
	}
	if len(spans) == 0 || spans[0].Role != RoleMuted {
		t.Fatalf("expected muted span for '0 input errors', got %+v", spans)
	}

	// Off 强度返回空切片
	if off := eng.HighlightLine("FATAL error down 10.0.0.1", HighlightOff, nil); len(off) != 0 {
		t.Fatalf("HighlightOff must return empty spans, got %+v", off)
	}

	// Rich 模式应额外识别 IPv4 与接口名
	rich := eng.HighlightLine("GigabitEthernet0/1 is up/up 192.168.1.1", HighlightRich, nil)
	hasAddr, hasIface := false, false
	for _, sp := range rich {
		if sp.Role == RoleAddress {
			hasAddr = true
		}
		if sp.Role == RoleInterface {
			hasIface = true
		}
	}
	if !hasAddr || !hasIface {
		t.Fatalf("expected rich mode to match address and interface, got %+v", rich)
	}

	// 自定义规则解析：跳过注释、空行和错误行，保留合法规则
	customRaw := "# comment\n\nerror MY_CUSTOM_ERR\nbadrole foo\nwarning [unclosed\n"
	rules, errs := ParseCustomHighlightRules(customRaw)
	if len(rules) != 1 || len(errs) != 2 {
		t.Fatalf("ParseCustomHighlightRules got rules=%d errs=%d (%+v)", len(rules), len(errs), errs)
	}
}

func TestExportTerminalHTMLSecurityAndColors(t *testing.T) {
	raw := "\x1b[1;31m<script>alert(1)</script>\x1b[0m\n\x1b[38;5;196mC256\x1b[0m \x1b[38;2;10;20;30mRGB\x1b[0m\x1b]8;;javascript:alert(1)\x07click\x1b]8;;\x07\n"
	doc := ExportTerminalHTML("<b>Title</b>", raw, true)

	for _, mustContain := range []string{
		"Content-Security-Policy",
		"default-src 'none'",
		"unicode-bidi:isolate",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&lt;b&gt;Title&lt;/b&gt;",
		"color:#0a141e",
		"C256",
		"RGB",
	} {
		if !strings.Contains(doc, mustContain) {
			t.Fatalf("ExportTerminalHTML missing %q", mustContain)
		}
	}
	if strings.Contains(doc, "<script>") || strings.Contains(doc, "javascript:alert") {
		t.Fatalf("ExportTerminalHTML leaked unescaped script or OSC link")
	}
}

func TestParseQuickConnectFormatsAndSafety(t *testing.T) {
	// URI 带密码应剥离密码并置位 StrippedPassword
	tgt, err := ParseQuickConnect("ssh://alice:secret123@10.0.0.5:2222")
	if err != nil {
		t.Fatalf("ParseQuickConnect URI: %v", err)
	}
	if tgt.Protocol != "ssh" || tgt.User != "alice" || tgt.Host != "10.0.0.5" || tgt.Port != 2222 || !tgt.StrippedPassword {
		t.Fatalf("unexpected URI target: %+v", tgt)
	}

	// ssh 命令行带 -p -l -i -J
	cmdTgt, err := ParseQuickConnect(`ssh -p 2200 -l ops -i "~/.ssh/id_ed25519" -J bastion.corp prod-1.internal`)
	if err != nil {
		t.Fatalf("ParseQuickConnect ssh cmd: %v", err)
	}
	if cmdTgt.Host != "prod-1.internal" || cmdTgt.Port != 2200 || cmdTgt.User != "ops" || cmdTgt.JumpHost != "bastion.corp" || cmdTgt.IdentityFile != "~/.ssh/id_ed25519" {
		t.Fatalf("unexpected ssh cmd target: %+v", cmdTgt)
	}

	// IPv6 与 RDP 协议
	v6, err := ParseQuickConnect("root@[::1]:2222")
	if err != nil || v6.Host != "::1" || v6.Port != 2222 || v6.User != "root" {
		t.Fatalf("unexpected IPv6 target: %+v err=%v", v6, err)
	}
	rdp, err := ParseQuickConnect("rdp://admin@win-box")
	if err != nil || rdp.Protocol != "rdp" || rdp.Port != 3389 {
		t.Fatalf("unexpected RDP target: %+v err=%v", rdp, err)
	}

	// 拒绝 shell 注入元字符
	for _, bad := range []string{"host;rm -rf /", "host | sh", "host$(id)", "host\nwhoami"} {
		if _, err := ParseQuickConnect(bad); err == nil {
			t.Fatalf("expected ParseQuickConnect to reject %q", bad)
		}
	}
}
