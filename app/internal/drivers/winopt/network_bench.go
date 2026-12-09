package winopt

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// PingFunc 定义平台级单次 ICMP 探测函数（返回往返毫秒与是否成功）。
type PingFunc func(ctx context.Context, ip string, timeout time.Duration) (float64, bool)

// RunPingSeries 按固定间隔采样多包延迟，统计丢包率、均值、P95、最大与抖动。
func RunPingSeries(ctx context.Context, pingFn PingFunc, target string, count int, interval, timeout time.Duration) PingSummary {
	if pingFn == nil || strings.TrimSpace(target) == "" || count <= 0 {
		return PingSummary{Target: target}
	}
	var samples []float64
	sent, recv := 0, 0
	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			break
		}
		sent++
		if ms, ok := pingFn(ctx, target, timeout); ok {
			recv++
			samples = append(samples, ms)
		}
		if i < count-1 && interval > 0 {
			select {
			case <-ctx.Done():
				break
			case <-time.After(interval):
			}
		}
	}
	return SummarizePing(target, sent, recv, samples)
}

// SummarizePing 将原始 RTT 样本聚合为标准统计摘要。
func SummarizePing(target string, sent, recv int, samples []float64) PingSummary {
	st := PingSummary{
		Target:   target,
		Sent:     sent,
		Received: recv,
	}
	if sent > 0 {
		st.LossPct = round1(float64(sent-recv) / float64(sent) * 100.0)
	} else {
		st.LossPct = 100.0
	}
	if len(samples) == 0 {
		return st
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	st.MinMs = round2(sorted[0])
	st.MaxMs = round2(sorted[len(sorted)-1])
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	st.AvgMs = round2(sum / float64(len(sorted)))
	p95Idx := int(math.Ceil(float64(len(sorted))*0.95)) - 1
	if p95Idx < 0 {
		p95Idx = 0
	}
	if p95Idx >= len(sorted) {
		p95Idx = len(sorted) - 1
	}
	st.P95Ms = round2(sorted[p95Idx])
	if len(samples) > 1 {
		var jSum float64
		for i := 1; i < len(samples); i++ {
			jSum += math.Abs(samples[i] - samples[i-1])
		}
		st.JitterMs = round2(jSum / float64(len(samples)-1))
	}
	return st
}

// BenchmarkDNSServer 通过原生 UDP 53 发送轻量 A 记录查询，测量指定 DNS 服务器的平均响应耗时（零子进程）。
func BenchmarkDNSServer(ctx context.Context, serverIP string, domains []string, timeout time.Duration) float64 {
	if strings.TrimSpace(serverIP) == "" || len(domains) == 0 {
		return 0
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	addr := net.JoinHostPort(strings.TrimSpace(serverIP), "53")
	var times []float64
	tx := uint16(0x4120)
	for _, dom := range domains {
		if ctx.Err() != nil {
			break
		}
		tx++
		q := buildDNSQueryA(dom, tx)
		conn, err := net.DialTimeout("udp", addr, timeout)
		if err != nil {
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(timeout))
		start := time.Now()
		_, werr := conn.Write(q)
		if werr == nil {
			buf := make([]byte, 512)
			n, rerr := conn.Read(buf)
			elapsed := float64(time.Since(start).Microseconds()) / 1000.0
			if rerr == nil && n >= 12 {
				times = append(times, elapsed)
			}
		}
		_ = conn.Close()
	}
	if len(times) == 0 {
		return 0
	}
	var sum float64
	for _, t := range times {
		sum += t
	}
	return round2(sum / float64(len(times)))
}

func buildDNSQueryA(domain string, txID uint16) []byte {
	buf := make([]byte, 12, 64)
	binary.BigEndian.PutUint16(buf[0:2], txID)
	binary.BigEndian.PutUint16(buf[2:4], 0x0100) // Standard query, RD=1
	binary.BigEndian.PutUint16(buf[4:6], 1)      // QDCOUNT=1
	for _, label := range strings.Split(strings.Trim(domain, "."), ".") {
		if len(label) == 0 || len(label) > 63 {
			continue
		}
		buf = append(buf, byte(len(label)))
		buf = append(buf, []byte(label)...)
	}
	buf = append(buf, 0x00, 0x00, 0x01, 0x00, 0x01) // QTYPE=A, QCLASS=IN
	return buf
}

// EvaluateBufferbloatGrade 按下载满载延迟增量判定 Bufferbloat 评级。
func EvaluateBufferbloatGrade(deltaMs float64) string {
	switch {
	case deltaMs <= 5:
		return "A+"
	case deltaMs <= 20:
		return "A"
	case deltaMs <= 60:
		return "B"
	case deltaMs <= 150:
		return "C"
	default:
		return "D"
	}
}

// ClassifyLinkBottleneck 结合实测下载速率与物理网卡协商速率，判断是否触及百兆网线/Wi-Fi 或宽带上限。
func ClassifyLinkBottleneck(peakMbps float64, linkMbps int, isWiFi bool) string {
	if peakMbps <= 0 || linkMbps <= 0 {
		return "healthy"
	}
	if !isWiFi && linkMbps <= 100 && peakMbps >= 80 {
		return "cable_100m"
	}
	if isWiFi && peakMbps >= float64(linkMbps)*0.55 {
		return "wifi_limit"
	}
	if peakMbps < float64(linkMbps)*0.75 {
		return "isp_or_router"
	}
	return "healthy"
}

// RunBufferbloatTest 在直连物理线路（绕过系统代理、流式丢弃不写盘）执行短时并发下载，并同步探测网关与公网延迟恶化。
func RunBufferbloatTest(ctx context.Context, pingFn PingFunc, candidateURLs []string, gatewayIP, wanIP string, idleWanAvgMs float64, linkMbps int, isWiFi bool, duration time.Duration, streams int) BufferbloatSummary {
	res := BufferbloatSummary{
		IdleWanAvgMs: idleWanAvgMs,
		Grade:        "-",
	}
	if duration <= 0 {
		duration = 6 * time.Second
	}
	if streams <= 0 {
		streams = 4
	}
	if len(candidateURLs) == 0 {
		candidateURLs = []string{
			"https://dldir1v6.qq.com/weixin/Windows/WeChatSetup.exe",
			"https://mirrors.aliyun.com/ubuntu/ls-lR.gz",
			"https://mirrors.tuna.tsinghua.edu.cn/ubuntu/ls-lR.gz",
			"https://speed.cloudflare.com/__down?bytes=100000000",
		}
	}

	transport := &http.Transport{
		Proxy:               nil, // 直连物理线路测真实 Bufferbloat
		MaxIdleConnsPerHost: streams + 2,
		DisableCompression:  true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	// 1. 快速探测首个可达大文件源
	var chosenURL string
	for _, u := range candidateURLs {
		pCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		req, err := http.NewRequestWithContext(pCtx, http.MethodGet, u, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
		resp, err := client.Do(req)
		if err == nil {
			ok := resp.StatusCode >= 200 && resp.StatusCode < 300 && (resp.ContentLength <= 0 || resp.ContentLength > 5*1024*1024)
			_ = resp.Body.Close()
			cancel()
			if ok {
				chosenURL = u
				break
			}
		} else {
			cancel()
		}
	}
	if chosenURL == "" {
		res.Error = "no reachable download endpoint"
		return res
	}
	res.TestURL = chosenURL

	runCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()

	var totalBytes atomic.Int64
	var peakMbps atomic.Int64 // scaled x100
	var gwMu, wanMu sync.Mutex
	var gwSamples, wanSamples []float64
	var gwSent, gwRecv, wanSent, wanRecv int

	var wg sync.WaitGroup
	// 并发 Ping 采集
	if pingFn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-runCtx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			for runCtx.Err() == nil {
				if gatewayIP != "" {
					gwMu.Lock()
					gwSent++
					gwMu.Unlock()
					if ms, ok := pingFn(runCtx, gatewayIP, 900*time.Millisecond); ok {
						gwMu.Lock()
						gwRecv++
						gwSamples = append(gwSamples, ms)
						gwMu.Unlock()
					}
				}
				if wanIP != "" {
					wanMu.Lock()
					wanSent++
					wanMu.Unlock()
					if ms, ok := pingFn(runCtx, wanIP, 900*time.Millisecond); ok {
						wanMu.Lock()
						wanRecv++
						wanSamples = append(wanSamples, ms)
						wanMu.Unlock()
					}
				}
				select {
				case <-runCtx.Done():
					return
				case <-time.After(200 * time.Millisecond):
				}
			}
		}()
	}

	// 每秒峰值速率采样
	wg.Add(1)
	go func() {
		defer wg.Done()
		var prev int64
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				cur := totalBytes.Load()
				mbps := float64(cur-prev) * 8.0 / 1_000_000.0
				prev = cur
				scaled := int64(mbps * 100)
				for {
					old := peakMbps.Load()
					if scaled <= old || peakMbps.CompareAndSwap(old, scaled) {
						break
					}
				}
			}
		}
	}()

	start := time.Now()
	// 并发下载流（仅写入内存缓冲后丢弃，零落盘）
	var dlWG sync.WaitGroup
	for i := 0; i < streams; i++ {
		dlWG.Add(1)
		go func() {
			defer dlWG.Done()
			buf := make([]byte, 64*1024)
			for runCtx.Err() == nil {
				req, err := http.NewRequestWithContext(runCtx, http.MethodGet, chosenURL, nil)
				if err != nil {
					return
				}
				req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
				resp, err := client.Do(req)
				if err != nil {
					if runCtx.Err() != nil {
						return
					}
					time.Sleep(100 * time.Millisecond)
					continue
				}
				for runCtx.Err() == nil {
					n, rerr := resp.Body.Read(buf)
					if n > 0 {
						totalBytes.Add(int64(n))
					}
					if rerr != nil {
						if rerr == io.EOF {
							break
						}
						break
					}
				}
				_ = resp.Body.Close()
			}
		}()
	}

	dlWG.Wait()
	cancel()
	wg.Wait()
	elapsed := time.Since(start).Seconds()

	bytesRead := totalBytes.Load()
	if bytesRead <= 0 || elapsed <= 0 {
		res.Error = "download produced 0 bytes"
		return res
	}
	res.Tested = true
	res.AvgMbps = round2(float64(bytesRead) * 8.0 / (elapsed * 1_000_000.0))
	res.PeakMbps = round2(float64(peakMbps.Load()) / 100.0)
	if res.PeakMbps < res.AvgMbps {
		res.PeakMbps = res.AvgMbps
	}
	res.LoadedGateway = SummarizePing(gatewayIP, gwSent, gwRecv, gwSamples)
	res.LoadedWan = SummarizePing(wanIP, wanSent, wanRecv, wanSamples)
	res.LoadedWanAvgMs = res.LoadedWan.AvgMs
	delta := res.LoadedWanAvgMs - idleWanAvgMs
	if delta < 0 {
		delta = 0
	}
	res.DeltaMs = round2(delta)
	res.Grade = EvaluateBufferbloatGrade(res.DeltaMs)
	res.BottleneckHint = ClassifyLinkBottleneck(res.PeakMbps, linkMbps, isWiFi)
	return res
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
