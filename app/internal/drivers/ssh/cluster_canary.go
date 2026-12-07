package sshcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ClusterStageKind 标识金丝雀分阶段集群执行的推进阶段
type ClusterStageKind string

const (
	StageNonProdCanary ClusterStageKind = "non_prod_canary"
	StageNonProdRest   ClusterStageKind = "non_prod_rest"
	StageProdCanary    ClusterStageKind = "prod_canary"
	StageProdRest      ClusterStageKind = "prod_rest"
)

// ClusterPlanStage 描述单个阶段包含的冻结主机清单
type ClusterPlanStage struct {
	Kind  ClusterStageKind `json:"kind"`
	Hosts []HostProfile    `json:"hosts"`
}

// ClusterPlan 描述预检并冻结后的多机执行计划（去重、环境分层、金丝雀排序）
type ClusterPlan struct {
	TotalHosts    int                `json:"totalHosts"`
	NonProdCount  int                `json:"nonProdCount"`
	ProdCount     int                `json:"prodCount"`
	UntaggedCount int                `json:"untaggedCount"`
	Stages        []ClusterPlanStage `json:"stages"`
}

// ClusterPhasedOptions 控制金丝雀分阶段执行、认证熔断与本地审计落盘
type ClusterPhasedOptions struct {
	ClusterExecOptions
	CanaryMode              bool
	StopOnCanaryFail        bool
	TreatUntaggedAsProd     bool
	MaxConsecutiveAuthFails int
	AuditLogPath            string
	RedactCommandInAudit    bool
	OnStageStart            func(stage ClusterStageKind, hosts []HostProfile)
}

// ClusterPhasedSummary 汇总分阶段集群执行的最终结果、熔断状态与输出聚合
type ClusterPhasedSummary struct {
	Results            []ClusterHostResult  `json:"results"`
	Groups             []ClusterResultGroup `json:"groups"`
	HaltedOnCanary     bool                 `json:"haltedOnCanary"`
	AuthCircuitTripped bool                 `json:"authCircuitTripped"`
	HaltReason         string               `json:"haltReason,omitempty"`
	NotStartedCount    int                  `json:"notStartedCount"`
	CompletedStages    []ClusterStageKind   `json:"completedStages,omitempty"`
}

// ClusterResultGroup 将多台输出完全一致且未截断的主机聚合展示
type ClusterResultGroup struct {
	Key        string   `json:"key"`
	Status     string   `json:"status"` // ok | fail | skipped
	ExitCode   int      `json:"exitCode"`
	Stdout     string   `json:"stdout"`
	Stderr     string   `json:"stderr"`
	Err        string   `json:"err,omitempty"`
	HostIDs    []string `json:"hostIds"`
	HostNames  []string `json:"hostNames"`
	Endpoints  []string `json:"endpoints"`
	Truncated  bool     `json:"truncated"`
}

// BuildClusterPlan 对目标主机去重并按「非生产金丝雀 -> 其余非生产 -> 生产金丝雀 -> 其余生产」分层排期
func BuildClusterPlan(hosts []HostProfile, treatUntaggedAsProd bool) ClusterPlan {
	var (
		plan    ClusterPlan
		nonProd []HostProfile
		prod    []HostProfile
		seen    = map[string]bool{}
	)
	for _, h := range hosts {
		key := strings.TrimSpace(h.ID)
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(h.EndpointLabel()))
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		tier := strings.ToLower(strings.TrimSpace(h.EnvTier))
		switch tier {
		case "prod":
			prod = append(prod, h)
			plan.ProdCount++
		case "staging", "dev":
			nonProd = append(nonProd, h)
			plan.NonProdCount++
		default:
			plan.UntaggedCount++
			if treatUntaggedAsProd {
				prod = append(prod, h)
				plan.ProdCount++
			} else {
				nonProd = append(nonProd, h)
				plan.NonProdCount++
			}
		}
	}
	plan.TotalHosts = len(nonProd) + len(prod)
	if len(nonProd) > 0 {
		plan.Stages = append(plan.Stages, ClusterPlanStage{Kind: StageNonProdCanary, Hosts: []HostProfile{nonProd[0]}})
		if len(nonProd) > 1 {
			plan.Stages = append(plan.Stages, ClusterPlanStage{Kind: StageNonProdRest, Hosts: nonProd[1:]})
		}
	}
	if len(prod) > 0 {
		plan.Stages = append(plan.Stages, ClusterPlanStage{Kind: StageProdCanary, Hosts: []HostProfile{prod[0]}})
		if len(prod) > 1 {
			plan.Stages = append(plan.Stages, ClusterPlanStage{Kind: StageProdRest, Hosts: prod[1:]})
		}
	}
	return plan
}

// IsSSHAuthError 判断错误文本是否属于 SSH 认证失败（用于防止错误凭据批量触发 AD/PAM 账号锁定）
func IsSSHAuthError(errMsg string) bool {
	lo := strings.ToLower(strings.TrimSpace(errMsg))
	if lo == "" {
		return false
	}
	needles := []string{
		"unable to authenticate",
		"permission denied",
		"no supported methods remain",
		"authentication failed",
		"publickey",
		"keyboard-interactive",
		"access denied",
	}
	for _, n := range needles {
		if strings.Contains(lo, n) {
			return true
		}
	}
	return false
}

// RunClusterPhased 执行支持金丝雀推进、连续认证失败熔断与 JSONL 审计留痕的多机集群命令
func RunClusterPhased(
	ctx context.Context,
	pool *Pool,
	hosts []HostProfile,
	opts ClusterPhasedOptions,
	onProgress func(res ClusterHostResult),
) ClusterPhasedSummary {
	return runClusterPhasedWithExec(ctx, hosts, opts, func(hctx context.Context, h HostProfile, cmd string, timeout time.Duration) ClusterHostResult {
		if pool == nil {
			return ClusterHostResult{
				HostID:   h.ID,
				HostName: firstNonEmptyStr(h.Name, h.Host),
				Endpoint: h.EndpointLabel(),
				ExitCode: -1,
				Err:      "SSH connection is not ready",
				Done:     true,
			}
		}
		return runSingleClusterHost(hctx, pool, h, cmd, timeout)
	}, onProgress)
}

type singleHostExecFunc func(ctx context.Context, h HostProfile, cmd string, timeout time.Duration) ClusterHostResult

func runClusterPhasedWithExec(
	ctx context.Context,
	hosts []HostProfile,
	opts ClusterPhasedOptions,
	execFn singleHostExecFunc,
	onProgress func(res ClusterHostResult),
) ClusterPhasedSummary {
	if ctx == nil {
		ctx = context.Background()
	}
	plan := BuildClusterPlan(hosts, opts.TreatUntaggedAsProd)
	if plan.TotalHosts == 0 {
		return ClusterPhasedSummary{}
	}

	maxAuthFails := opts.MaxConsecutiveAuthFails
	if maxAuthFails <= 0 {
		maxAuthFails = 3
	}
	conc := opts.Concurrency
	if conc <= 0 {
		conc = defaultClusterConcurrency
	}
	if conc > maxClusterConcurrency {
		conc = maxClusterConcurrency
	}
	timeoutSec := opts.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultClusterTimeoutSec
	}
	timeout := time.Duration(timeoutSec) * time.Second
	cmd := strings.TrimSpace(opts.Command)

	stages := plan.Stages
	if !opts.CanaryMode {
		flat := make([]HostProfile, 0, plan.TotalHosts)
		for _, st := range plan.Stages {
			flat = append(flat, st.Hosts...)
		}
		stages = []ClusterPlanStage{{Kind: StageNonProdRest, Hosts: flat}}
	}

	orderedHosts := make([]HostProfile, 0, plan.TotalHosts)
	idxByKey := make(map[string]int, plan.TotalHosts)
	for _, st := range stages {
		for _, h := range st.Hosts {
			k := hostKeyForCluster(h)
			idxByKey[k] = len(orderedHosts)
			orderedHosts = append(orderedHosts, h)
		}
	}

	results := make([]ClusterHostResult, len(orderedHosts))
	for i, h := range orderedHosts {
		results[i] = ClusterHostResult{
			HostID:   h.ID,
			HostName: firstNonEmptyStr(h.Name, h.Host),
			Endpoint: h.EndpointLabel(),
			ExitCode: -1,
			Done:     false,
		}
	}

	var (
		summary          ClusterPhasedSummary
		cbMu             sync.Mutex
		consecutiveAuth  atomic.Int32
		circuitTripped   atomic.Bool
		runCtx, runCancel = context.WithCancel(ctx)
	)
	defer runCancel()

	emit := func(h HostProfile, res ClusterHostResult) {
		if idx, ok := idxByKey[hostKeyForCluster(h)]; ok {
			cbMu.Lock()
			results[idx] = res
			cbMu.Unlock()
		}
		if onProgress != nil {
			cbMu.Lock()
			onProgress(res)
			cbMu.Unlock()
		}
	}

	for _, stage := range stages {
		if runCtx.Err() != nil || circuitTripped.Load() || summary.HaltedOnCanary {
			break
		}
		if opts.OnStageStart != nil {
			opts.OnStageStart(stage.Kind, stage.Hosts)
		}

		stageConc := conc
		if stage.Kind == StageNonProdCanary || stage.Kind == StageProdCanary {
			stageConc = 1
		}
		sem := make(chan struct{}, stageConc)
		var (
			wg        sync.WaitGroup
			stageFail atomic.Bool
		)

		for _, h := range stage.Hosts {
			if runCtx.Err() != nil || circuitTripped.Load() {
				break
			}
			wg.Add(1)
			go func(target HostProfile) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-runCtx.Done():
					return
				}
				if runCtx.Err() != nil || circuitTripped.Load() {
					return
				}

				started := time.Now()
				res := execFn(runCtx, target, cmd, timeout)
				res.DurationMs = time.Since(started).Milliseconds()
				res.Done = true
				emit(target, res)

				if res.Err != "" || res.ExitCode != 0 {
					stageFail.Store(true)
					if IsSSHAuthError(res.Err) {
						if int(consecutiveAuth.Add(1)) >= maxAuthFails {
							circuitTripped.Store(true)
							runCancel()
						}
					} else {
						consecutiveAuth.Store(0)
					}
				} else {
					consecutiveAuth.Store(0)
				}
			}(h)
		}
		wg.Wait()
		summary.CompletedStages = append(summary.CompletedStages, stage.Kind)

		if circuitTripped.Load() {
			summary.AuthCircuitTripped = true
			summary.HaltReason = "auth_circuit_breaker"
			break
		}
		if opts.CanaryMode && opts.StopOnCanaryFail && stageFail.Load() &&
			(stage.Kind == StageNonProdCanary || stage.Kind == StageProdCanary) {
			summary.HaltedOnCanary = true
			summary.HaltReason = string(stage.Kind) + "_failed"
			break
		}
	}

	for i := range results {
		if !results[i].Done {
			summary.NotStartedCount++
			if results[i].Err == "" {
				if summary.AuthCircuitTripped {
					results[i].Err = "not started: halted by consecutive auth failure breaker"
				} else if summary.HaltedOnCanary {
					results[i].Err = "not started: halted after canary failure"
				} else if ctx.Err() != nil {
					results[i].Err = "not started: canceled"
				}
			}
			results[i].Done = true
		}
	}

	summary.Results = results
	summary.Groups = GroupClusterResults(results)

	if strings.TrimSpace(opts.AuditLogPath) != "" {
		_ = AppendClusterAuditLog(opts.AuditLogPath, cmd, opts.RedactCommandInAudit, summary)
	}
	return summary
}

func hostKeyForCluster(h HostProfile) string {
	if id := strings.TrimSpace(h.ID); id != "" {
		return id
	}
	return strings.ToLower(strings.TrimSpace(h.EndpointLabel()))
}

// GroupClusterResults 将输出完全一致（且未截断）的主机聚合为分组，大幅提升大规模集群排障可读性
func GroupClusterResults(results []ClusterHostResult) []ClusterResultGroup {
	if len(results) == 0 {
		return nil
	}
	groupMap := map[string]int{}
	groups := make([]ClusterResultGroup, 0, len(results))

	for i, r := range results {
		truncated := strings.HasSuffix(r.Stdout, "...[output truncated]") || strings.HasSuffix(r.Stderr, "...[output truncated]")
		status := "ok"
		if strings.HasPrefix(r.Err, "not started:") {
			status = "skipped"
		} else if !r.Done || r.Err != "" || r.ExitCode != 0 {
			status = "fail"
		}

		// 截断输出永不合并，避免不同主机尾部差异被掩盖
		key := ""
		if truncated {
			key = "trunc#" + strconv.Itoa(i)
		} else {
			sum := sha256.Sum256([]byte(status + "\x00" + strconv.Itoa(r.ExitCode) + "\x00" + r.Err + "\x00" + r.Stdout + "\x00" + r.Stderr))
			key = hex.EncodeToString(sum[:8])
		}

		if idx, exists := groupMap[key]; exists {
			groups[idx].HostIDs = append(groups[idx].HostIDs, r.HostID)
			groups[idx].HostNames = append(groups[idx].HostNames, r.HostName)
			groups[idx].Endpoints = append(groups[idx].Endpoints, r.Endpoint)
			continue
		}
		groupMap[key] = len(groups)
		groups = append(groups, ClusterResultGroup{
			Key:       key,
			Status:    status,
			ExitCode:  r.ExitCode,
			Stdout:    r.Stdout,
			Stderr:    r.Stderr,
			Err:       r.Err,
			HostIDs:   []string{r.HostID},
			HostNames: []string{r.HostName},
			Endpoints: []string{r.Endpoint},
			Truncated: truncated,
		})
	}

	sort.SliceStable(groups, func(i, j int) bool {
		order := func(s string) int {
			switch s {
			case "fail":
				return 0
			case "skipped":
				return 1
			default:
				return 2
			}
		}
		oi, oj := order(groups[i].Status), order(groups[j].Status)
		if oi != oj {
			return oi < oj
		}
		return len(groups[i].HostIDs) > len(groups[j].HostIDs)
	})
	return groups
}

// NeutralizeSpreadsheetCell 防止 Excel / Sheets 公式注入（以 = + - @ 制表符或回车开头的单元格前置单引号）
func NeutralizeSpreadsheetCell(raw string) string {
	s := strings.ReplaceAll(raw, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@':
		return "'" + s
	}
	return s
}

// FormatClusterReportTSV 将集群执行结果导出为带公式注入防护的 TSV 表格文本
func FormatClusterReportTSV(cmd string, results []ClusterHostResult) string {
	var b strings.Builder
	b.WriteString("Host\tEndpoint\tStatus\tExitCode\tDurationMs\tError\tStdout\tStderr\n")
	for _, r := range results {
		status := "OK"
		if strings.HasPrefix(r.Err, "not started:") {
			status = "SKIPPED"
		} else if !r.Done || r.Err != "" || r.ExitCode != 0 {
			status = "FAIL"
		}
		cols := []string{
			NeutralizeSpreadsheetCell(r.HostName),
			NeutralizeSpreadsheetCell(r.Endpoint),
			status,
			strconv.Itoa(r.ExitCode),
			strconv.FormatInt(r.DurationMs, 10),
			NeutralizeSpreadsheetCell(r.Err),
			NeutralizeSpreadsheetCell(r.Stdout),
			NeutralizeSpreadsheetCell(r.Stderr),
		}
		b.WriteString(strings.Join(cols, "\t"))
		b.WriteByte('\n')
	}
	_ = cmd
	return b.String()
}

// FormatClusterReportJSON 将集群执行结果与聚合分组导出为结构化 JSON
func FormatClusterReportJSON(cmd string, results []ClusterHostResult) ([]byte, error) {
	payload := struct {
		GeneratedAt time.Time            `json:"generatedAt"`
		Command     string               `json:"command"`
		TotalHosts  int                  `json:"totalHosts"`
		Results     []ClusterHostResult  `json:"results"`
		Groups      []ClusterResultGroup `json:"groups"`
	}{
		GeneratedAt: time.Now().UTC(),
		Command:     strings.TrimSpace(cmd),
		TotalHosts:  len(results),
		Results:     results,
		Groups:      GroupClusterResults(results),
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

type clusterAuditEntry struct {
	Timestamp          time.Time          `json:"timestamp"`
	CommandSHA256      string             `json:"commandSha256"`
	CommandPreview     string             `json:"commandPreview,omitempty"`
	TotalHosts         int                `json:"totalHosts"`
	Succeeded          int                `json:"succeeded"`
	Failed             int                `json:"failed"`
	NotStarted         int                `json:"notStarted"`
	HaltedOnCanary     bool               `json:"haltedOnCanary"`
	AuthCircuitTripped bool               `json:"authCircuitTripped"`
	HaltReason         string             `json:"haltReason,omitempty"`
	Hosts              []clusterAuditHost `json:"hosts"`
}

type clusterAuditHost struct {
	HostID     string `json:"hostId"`
	Endpoint   string `json:"endpoint"`
	ExitCode   int    `json:"exitCode"`
	DurationMs int64  `json:"durationMs"`
	Err        string `json:"err,omitempty"`
}

var (
	reClusterAuthHeader = regexp.MustCompile(`(?i)\b(Authorization\s*:\s*(?:Bearer|Basic|Token)\s+|Bearer\s+|Basic\s+)([^\s"';,|&]+)`)
	reClusterURLCreds   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@"'` + "`" + `]+:)([^/\s@"'` + "`" + `]+)(@)`)
	reClusterKVSecret   = regexp.MustCompile(`(?i)(\b[A-Z0-9_]*(?:PASSWORD|PASSWD|TOKEN|API_KEY|APIKEY|SECRET|ACCESS_KEY|PRIVATE_KEY|AUTH_KEY|CLIENT_SECRET)\s*=\s*)(?:"[^"]*"|'[^']*'|[^\s;|&]+)`)
	reClusterFlagSecret = regexp.MustCompile(`(?i)(--?(?:password|passwd|pass|token|api-key|apikey|secret|auth-token|access-token)(?:=|\s+))(?:"[^"]*"|'[^']*'|[^\s;|&]+)`)
	reClusterSSHPass    = regexp.MustCompile(`(?i)(\bsshpass\s+-p\s*)(?:"[^"]*"|'[^']*'|[^\s;|&]+)`)
	reClusterCurlUser   = regexp.MustCompile(`(?i)(\bcurl\b[^\n]*?\s(?:-u|--user)(?:=|\s+))(?:"[^"]*"|'[^']*'|[^\s;|&]+)`)
	reClusterKnownTok   = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{12,}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})\b`)
)

// RedactClusterCommand 脱敏集群命令与错误文本中的密码、Token、Basic/Bearer 认证头及 URL 凭据
func RedactClusterCommand(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lo := strings.ToLower(s)
	if strings.Contains(lo, "bearer") || strings.Contains(lo, "basic") || strings.Contains(lo, "authorization") {
		s = reClusterAuthHeader.ReplaceAllString(s, "${1}[REDACTED]")
	}
	if strings.Contains(s, "://") && strings.Contains(s, "@") {
		s = reClusterURLCreds.ReplaceAllString(s, "${1}[REDACTED]${3}")
	}
	if strings.Contains(s, "=") {
		s = reClusterKVSecret.ReplaceAllString(s, "${1}[REDACTED]")
	}
	if strings.Contains(s, "-") {
		s = reClusterFlagSecret.ReplaceAllString(s, "${1}[REDACTED]")
		if strings.Contains(lo, "sshpass") {
			s = reClusterSSHPass.ReplaceAllString(s, "${1}[REDACTED]")
		}
		if strings.Contains(lo, "curl") {
			s = reClusterCurlUser.ReplaceAllString(s, "${1}[REDACTED]")
		}
	}
	if strings.Contains(s, "sk-") || strings.Contains(s, "gh") || strings.Contains(s, "glpat-") ||
		strings.Contains(s, "AKIA") || strings.Contains(s, "xox") || strings.Contains(s, "eyJ") {
		s = reClusterKnownTok.ReplaceAllString(s, "[REDACTED]")
	}
	return s
}

// AppendClusterAuditLog 以 0600 权限向本地 JSONL 审计日志追加一条脱敏的集群批量执行记录
func AppendClusterAuditLog(logPath, cmd string, redactCmd bool, sum ClusterPhasedSummary) error {
	if strings.TrimSpace(logPath) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	h := sha256.Sum256([]byte(cmd))
	entry := clusterAuditEntry{
		Timestamp:          time.Now().UTC(),
		CommandSHA256:      hex.EncodeToString(h[:]),
		TotalHosts:         len(sum.Results),
		NotStarted:         sum.NotStartedCount,
		HaltedOnCanary:     sum.HaltedOnCanary,
		AuthCircuitTripped: sum.AuthCircuitTripped,
		HaltReason:         sum.HaltReason,
		Hosts:              make([]clusterAuditHost, 0, len(sum.Results)),
	}
	if !redactCmd {
		preview := RedactClusterCommand(cmd)
		if len(preview) > 240 {
			preview = preview[:240] + "..."
		}
		entry.CommandPreview = preview
	}
	for _, r := range sum.Results {
		if r.Done && r.Err == "" && r.ExitCode == 0 {
			entry.Succeeded++
		} else if !strings.HasPrefix(r.Err, "not started:") {
			entry.Failed++
		}
		entry.Hosts = append(entry.Hosts, clusterAuditHost{
			HostID:     r.HostID,
			Endpoint:   r.Endpoint,
			ExitCode:   r.ExitCode,
			DurationMs: r.DurationMs,
			Err:        RedactClusterCommand(r.Err),
		})
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}
