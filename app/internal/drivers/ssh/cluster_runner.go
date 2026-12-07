package sshcore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
	"golang.org/x/crypto/ssh"
)

const (
	defaultClusterConcurrency = 6
	maxClusterConcurrency     = 32
	defaultClusterTimeoutSec  = 30
	maxClusterStreamBytes     = 512 * 1024
)

// ClusterExecOptions 控制文件夹级多机并发执行器的命令、超时与并发度
type ClusterExecOptions struct {
	Command     string `json:"command"`
	TimeoutSec  int    `json:"timeoutSec"`
	Concurrency int    `json:"concurrency"`
}

// ClusterHostResult 记录单台主机在批量并发执行中的结果、输出、退出码与耗时
type ClusterHostResult struct {
	HostID     string `json:"hostId"`
	HostName   string `json:"hostName"`
	Endpoint   string `json:"endpoint"`
	ExitCode   int    `json:"exitCode"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	Err        string `json:"err,omitempty"`
	DurationMs int64  `json:"durationMs"`
	Done       bool   `json:"done"`
}

// limitedBuffer 限制单机输出缓存上限并保证并发读写安全，防止异常刷屏命令导致内存暴涨
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	remain := b.max - b.buf.Len()
	if remain > 0 {
		if len(p) <= remain {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:remain])
			b.truncated = true
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if b.truncated {
		return s + "\n...[output truncated]"
	}
	return s
}

// RunClusterCommand 使用信号量并发在多台主机上复用 SSH 连接执行同一命令，支持逐台独立超时、实时进度回调与随时取消
func RunClusterCommand(ctx context.Context, pool *Pool, hosts []HostProfile, opts ClusterExecOptions, onProgress func(res ClusterHostResult)) []ClusterHostResult {
	if len(hosts) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = defaultClusterConcurrency
	}
	if concurrency > maxClusterConcurrency {
		concurrency = maxClusterConcurrency
	}
	timeoutSec := opts.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultClusterTimeoutSec
	}
	timeout := time.Duration(timeoutSec) * time.Second
	cmd := strings.TrimSpace(opts.Command)

	results := make([]ClusterHostResult, len(hosts))
	sem := make(chan struct{}, concurrency)
	var (
		wg   sync.WaitGroup
		cbMu sync.Mutex
	)

	emit := func(idx int, res ClusterHostResult) {
		results[idx] = res
		if onProgress != nil {
			cbMu.Lock()
			onProgress(res)
			cbMu.Unlock()
		}
	}

	for idx, host := range hosts {
		wg.Add(1)
		go func(i int, h HostProfile) {
			defer wg.Done()

			base := ClusterHostResult{
				HostID:   h.ID,
				HostName: h.Name,
				Endpoint: h.EndpointLabel(),
				ExitCode: -1,
				Done:     true,
			}
			if base.HostName == "" {
				base.HostName = h.Host
			}
			if cmd == "" {
				base.Err = i18n.NewError("t_err_ssh_cluster_cmd_empty", "Cluster command cannot be empty", nil, nil).Error()
				emit(i, base)
				return
			}
			if pool == nil {
				base.Err = i18n.NewError("t_err_ssh_not_ready", "SSH connection is not ready", nil, nil).Error()
				emit(i, base)
				return
			}

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				base.Err = ctx.Err().Error()
				emit(i, base)
				return
			}

			if err := ctx.Err(); err != nil {
				base.Err = err.Error()
				emit(i, base)
				return
			}

			started := time.Now()
			res := runSingleClusterHost(ctx, pool, h, cmd, timeout)
			res.DurationMs = time.Since(started).Milliseconds()
			res.Done = true
			emit(i, res)
		}(idx, host)
	}

	wg.Wait()
	return results
}

func runSingleClusterHost(parent context.Context, pool *Pool, h HostProfile, cmd string, timeout time.Duration) ClusterHostResult {
	res := ClusterHostResult{
		HostID:   h.ID,
		HostName: h.Name,
		Endpoint: h.EndpointLabel(),
		ExitCode: -1,
	}
	if res.HostName == "" {
		res.HostName = h.Host
	}

	hostCtx, cancel := context.WithTimeout(WithInteractiveAuth(parent, false), timeout)
	defer cancel()

	lease, err := pool.Acquire(hostCtx, h)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	defer pool.Release(lease.HostID, false)

	sess, err := lease.NewAuxiliarySession(hostCtx)
	if err != nil {
		res.Err = err.Error()
		return res
	}
	defer func() { go func() { _ = sess.Close() }() }()

	stdoutBuf := &limitedBuffer{max: maxClusterStreamBytes}
	stderrBuf := &limitedBuffer{max: maxClusterStreamBytes}
	sess.Stdout = stdoutBuf
	sess.Stderr = stderrBuf

	runDone := make(chan error, 1)
	go func() {
		runDone <- sess.Run(cmd)
	}()

	select {
	case <-hostCtx.Done():
		_ = sess.Close()
		res.Stdout = stdoutBuf.String()
		res.Stderr = stderrBuf.String()
		res.Err = hostCtx.Err().Error()
		res.ExitCode = -1
		return res

	case runErr := <-runDone:
		res.Stdout = stdoutBuf.String()
		res.Stderr = stderrBuf.String()
		if runErr == nil {
			res.ExitCode = 0
			return res
		}
		var exitErr *ssh.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitStatus()
			res.Err = runErr.Error()
			return res
		}
		res.ExitCode = -1
		res.Err = runErr.Error()
		return res
	}
}

// FormatClusterReportMarkdown 将批量多机执行结果格式化为结构化 Markdown 运维巡检报告
func FormatClusterReportMarkdown(cmd string, results []ClusterHostResult) string {
	succeeded := 0
	failed := 0
	for _, r := range results {
		if r.Done && r.Err == "" && r.ExitCode == 0 {
			succeeded++
		} else {
			failed++
		}
	}

	var b strings.Builder
	b.WriteString("# Cluster Execution Report\n\n")
	fmt.Fprintf(&b, "- Generated: %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(&b, "- Hosts: %d total (%d succeeded, %d failed)\n\n", len(results), succeeded, failed)
	b.WriteString("## Command\n\n```sh\n")
	b.WriteString(strings.TrimSpace(cmd))
	b.WriteString("\n```\n\n")

	b.WriteString("## Summary\n\n")
	b.WriteString("| Host | Endpoint | Status | Exit Code | Duration |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: |\n")
	for _, r := range results {
		status := "OK"
		if !r.Done || r.Err != "" || r.ExitCode != 0 {
			status = "FAIL"
		}
		fmt.Fprintf(&b, "| %s | `%s` | %s | %d | %d ms |\n",
			escapeMarkdownCell(r.HostName),
			escapeMarkdownCell(r.Endpoint),
			status,
			r.ExitCode,
			r.DurationMs,
		)
	}

	b.WriteString("\n## Host Details\n")
	for _, r := range results {
		fmt.Fprintf(&b, "\n### %s (`%s`)\n\n", r.HostName, r.Endpoint)
		fmt.Fprintf(&b, "- Exit Code: `%d` | Duration: `%d ms`\n", r.ExitCode, r.DurationMs)
		if strings.TrimSpace(r.Err) != "" {
			fmt.Fprintf(&b, "- Error: `%s`\n", strings.ReplaceAll(strings.TrimSpace(r.Err), "`", "'"))
		}
		if strings.TrimSpace(r.Stdout) != "" {
			b.WriteString("\n**Stdout**\n\n")
			writeSafeMarkdownFence(&b, r.Stdout)
		}
		if strings.TrimSpace(r.Stderr) != "" {
			b.WriteString("\n**Stderr**\n\n")
			writeSafeMarkdownFence(&b, r.Stderr)
		}
	}
	return b.String()
}

func escapeMarkdownCell(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.TrimSpace(s)
}

func writeSafeMarkdownFence(b *strings.Builder, body string) {
	fence := "```"
	if strings.Contains(body, "```") {
		fence = "~~~~"
	}
	b.WriteString(fence + "text\n")
	b.WriteString(strings.TrimRight(body, "\r\n"))
	b.WriteString("\n" + fence + "\n")
}
