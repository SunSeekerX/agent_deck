package netcheck

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSpeedTestOfflineDeterministicDownloadAndUpload(t *testing.T) {
	chunk := makeIncompressibleBlock(256 * 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/trace":
			_, _ = w.Write([]byte("ip=203.0.113.10\nloc=SG\ncolo=SIN\n"))
		case "/ping":
			w.WriteHeader(http.StatusOK)
		case "/down":
			w.Header().Set("Content-Type", "application/octet-stream")
			for i := 0; i < 40; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		case "/up":
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	node := SpeedNode{
		ID:             "local_mock",
		Name:           "本地模拟高速节点",
		Region:         "Local",
		SupportsUpload: true,
		PingURL:        srv.URL + "/ping",
		TraceURL:       srv.URL + "/trace",
		DownloadURLs:   []string{srv.URL + "/down"},
		UploadURL:      srv.URL + "/up",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	progressHits := 0
	res := RunSpeedTest(ctx, SpeedOptions{
		Node:   node,
		Preset: PresetLight,
		Mode:   ProxyDirect,
	}, func(p SpeedProgress) {
		progressHits++
	})

	if res.Phase != PhaseDone {
		t.Fatalf("expected PhaseDone, got phase=%s err=%s", res.Phase, res.ErrorMsg)
	}
	if res.ServerEdge != "SIN (SG)" || res.ClientIP != "203.0.113.10" {
		t.Fatalf("expected trace edge/ip parsed, got edge=%q ip=%q", res.ServerEdge, res.ClientIP)
	}
	if res.DownloadMbps <= 0 || res.DownloadedBytes <= 0 {
		t.Fatalf("expected positive download throughput, got mbps=%.2f bytes=%d", res.DownloadMbps, res.DownloadedBytes)
	}
	if res.UploadMbps <= 0 || res.UploadedBytes <= 0 {
		t.Fatalf("expected positive upload throughput, got mbps=%.2f bytes=%d", res.UploadMbps, res.UploadedBytes)
	}
	if progressHits == 0 {
		t.Fatal("expected progress callbacks emitted")
	}

	txt := FormatSpeedReport(res)
	if !strings.Contains(txt, "本地模拟高速节点") || !strings.Contains(txt, "SIN (SG)") {
		t.Fatalf("unexpected speed report: %s", txt)
	}
}

func TestBuildCustomSpeedNodeValidation(t *testing.T) {
	n, err := BuildCustomSpeedNode("mirrors.huaweicloud.com/test.bin")
	if err != nil || n.ID != "custom" || n.DownloadURLs[0] != "https://mirrors.huaweicloud.com/test.bin" {
		t.Fatalf("unexpected custom node: %+v err=%v", n, err)
	}
	if _, err := BuildCustomSpeedNode("ftp://bad.host/file"); err == nil {
		t.Fatal("expected ftp scheme rejected")
	}
}

func TestSpeedTestCancelImmediate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(150 * time.Millisecond)
		cancel()
	}()

	res := RunSpeedTest(ctx, SpeedOptions{
		Node: SpeedNode{
			ID:           "slow",
			Name:         "Slow",
			PingURL:      srv.URL,
			DownloadURLs: []string{srv.URL},
		},
		Preset: PresetLight,
		Mode:   ProxyDirect,
	}, nil)
	if res.Phase != PhaseCanceled {
		t.Fatalf("expected PhaseCanceled, got %s (%s)", res.Phase, res.ErrorMsg)
	}
}

func TestSpeedTestCompressedResponseCountsWireBytesOnly(t *testing.T) {
	// #14 服务端强制返回高度压缩的 gzip 响应（约 20KB 压缩体解压后 20MB），验证仅统计真实线上字节而不虚增
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	zeros := make([]byte, 1<<20)
	for i := 0; i < 8; i++ {
		_, _ = gw.Write(zeros)
	}
	_ = gw.Close()
	wirePayload := gzBuf.Bytes()

	var sawIdentity atomic.Bool
	var servedWire atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ping":
			w.WriteHeader(http.StatusOK)
		case "/down":
			if strings.EqualFold(r.Header.Get("Accept-Encoding"), "identity") {
				sawIdentity.Store(true)
			}
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Type", "application/octet-stream")
			n, _ := w.Write(wirePayload)
			servedWire.Add(int64(n))
		}
	}))
	defer srv.Close()

	client, err := BuildSpeedHTTPClient("", 4)
	if err != nil {
		t.Fatal(err)
	}
	spec := GetSpeedPresetSpec(PresetLight)
	spec.Threads = 1
	spec.DownloadDuration = 350 * time.Millisecond
	spec.MaxDownloadBytes = 2 << 20

	_, _, counted, _, derr := measureDownloadSpeed(context.Background(), client, srv.URL+"/down", spec, nil)
	if derr != nil {
		t.Fatalf("unexpected download error: %v", derr)
	}
	if !sawIdentity.Load() {
		t.Fatal("expected Accept-Encoding: identity header sent on speedtest download")
	}
	wire := servedWire.Load()
	if counted > wire+64*1024 {
		t.Fatalf("compressed response inflated counted bytes: counted=%d wire=%d", counted, wire)
	}
}

func TestSpeedTestUploadRejectedReturnsError(t *testing.T) {
	// #15 所有上传请求均返回 HTTP 413 时不得报 PhaseDone 或给出正数上传速率
	chunk := makeIncompressibleBlock(128 * 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ping":
			w.WriteHeader(http.StatusOK)
		case "/down":
			for i := 0; i < 8; i++ {
				_, _ = w.Write(chunk)
			}
		case "/up":
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
	}))
	defer srv.Close()

	res := RunSpeedTest(context.Background(), SpeedOptions{
		Node: SpeedNode{
			ID:             "reject_up",
			Name:           "Reject Upload Mock",
			SupportsUpload: true,
			PingURL:        srv.URL + "/ping",
			DownloadURLs:   []string{srv.URL + "/down"},
			UploadURL:      srv.URL + "/up",
		},
		Preset: PresetLight,
		Mode:   ProxyDirect,
	}, nil)
	if res.Phase != PhaseError {
		t.Fatalf("expected PhaseError when all uploads rejected with 413, got phase=%s err=%q", res.Phase, res.ErrorMsg)
	}
	if res.UploadedBytes != 0 || res.UploadMbps != 0 {
		t.Fatalf("expected 0 upload bytes/mbps on rejected uploads, got bytes=%d mbps=%.2f", res.UploadedBytes, res.UploadMbps)
	}
	if res.ErrorMsg == "" {
		t.Fatal("expected non-empty ErrorMsg when upload rejected")
	}
}

func TestDualSpeedTestBothFailReturnsError(t *testing.T) {
	// #16 双测直连与代理两轮均失败时，RunDualSpeedTest 必须返回非空错误
	badNode := SpeedNode{
		ID:           "dead",
		Name:         "Dead Node",
		PingURL:      "http://127.0.0.1:1/ping",
		DownloadURLs: []string{"http://127.0.0.1:1/down"},
	}
	comp, err := RunDualSpeedTest(context.Background(), badNode, PresetLight, ProxyCustom, "http://127.0.0.1:1", nil)
	if err == nil {
		t.Fatalf("expected error when both direct and proxy speedtest rounds fail, got comp=%+v", comp)
	}
	if comp.Direct.Phase != PhaseError || comp.Proxy.Phase != PhaseError {
		t.Fatalf("expected both rounds PhaseError, got direct=%s proxy=%s", comp.Direct.Phase, comp.Proxy.Phase)
	}
}

func TestLightPresetTotalCapWithin60MiB(t *testing.T) {
	// #17 轻量档下载+上传合计流量软上限不得超出界面承诺的 60 MiB
	spec := GetSpeedPresetSpec(PresetLight)
	if total := spec.MaxDownloadBytes + spec.MaxUploadBytes; total > 60<<20 {
		t.Fatalf("expected light preset total cap <= 60 MiB, got down=%d + up=%d = %d", spec.MaxDownloadBytes, spec.MaxUploadBytes, total)
	}
}

// 复核 #5：上传阶段服务端读取数据但超时未返回任何 2xx/3xx 响应（acceptedReqs=0）时，必须返回错误与 0 速率
func TestSpeedTestUploadTimeoutWithoutResponseReturnsError(t *testing.T) {
	var received atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		received.Add(n)
		// 故意挂起直到客户端测速窗口超时取消，不返回任何 HTTP 成功状态
		<-r.Context().Done()
	}))
	defer srv.Close()

	client, err := BuildSpeedHTTPClient("", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()

	spec := SpeedPresetSpec{
		ID:               PresetLight,
		Threads:          1,
		UploadDuration:   250 * time.Millisecond,
		MaxUploadBytes:   4 << 20,
		UploadChunkBytes: 1 << 20,
	}
	avg, peak, total, uerr := measureUploadSpeed(context.Background(), client, srv.URL+"/up", spec, nil)
	if uerr == nil {
		t.Fatalf("expected error when 0 upload responses were accepted, got avg=%.2f peak=%.2f total=%d err=nil (serverReceived=%d)",
			avg, peak, total, received.Load())
	}
	if avg != 0 || peak != 0 || total != 0 {
		t.Fatalf("expected 0 upload metrics with 0 accepted responses, got avg=%.2f peak=%.2f total=%d", avg, peak, total)
	}
}

// 复核 #6：失败/被拒上传不得将已消耗物理流量退还预算，服务端实收总字节必须严格 <= MaxUploadBytes
func TestSpeedTestRejectedUploadDoesNotRefundPhysicalBudget(t *testing.T) {
	var physicalBodyBytes atomic.Int64
	var reqCount atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		physicalBodyBytes.Add(n)
		if reqCount.Add(1) == 1 {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := BuildSpeedHTTPClient("", 4)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()

	const budget = int64(6 << 20)
	spec := SpeedPresetSpec{
		ID:               PresetLight,
		Threads:          2,
		UploadDuration:   3 * time.Second,
		MaxUploadBytes:   budget,
		UploadChunkBytes: 2 << 20,
	}
	_, _, counted, _ := measureUploadSpeed(context.Background(), client, srv.URL+"/up", spec, nil)
	gotPhysical := physicalBodyBytes.Load()
	if gotPhysical > budget {
		t.Fatalf("rejected upload refunded physical traffic budget: physical_bytes=%d > budget=%d (counted=%d)", gotPhysical, budget, counted)
	}
	if counted > 4<<20 {
		t.Fatalf("expected counted valid bytes <= 4 MiB (excluding 2 MiB rejected request), got %d", counted)
	}
}

// 复核 #8（测速侧）：命中 NO_PROXY 直连测速时，EffectiveProxy 应清为空而非残留代理地址
func TestSpeedTestBypassedProxyClearsEffectiveProxy(t *testing.T) {
	chunk := makeIncompressibleBlock(64 * 1024)
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ping":
			w.WriteHeader(http.StatusOK)
		case "/down":
			for i := 0; i < 8; i++ {
				_, _ = w.Write(chunk)
			}
		}
	}))
	defer targetSrv.Close()

	var proxyHits atomic.Int32
	trapProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer trapProxy.Close()

	t.Setenv("HTTP_PROXY", trapProxy.URL)
	t.Setenv("HTTPS_PROXY", trapProxy.URL)
	t.Setenv("ALL_PROXY", "")
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")

	res := RunSpeedTest(context.Background(), SpeedOptions{
		Node: SpeedNode{
			ID:           "local_bypass",
			Name:         "Local Bypass",
			PingURL:      targetSrv.URL + "/ping",
			DownloadURLs: []string{targetSrv.URL + "/down"},
		},
		Preset: PresetLight,
		Mode:   ProxyAuto,
	}, nil)
	if proxyHits.Load() != 0 {
		t.Fatalf("expected 0 trap proxy hits for bypassed speedtest, got %d", proxyHits.Load())
	}
	if res.Phase != PhaseDone {
		t.Fatalf("expected PhaseDone, got phase=%s err=%q", res.Phase, res.ErrorMsg)
	}
	if res.EffectiveProxy != "" {
		t.Fatalf("expected bypassed direct speedtest EffectiveProxy empty, got %q", res.EffectiveProxy)
	}
}

func TestReadOnlyRealSpeedTestSmoke(t *testing.T) {
	if os.Getenv("AGENT_DECK_REAL_SPEED_SMOKE") != "1" {
		t.Skip("set AGENT_DECK_REAL_SPEED_SMOKE=1 for real bandwidth speedtest smoke")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	// 1. Cloudflare 轻量上下行实测
	cf, _ := FindSpeedNode("cloudflare")
	resCF := RunSpeedTest(ctx, SpeedOptions{
		Node:   cf,
		Preset: PresetLight,
		Mode:   ProxyAuto,
	}, nil)
	t.Logf("REAL_SPEED_CF phase=%s edge=%q ping=%.1fms(min=%.1fms,jitter=%.1fms) down=%.2fMbps(peak=%.2f,%.1fMB) up=%.2fMbps(peak=%.2f,%.1fMB) err=%q",
		resCF.Phase, resCF.ServerEdge, resCF.PingMs, resCF.MinPingMs, resCF.JitterMs,
		resCF.DownloadMbps, resCF.PeakDownMbps, float64(resCF.DownloadedBytes)/(1<<20),
		resCF.UploadMbps, resCF.PeakUpMbps, float64(resCF.UploadedBytes)/(1<<20), resCF.ErrorMsg)
	if resCF.Phase != PhaseDone || resCF.DownloadMbps <= 0 {
		t.Fatalf("real Cloudflare speedtest failed: %+v", resCF)
	}

	// 2. 国内腾讯云 BGP 镜像轻量下行实测
	tc, _ := FindSpeedNode("tencent")
	resTC := RunSpeedTest(ctx, SpeedOptions{
		Node:   tc,
		Preset: PresetLight,
		Mode:   ProxyDirect,
	}, nil)
	t.Logf("REAL_SPEED_TENCENT phase=%s ping=%.1fms(jitter=%.1fms) down=%.2fMbps(peak=%.2f,%.1fMB) err=%q",
		resTC.Phase, resTC.PingMs, resTC.JitterMs, resTC.DownloadMbps, resTC.PeakDownMbps, float64(resTC.DownloadedBytes)/(1<<20), resTC.ErrorMsg)
	if resTC.Phase != PhaseDone || resTC.DownloadMbps <= 0 {
		t.Fatalf("real Tencent mirror speedtest failed: %+v", resTC)
	}
}
