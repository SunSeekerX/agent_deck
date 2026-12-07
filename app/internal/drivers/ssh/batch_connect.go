package sshcore

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// MaxBatchConnectConcurrency 限制批量连接并发登录数为 4，防止触发 OpenSSH MaxStartups 丢包
	MaxBatchConnectConcurrency = 4
	// BatchConnectWarnThreshold 超过该数量时建议界面二次确认
	BatchConnectWarnThreshold = 10
	// MaxBatchConnectLimit 单次批量连接上限
	MaxBatchConnectLimit = 50
)

// BatchConnectPlan 描述经去重、排除生产环境与上限截断后的批量连接计划
type BatchConnectPlan struct {
	Targets           []HostProfile `json:"targets"`
	ExcludedProdCount int           `json:"excludedProdCount"`
	ExcludedNonSSH    int           `json:"excludedNonSsh"`
	TruncatedCount    int           `json:"truncatedCount"`
	NeedsLargeConfirm bool          `json:"needsLargeConfirm"`
}

// BatchConnectResult 记录单台主机在限流批量连接中的结果
type BatchConnectResult struct {
	Host       HostProfile `json:"host"`
	Connected  bool        `json:"connected"`
	Skipped    bool        `json:"skipped"`
	Err        string      `json:"err,omitempty"`
	AuthFailed bool        `json:"authFailed"`
}

// BatchConnectSummary 汇总批量限流连接结果及是否因认证失败自动暂停队列
type BatchConnectSummary struct {
	Results           []BatchConnectResult `json:"results"`
	ConnectedCount    int                  `json:"connectedCount"`
	FailedCount       int                  `json:"failedCount"`
	SkippedCount      int                  `json:"skippedCount"`
	PausedOnAuthError bool                 `json:"pausedOnAuthError"`
	FirstAuthErrHost  string               `json:"firstAuthErrHost,omitempty"`
}

// PlanBatchConnect 构建防账号锁定的批量连接计划（默认自动排除 PROD 主机与 RDP 外部客户端）
func PlanBatchConnect(hosts []HostProfile, includeProd bool) BatchConnectPlan {
	return planBatchConnect(hosts, includeProd, false)
}

// PlanFolderConnect includes the non-SSH protocols offered by the host tree.
func PlanFolderConnect(hosts []HostProfile, includeProd bool) BatchConnectPlan {
	return planBatchConnect(hosts, includeProd, true)
}

func planBatchConnect(hosts []HostProfile, includeProd, allProtocols bool) BatchConnectPlan {
	var (
		plan BatchConnectPlan
		seen = map[string]bool{}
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

		if !allProtocols && h.EffectiveProtocol() != ProtocolSSH {
			plan.ExcludedNonSSH++
			continue
		}
		if !includeProd && strings.EqualFold(strings.TrimSpace(h.EnvTier), "prod") {
			plan.ExcludedProdCount++
			continue
		}
		if len(plan.Targets) >= MaxBatchConnectLimit {
			plan.TruncatedCount++
			continue
		}
		plan.Targets = append(plan.Targets, h)
	}
	plan.NeedsLargeConfirm = len(plan.Targets) > BatchConnectWarnThreshold
	return plan
}

// RunBatchConnect 以最大 4 路并发有序拨号；一旦任一主机出现认证失败即刻熔断暂停剩余队列，防止误锁 AD/PAM 账号
func RunBatchConnect(
	ctx context.Context,
	plan BatchConnectPlan,
	dialFn func(ctx context.Context, h HostProfile) error,
	onProgress func(res BatchConnectResult),
) BatchConnectSummary {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(plan.Targets) == 0 {
		return BatchConnectSummary{}
	}

	results := make([]BatchConnectResult, len(plan.Targets))
	workerCnt := MaxBatchConnectConcurrency
	if len(plan.Targets) < workerCnt {
		workerCnt = len(plan.Targets)
	}
	var (
		wg             sync.WaitGroup
		cbMu           sync.Mutex
		nextIdx        atomic.Int64
		authPaused     atomic.Bool
		firstHostMu    sync.Mutex
		firstHost      string
		runCtx, cancel = context.WithCancel(ctx)
	)
	defer cancel()

	for w := 0; w < workerCnt; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(plan.Targets) {
					return
				}
				target := plan.Targets[idx]
				if runCtx.Err() != nil || authPaused.Load() {
					res := BatchConnectResult{Host: target, Skipped: true}
					cbMu.Lock()
					results[idx] = res
					if onProgress != nil {
						onProgress(res)
					}
					cbMu.Unlock()
					continue
				}

				err := dialFn(runCtx, target)
				res := BatchConnectResult{Host: target}
				if err == nil {
					res.Connected = true
				} else {
					res.Err = err.Error()
					if IsSSHAuthError(res.Err) {
						res.AuthFailed = true
						if authPaused.CompareAndSwap(false, true) {
							firstHostMu.Lock()
							firstHost = firstNonEmptyStr(target.Name, target.Host)
							firstHostMu.Unlock()
							cancel()
						}
					}
				}
				cbMu.Lock()
				results[idx] = res
				if onProgress != nil {
					onProgress(res)
				}
				cbMu.Unlock()
			}
		}()
	}
	wg.Wait()

	var sum BatchConnectSummary
	sum.Results = results
	sum.PausedOnAuthError = authPaused.Load()
	sum.FirstAuthErrHost = firstHost
	for _, r := range results {
		switch {
		case r.Connected:
			sum.ConnectedCount++
		case r.Skipped:
			sum.SkippedCount++
		default:
			sum.FailedCount++
		}
	}
	return sum
}
