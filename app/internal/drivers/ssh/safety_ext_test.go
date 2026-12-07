package sshcore

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestPreferredSSHKeyExchangesPostQuantumFirstAndNoSHA1(t *testing.T) {
	kex := PreferredSSHKeyExchanges()
	if len(kex) < 4 {
		t.Fatalf("expected >= 4 preferred KEX algorithms, got %v", kex)
	}
	if kex[0] != ssh.KeyExchangeMLKEM768X25519 {
		t.Fatalf("expected ML-KEM-768 hybrid KEX first, got %q", kex[0])
	}
	for _, alg := range kex {
		if strings.Contains(strings.ToLower(alg), "sha1") {
			t.Fatalf("legacy SHA-1 KEX %q must not be in default preference list", alg)
		}
	}
}

func TestClusterPlanAndCanaryHalt(t *testing.T) {
	hosts := []HostProfile{
		{ID: "p1", Name: "prod-1", Host: "10.0.1.1", EnvTier: "prod"},
		{ID: "s1", Name: "stg-1", Host: "10.0.0.1", EnvTier: "staging"},
		{ID: "s2", Name: "stg-2", Host: "10.0.0.2", EnvTier: "staging"},
		{ID: "p2", Name: "prod-2", Host: "10.0.1.2", EnvTier: "prod"},
		{ID: "s1", Name: "stg-1-dup", Host: "10.0.0.1", EnvTier: "staging"}, // duplicate ID
	}

	plan := BuildClusterPlan(hosts, true)
	if plan.TotalHosts != 4 || plan.NonProdCount != 2 || plan.ProdCount != 2 {
		t.Fatalf("unexpected plan counts: %+v", plan)
	}
	if len(plan.Stages) != 4 ||
		plan.Stages[0].Kind != StageNonProdCanary ||
		plan.Stages[1].Kind != StageNonProdRest ||
		plan.Stages[2].Kind != StageProdCanary ||
		plan.Stages[3].Kind != StageProdRest {
		t.Fatalf("unexpected plan stage order: %+v", plan.Stages)
	}

	// 非生产金丝雀失败时，必须立即熔断，不触及后续主机与生产主机
	auditPath := filepath.Join(t.TempDir(), "cluster_audit.jsonl")
	var executed []string
	sum := runClusterPhasedWithExec(context.Background(), hosts, ClusterPhasedOptions{
		ClusterExecOptions: ClusterExecOptions{Command: "uname -a", Concurrency: 4, TimeoutSec: 5},
		CanaryMode:         true,
		StopOnCanaryFail:   true,
		AuditLogPath:       auditPath,
	}, func(_ context.Context, h HostProfile, _ string, _ time.Duration) ClusterHostResult {
		executed = append(executed, h.ID)
		return ClusterHostResult{HostID: h.ID, HostName: h.Name, Endpoint: h.EndpointLabel(), ExitCode: 1, Stderr: "boom"}
	}, nil)

	if !sum.HaltedOnCanary {
		t.Fatalf("expected HaltedOnCanary=true")
	}
	if len(executed) != 1 || executed[0] != "s1" {
		t.Fatalf("expected only non-prod canary s1 to execute, got %v", executed)
	}
	if sum.NotStartedCount != 3 {
		t.Fatalf("expected 3 hosts not started, got %d", sum.NotStartedCount)
	}
	if raw, err := os.ReadFile(auditPath); err != nil || !strings.Contains(string(raw), `"haltedOnCanary":true`) {
		t.Fatalf("expected audit JSONL written with haltedOnCanary=true, err=%v raw=%q", err, string(raw))
	}
}

func TestClusterAuthCircuitBreakerTripsAfterThreeFailures(t *testing.T) {
	var hosts []HostProfile
	for i := 1; i <= 8; i++ {
		hosts = append(hosts, HostProfile{
			ID:      fmt.Sprintf("h%d", i),
			Name:    fmt.Sprintf("node-%d", i),
			Host:    fmt.Sprintf("10.0.0.%d", i),
			EnvTier: "dev",
		})
	}
	var calls atomic.Int32
	sum := runClusterPhasedWithExec(context.Background(), hosts, ClusterPhasedOptions{
		ClusterExecOptions:      ClusterExecOptions{Command: "id", Concurrency: 1, TimeoutSec: 5},
		CanaryMode:              false,
		MaxConsecutiveAuthFails: 3,
	}, func(_ context.Context, h HostProfile, _ string, _ time.Duration) ClusterHostResult {
		calls.Add(1)
		return ClusterHostResult{
			HostID:   h.ID,
			HostName: h.Name,
			Endpoint: h.EndpointLabel(),
			ExitCode: -1,
			Err:      "ssh: unable to authenticate, attempted methods [none publickey]",
		}
	}, nil)

	if !sum.AuthCircuitTripped {
		t.Fatalf("expected AuthCircuitTripped=true")
	}
	if calls.Load() != 3 {
		t.Fatalf("expected exactly 3 auth attempts before circuit break, got %d", calls.Load())
	}
	if sum.NotStartedCount != 5 {
		t.Fatalf("expected 5 skipped hosts, got %d", sum.NotStartedCount)
	}
}

func TestClusterGroupingAndSafeTSVJSONExport(t *testing.T) {
	results := []ClusterHostResult{
		{HostID: "1", HostName: "web-1", Endpoint: "10.0.0.1:22", ExitCode: 0, Stdout: "Linux 6.8\n", Done: true},
		{HostID: "2", HostName: "web-2", Endpoint: "10.0.0.2:22", ExitCode: 0, Stdout: "Linux 6.8\n", Done: true},
		{HostID: "3", HostName: "=cmd|' /C calc'!A0", Endpoint: "10.0.0.3:22", ExitCode: 0, Stdout: "+SUM(A1:A2)...[output truncated]", Done: true},
		{HostID: "4", HostName: "web-4", Endpoint: "10.0.0.4:22", ExitCode: 0, Stdout: "+SUM(A1:A2)...[output truncated]", Done: true},
	}

	groups := GroupClusterResults(results)
	// web-1 & web-2 merge into 1 group; truncated web-3 & web-4 must NEVER merge
	if len(groups) != 3 {
		t.Fatalf("expected 3 groups (1 merged + 2 unmerged truncated), got %d: %+v", len(groups), groups)
	}

	tsv := FormatClusterReportTSV("uname -a", results)
	if !strings.Contains(tsv, "'=cmd|") || !strings.Contains(tsv, "'+SUM(A1:A2)") {
		t.Fatalf("TSV export must neutralize spreadsheet formulas (=, +): %s", tsv)
	}

	jsRaw, err := FormatClusterReportJSON("uname -a", results)
	if err != nil {
		t.Fatalf("FormatClusterReportJSON: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(jsRaw, &decoded); err != nil {
		t.Fatalf("invalid JSON export: %v", err)
	}
}

func TestBatchConnectSafetyAndAuthPause(t *testing.T) {
	var hosts []HostProfile
	hosts = append(hosts, HostProfile{ID: "p1", Name: "prod-db", Host: "10.1.0.1", EnvTier: "prod"})
	hosts = append(hosts, HostProfile{ID: "r1", Name: "win-rdp", Host: "10.1.0.2", Protocol: ProtocolRDP})
	for i := 1; i <= 12; i++ {
		hosts = append(hosts, HostProfile{ID: fmt.Sprintf("d%d", i), Name: fmt.Sprintf("dev-%d", i), Host: fmt.Sprintf("10.0.0.%d", i), EnvTier: "dev"})
	}

	plan := PlanBatchConnect(hosts, false)
	if plan.ExcludedProdCount != 1 || plan.ExcludedNonSSH != 1 || len(plan.Targets) != 12 || !plan.NeedsLargeConfirm {
		t.Fatalf("unexpected batch connect plan: %+v", plan)
	}

	// 第一台主机即报认证失败时应立即熔断暂停剩余连接
	sum := RunBatchConnect(context.Background(), plan, func(ctx context.Context, h HostProfile) error {
		if h.ID == "d1" {
			return errors.New("permission denied (publickey)")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
			return nil
		}
	}, nil)
	if !sum.PausedOnAuthError {
		t.Fatalf("expected PausedOnAuthError=true")
	}
	if sum.SkippedCount == 0 {
		t.Fatalf("expected remaining hosts to be skipped after auth error pause")
	}
}

func TestKnownHostsParseAndVerifiedRemove(t *testing.T) {
	pub1, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub1, err := ssh.NewPublicKey(pub1)
	if err != nil {
		t.Fatal(err)
	}
	sshPub2, err := ssh.NewPublicKey(pub2)
	if err != nil {
		t.Fatal(err)
	}

	khPath := filepath.Join(t.TempDir(), "known_hosts")
	line1 := "app1.example.com " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub1)))
	line2 := "[app2.example.com]:2222 " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub2)))
	content := "# comment line\n" + line1 + "\n" + line2 + "\n"
	if err := os.WriteFile(khPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	recs, malformed, err := ParseKnownHostsFile(khPath)
	if err != nil || malformed != 0 || len(recs) != 2 {
		t.Fatalf("ParseKnownHostsFile got len=%d malformed=%d err=%v", len(recs), malformed, err)
	}

	// 错误末 6 位指纹必须拒绝删除
	if err := RemoveKnownHostLineVerified(khPath, recs[0].LineNumber, "XXXXXX"); err == nil {
		t.Fatalf("expected mismatch error for wrong tail6")
	}

	// 正确末 6 位指纹应原子移除并创建 .bak 备份
	if err := RemoveKnownHostLineVerified(khPath, recs[0].LineNumber, recs[0].FingerprintLast6); err != nil {
		t.Fatalf("RemoveKnownHostLineVerified valid failed: %v", err)
	}
	if _, err := os.Stat(khPath + ".bak"); err != nil {
		t.Fatalf("expected .bak backup file to exist: %v", err)
	}
	recsAfter, _, err := ParseKnownHostsFile(khPath)
	if err != nil || len(recsAfter) != 1 || !strings.Contains(recsAfter[0].HostDisplay, "app2.example.com") {
		t.Fatalf("expected only app2 to remain, got %+v err=%v", recsAfter, err)
	}
}

func TestBuiltinSerialPresets(t *testing.T) {
	presets := BuiltinSerialPresets()
	if len(presets) < 4 {
		t.Fatalf("expected >= 4 serial presets, got %d", len(presets))
	}
	if presets[0].BaudRate != 9600 || presets[1].BaudRate != 115200 {
		t.Fatalf("unexpected default serial presets: %+v", presets)
	}
}

func TestClusterAuditLogRedactsSecrets(t *testing.T) {
	secretCmd := `curl -H "Authorization: Bearer super_secret_tok_99" https://alice:MyPass123@api.internal/deploy --token=tok_abc987 && PASSWORD="TopSecret!" sshpass -p Hunter2 ssh host`
	redacted := RedactClusterCommand(secretCmd)
	for _, leak := range []string{"super_secret_tok_99", "MyPass123", "tok_abc987", "TopSecret!", "Hunter2"} {
		if strings.Contains(redacted, leak) {
			t.Fatalf("RedactClusterCommand leaked secret %q in %q", leak, redacted)
		}
	}

	// redactCmd=false 写入 preview 时也必须脱敏
	logPreview := filepath.Join(t.TempDir(), "audit_preview.jsonl")
	if err := AppendClusterAuditLog(logPreview, secretCmd, false, ClusterPhasedSummary{
		Results: []ClusterHostResult{{HostID: "h1", Endpoint: "10.0.0.1:22", ExitCode: 0, Done: true}},
	}); err != nil {
		t.Fatalf("AppendClusterAuditLog(redact=false): %v", err)
	}
	rawPreview, err := os.ReadFile(logPreview)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"super_secret_tok_99", "MyPass123", "tok_abc987", "TopSecret!", "Hunter2"} {
		if strings.Contains(string(rawPreview), leak) {
			t.Fatalf("audit log (redact=false) leaked secret %q: %s", leak, string(rawPreview))
		}
	}

	// redactCmd=true 时完全不输出 commandPreview
	logStrict := filepath.Join(t.TempDir(), "audit_strict.jsonl")
	if err := AppendClusterAuditLog(logStrict, secretCmd, true, ClusterPhasedSummary{
		Results: []ClusterHostResult{{HostID: "h1", Endpoint: "10.0.0.1:22", ExitCode: 0, Done: true}},
	}); err != nil {
		t.Fatalf("AppendClusterAuditLog(redact=true): %v", err)
	}
	rawStrict, err := os.ReadFile(logStrict)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawStrict), "commandPreview") || strings.Contains(string(rawStrict), "curl") {
		t.Fatalf("audit log (redact=true) must omit commandPreview: %s", string(rawStrict))
	}
}

func TestKnownHostsRemoveAbortsWhenBackupFails(t *testing.T) {
	pub1, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub1, err := ssh.NewPublicKey(pub1)
	if err != nil {
		t.Fatal(err)
	}
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	line1 := "app1.example.com " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub1))) + "\n"
	if err := os.WriteFile(khPath, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	// 在 .bak 路径预建同名目录使 os.WriteFile(khPath+".bak", ...) 必然失败
	if err := os.Mkdir(khPath+".bak", 0o700); err != nil {
		t.Fatal(err)
	}
	recs, _, err := ParseKnownHostsFile(khPath)
	if err != nil || len(recs) != 1 {
		t.Fatalf("ParseKnownHostsFile: %v len=%d", err, len(recs))
	}
	if err := RemoveKnownHostLineVerified(khPath, recs[0].LineNumber, recs[0].FingerprintLast6); err == nil {
		t.Fatalf("expected error when .bak backup write fails")
	}
	after, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != line1 {
		t.Fatalf("original known_hosts must remain intact when backup fails; got %q", string(after))
	}
}

func TestResolveProxyJumpMatchesSavedOrBuildsSafeCommand(t *testing.T) {
	known := []HostProfile{
		{ID: "bastion-1", Name: "corp-jump", Host: "jump.corp.local", Port: 2222, User: "ops"},
	}
	if jid, pt, cmd := ResolveProxyJump("corp-jump", known); jid != "bastion-1" || pt != ProxyNone || cmd != "" {
		t.Fatalf("expected known name match -> JumpHostID, got (%q, %q, %q)", jid, pt, cmd)
	}
	if jid, pt, cmd := ResolveProxyJump("ops@jump.corp.local:2222", known); jid != "bastion-1" || pt != ProxyNone || cmd != "" {
		t.Fatalf("expected known endpoint match -> JumpHostID, got (%q, %q, %q)", jid, pt, cmd)
	}
	if jid, pt, cmd := ResolveProxyJump("admin@bastion.external:2200", known); jid != "" || pt != ProxyCommand || cmd != "ssh -p 2200 -W %h:%p admin@bastion.external" {
		t.Fatalf("unexpected external single-hop ProxyCommand: (%q, %q, %q)", jid, pt, cmd)
	}
	if jid, pt, cmd := ResolveProxyJump("hop1,ops@hop2:2222", known); jid != "" || pt != ProxyCommand || cmd != "ssh -J hop1 -p 2222 -W %h:%p ops@hop2" {
		t.Fatalf("unexpected multi-hop ProxyCommand: (%q, %q, %q)", jid, pt, cmd)
	}
	if jid, pt, cmd := ResolveProxyJump("bastion;rm -rf /", known); jid != "" || pt != ProxyNone || cmd != "" {
		t.Fatalf("unsafe jump spec must be rejected, got (%q, %q, %q)", jid, pt, cmd)
	}
}
