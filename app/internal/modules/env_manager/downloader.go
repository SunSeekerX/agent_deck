package envmgr

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/kit/i18n"
)

// NVMLsEntry 描述 `nvm ls` 单行解析出的已安装 Node.js 版本及其激活状态
type NVMLsEntry struct {
	Version string
	Active  bool
}

// ParseNVMLsOutput 解析 `nvm ls` 原始输出（兼容 `* 26.13.1 (Currently using 64-bit executable)` 格式）
func ParseNVMLsOutput(raw string) []NVMLsEntry {
	seen := map[string]bool{}
	var out []NVMLsEntry
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if s == "" {
			continue
		}
		active := false
		if strings.HasPrefix(s, "*") {
			active = true
			s = strings.TrimSpace(strings.TrimPrefix(s, "*"))
		}
		fields := strings.Fields(s)
		if len(fields) == 0 {
			continue
		}
		ver := ExtractVersion(fields[0])
		if ver == "" || seen[ver] {
			continue
		}
		seen[ver] = true
		out = append(out, NVMLsEntry{Version: ver, Active: active})
	}
	return out
}

// ParseNVMLsAvailable 解析 `nvm ls available` 表格输出，提取 LTS 与 CURRENT 列中的可用版本
func ParseNVMLsAvailable(raw string) []RemoteVersion {
	var ltsVers, curVers []string
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if !strings.HasPrefix(s, "|") || strings.Contains(s, "---") || strings.Contains(strings.ToUpper(s), "CURRENT") {
			continue
		}
		cols := strings.Split(s, "|")
		// cols[0]="" | cols[1]=CURRENT | cols[2]=LTS | cols[3]=OLD STABLE | cols[4]=OLD UNSTABLE
		if len(cols) >= 3 {
			cur := strings.TrimSpace(cols[1])
			lts := strings.TrimSpace(cols[2])
			if lts != "" && ExtractVersion(lts) != "" && !seen[lts] {
				seen[lts] = true
				ltsVers = append(ltsVers, lts)
			}
			// 过滤 alpha/rc 预览噪音，仅保留稳定 Current 或前 2 条最新
			if cur != "" && !strings.Contains(strings.ToLower(cur), "alpha") && !strings.Contains(strings.ToLower(cur), "rc") && ExtractVersion(cur) != "" && !seen[cur] {
				seen[cur] = true
				curVers = append(curVers, cur)
			}
		}
	}

	out := make([]RemoteVersion, 0, len(ltsVers)+len(curVers))
	for i, v := range ltsVers {
		if i >= 10 {
			break
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "node",
			Version:       v,
			Label:         "v" + v + " · LTS",
			Channel:       "lts",
			InstallMethod: "nvm",
			InstallCmd:    "nvm install " + v,
			Notes:         "nvm ls available (LTS)",
		})
	}
	for i, v := range curVers {
		if i >= 6 {
			break
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "node",
			Version:       v,
			Label:         "v" + v + " · Current",
			Channel:       "current",
			InstallMethod: "nvm",
			InstallCmd:    "nvm install " + v,
			Notes:         "nvm ls available (Current)",
		})
	}
	return out
}

// ParseUVPythonList 解析 `uv python list` 输出，提取主流 CPython 各次版本最新可下载项
func ParseUVPythonList(raw string) []RemoteVersion {
	seenMinor := map[string]bool{}
	var out []RemoteVersion
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if s == "" || !strings.HasPrefix(strings.ToLower(s), "cpython-") {
			continue
		}
		fields := strings.Fields(s)
		if len(fields) < 2 {
			continue
		}
		token := fields[0]
		if strings.Contains(token, "+freethreaded") {
			continue
		}
		// token 形如 cpython-3.13.11-windows-x86_64-none
		parts := strings.Split(token, "-")
		if len(parts) < 2 {
			continue
		}
		rawVer := parts[1]
		// 跳过 alpha/beta/rc 早期预览
		lowVer := strings.ToLower(rawVer)
		if strings.Contains(lowVer, "a") || strings.Contains(lowVer, "b") || strings.Contains(lowVer, "rc") {
			continue
		}
		sv, ok := ParseSemVer(rawVer)
		if !ok || sv.Major < 3 || sv.Minor < 8 {
			continue
		}
		minorKey := fmt.Sprintf("%d.%d", sv.Major, sv.Minor)
		if seenMinor[minorKey] {
			continue
		}
		seenMinor[minorKey] = true
		installed := !strings.Contains(s, "<download available>")
		ch := "stable"
		if sv.Minor == 12 {
			ch = "lts"
		} else if sv.Minor >= 14 {
			ch = "current"
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "python",
			Version:       rawVer,
			Label:         "Python " + rawVer,
			Channel:       ch,
			InstallMethod: "uv",
			InstallCmd:    "uv python install " + rawVer,
			Installed:     installed,
			Notes:         "uv python list",
		})
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func buildEnvHTTPClient(timeout time.Duration) *http.Client {
	tr := &http.Transport{
		ForceAttemptHTTP2: true,
		Proxy:             http.ProxyFromEnvironment,
	}
	if cfg := DetectProxyConfig(); cfg.EffectiveProxy != "" {
		if u, err := url.Parse(cfg.EffectiveProxy); err == nil {
			tr.Proxy = func(req *http.Request) (*url.URL, error) {
				if shouldBypassLoopbackOrNoProxy(req.URL) {
					return nil, nil
				}
				return u, nil
			}
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

// readHTTPBodyWithProgress 流式读取 HTTP 响应体并持续回调已读字节、总长度、实时网速与耗时
func readHTTPBodyWithProgress(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, onChunk func(readBytes, totalBytes int64, speedBps float64, elapsedMs int64)) ([]byte, int, error) {
	started := time.Now()
	if onChunk != nil {
		onChunk(0, 0, 0, 0)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "AgentDeck-EnvManager/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("http %d", resp.StatusCode)
	}

	total := resp.ContentLength
	reader := io.LimitReader(resp.Body, maxBytes)
	buf := make([]byte, 16*1024)
	out := make([]byte, 0, 64*1024)
	var readBytes int64
	lastReport := time.Time{}
	for {
		n, rerr := reader.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			readBytes += int64(n)
			now := time.Now()
			if onChunk != nil && now.Sub(lastReport) >= 70*time.Millisecond {
				lastReport = now
				el := now.Sub(started)
				bps := 0.0
				if el.Seconds() > 0.02 {
					bps = float64(readBytes) / el.Seconds()
				}
				onChunk(readBytes, total, bps, el.Milliseconds())
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return out, resp.StatusCode, rerr
		}
	}
	if onChunk != nil {
		el := time.Since(started)
		bps := 0.0
		if el.Seconds() > 0.01 {
			bps = float64(readBytes) / el.Seconds()
		}
		onChunk(readBytes, total, bps, el.Milliseconds())
	}
	return out, resp.StatusCode, nil
}

// FetchRemoteVersions 在线拉取指定运行时官方或镜像可下载版本清单，并标注本地已安装状态
func FetchRemoteVersions(ctx context.Context, runtimeID string, installed []RuntimeVersion, manager string) ([]RemoteVersion, error) {
	return FetchRemoteVersionsWithProgress(ctx, runtimeID, installed, manager, nil)
}

// FetchRemoteVersionsWithProgress 在线拉取远程版本清单，并持续回调当前执行命令、来源 URL、实时网速与耗时
func FetchRemoteVersionsWithProgress(ctx context.Context, runtimeID string, installed []RuntimeVersion, manager string, onProgress func(RemoteFetchProgress)) ([]RemoteVersion, error) {
	started := time.Now()
	var mu sync.Mutex
	curProg := RemoteFetchProgress{
		RuntimeID: runtimeID,
		Active:    true,
	}
	emit := func(fn func(*RemoteFetchProgress)) {
		mu.Lock()
		if fn != nil {
			fn(&curProg)
		}
		curProg.ElapsedMs = time.Since(started).Milliseconds()
		snap := curProg
		mu.Unlock()
		if onProgress != nil {
			onProgress(snap)
		}
	}

	installedVers := map[string]bool{}
	for _, iv := range installed {
		if v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(iv.Version)), "v"); v != "" {
			installedVers[v] = true
			if sv, ok := ParseSemVer(v); ok {
				installedVers[fmt.Sprintf("%d.%d.%d", sv.Major, sv.Minor, sv.Patch)] = true
				installedVers[fmt.Sprintf("%d.%d", sv.Major, sv.Minor)] = true
				installedVers[fmt.Sprintf("%d", sv.Major)] = true
			}
		}
		if lbl := strings.ToLower(strings.TrimSpace(iv.Label)); lbl != "" {
			installedVers[lbl] = true
		}
	}

	var list []RemoteVersion
	var err error
	switch runtimeID {
	case "node":
		list, err = fetchNodeRemoteVersions(ctx, manager, emit)
	case "go":
		list, err = fetchGoRemoteVersions(ctx, emit)
	case "java":
		list, err = fetchJavaRemoteVersions(ctx, emit)
	case "python":
		list = fetchPythonRemoteVersions(ctx, manager, emit)
	case "rust":
		emit(func(p *RemoteFetchProgress) { p.Command = "rustup toolchain list (builtin channels)" })
		list = builtinRustRemoteVersions(manager)
	case "php":
		emit(func(p *RemoteFetchProgress) { p.Command = "winget search PHP.PHP" })
		list = builtinPHPRemoteVersions()
	case "dotnet":
		emit(func(p *RemoteFetchProgress) { p.Command = "winget search Microsoft.DotNet.SDK" })
		list = builtinDotnetRemoteVersions()
	default:
		return nil, nil
	}

	for i := range list {
		v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(list[i].Version)), "v")
		if installedVers[v] {
			list[i].Installed = true
			continue
		}
		if runtimeID == "rust" {
			for k := range installedVers {
				if strings.HasPrefix(k, v+"-") || k == v {
					list[i].Installed = true
					break
				}
			}
		}
	}
	emit(func(p *RemoteFetchProgress) {
		p.Active = false
		p.ResultCnt = len(list)
		if err != nil {
			p.ErrText = err.Error()
		}
	})
	return list, err
}

func fetchNodeRemoteVersions(ctx context.Context, manager string, emit func(func(*RemoteFetchProgress))) ([]RemoteVersion, error) {
	hasNVM := strings.Contains(strings.ToLower(manager), "nvm")
	if emit != nil {
		initCmd := "GET index.json"
		if hasNVM {
			initCmd = "nvm ls available + GET index.json"
		}
		emit(func(p *RemoteFetchProgress) { p.Command = initCmd })
	}

	// 并发合并：1) 原生 nvm ls available（最贴合本机 nvm 源） + 2) 官方/npmmirror index.json（补全 22/20/18 等全部主线 LTS 代号与日期）
	var nvmList []RemoteVersion
	var idxList []RemoteVersion
	var idxErr error

	doneCh := make(chan struct{}, 2)
	if hasNVM {
		go func() {
			if nvmExe, err := exec.LookPath("nvm"); err == nil {
				if out, rerr := runCmdHiddenCross(ctx, 8*time.Second, nvmExe, "ls", "available"); rerr == nil {
					nvmList = ParseNVMLsAvailable(out)
				}
			}
			doneCh <- struct{}{}
		}()
	} else {
		doneCh <- struct{}{}
	}
	go func() {
		idxList, idxErr = fetchNodeIndexJSON(ctx, hasNVM, emit)
		doneCh <- struct{}{}
	}()
	<-doneCh
	<-doneCh

	// 以版本为键合并（index.json 提供完整 LTS 代号/日期与 22/20/18 主线，nvm ls available 补充最新未同步版本）
	byVer := map[string]RemoteVersion{}
	order := []string{}
	push := func(rv RemoteVersion) {
		v := strings.TrimPrefix(strings.TrimSpace(rv.Version), "v")
		if v == "" {
			return
		}
		rv.Version = v
		if hasNVM {
			rv.InstallMethod = "nvm"
			rv.InstallCmd = "nvm install " + v
		}
		if prev, exists := byVer[v]; exists {
			// 用信息更全的条目（带 ReleaseDate 或 LTS 代号）覆盖简版条目
			if prev.ReleaseDate == "" && rv.ReleaseDate != "" {
				byVer[v] = rv
			}
			return
		}
		byVer[v] = rv
		order = append(order, v)
	}

	// 先放 LTS（确保所有 LTS 线包括 26/24/22/20/18 一眼置顶可见），再放 Current
	for _, it := range nvmList {
		if it.Channel == "lts" {
			push(it)
		}
	}
	for _, it := range idxList {
		if it.Channel == "lts" {
			push(it)
		}
	}
	for _, it := range nvmList {
		if it.Channel != "lts" {
			push(it)
		}
	}
	for _, it := range idxList {
		if it.Channel != "lts" {
			push(it)
		}
	}

	if len(order) > 0 {
		out := make([]RemoteVersion, 0, len(order))
		for _, v := range order {
			out = append(out, byVer[v])
		}
		return out, nil
	}

	// 离线兜底精选全线 LTS 清单
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	fallback := []struct {
		ver, ch, note string
	}{
		{"24.13.0", "lts", "Node.js 24 LTS"},
		{"22.14.0", "lts", "Node.js 22 LTS (Jod)"},
		{"20.19.0", "lts", "Node.js 20 LTS (Iron)"},
		{"18.20.7", "lts", "Node.js 18 LTS (Hydrogen)"},
	}
	out := make([]RemoteVersion, 0, len(fallback))
	for _, f := range fallback {
		method := "direct_zip"
		cmd := "winget install OpenJS.NodeJS.LTS"
		if hasNVM {
			method = "nvm"
			cmd = "nvm install " + f.ver
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "node",
			Version:       f.ver,
			Label:         "v" + f.ver + " · " + f.note,
			Channel:       f.ch,
			DownloadURL:   fmt.Sprintf("https://nodejs.org/dist/v%s/node-v%s-win-%s.zip", f.ver, f.ver, arch),
			InstallMethod: method,
			InstallCmd:    cmd,
			Notes:         f.note,
		})
	}
	return out, idxErr
}

// fetchNodeIndexJSON 从官方或 npmmirror 拉取 Node.js 发布索引，按主线提取最新 LTS（含代号）与 Current 版本
func fetchNodeIndexJSON(ctx context.Context, hasNVM bool, emit func(func(*RemoteFetchProgress))) ([]RemoteVersion, error) {
	client := buildEnvHTTPClient(12 * time.Second)
	urls := []string{
		"https://nodejs.org/dist/index.json",
		"https://npmmirror.com/mirrors/node/index.json",
	}
	if i18n.PreferChineseRegion(i18n.Active()) {
		urls[0], urls[1] = urls[1], urls[0]
	}

	type nodeIdxItem struct {
		Version string `json:"version"`
		Date    string `json:"date"`
		LTS     any    `json:"lts"`
	}

	var items []nodeIdxItem
	var lastErr error
	usedMirror := false
	for _, u := range urls {
		cmdStr := "GET " + u
		if hasNVM {
			cmdStr = "nvm ls available  +  GET " + u
		}
		if emit != nil {
			emit(func(p *RemoteFetchProgress) {
				p.Command = cmdStr
				p.SourceURL = u
			})
		}
		body, status, rerr := readHTTPBodyWithProgress(ctx, client, u, 4<<20, func(readBytes, totalBytes int64, speedBps float64, _ int64) {
			if emit != nil {
				emit(func(p *RemoteFetchProgress) {
					p.Command = cmdStr
					p.SourceURL = u
					p.BytesRead = readBytes
					p.TotalBytes = totalBytes
					p.SpeedBps = speedBps
				})
			}
		})
		if rerr != nil {
			if status > 0 {
				lastErr = fmt.Errorf("http %d", status)
			} else {
				lastErr = rerr
			}
			continue
		}
		if err := json.Unmarshal(body, &items); err == nil && len(items) > 0 {
			usedMirror = strings.Contains(u, "npmmirror")
			break
		}
	}
	if len(items) == 0 {
		return nil, lastErr
	}

	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	dlBase := "https://nodejs.org/dist"
	if usedMirror {
		dlBase = "https://npmmirror.com/mirrors/node"
	}

	// 按每个主版本取最新 2 个版本，覆盖最新 6 条主线（含全部活跃与维护期 LTS：26/24/22/20/18）
	majorCount := map[int]int{}
	var out []RemoteVersion
	for _, it := range items {
		ver := strings.TrimPrefix(strings.TrimSpace(it.Version), "v")
		sv, ok := ParseSemVer(ver)
		if !ok || sv.Major < 18 {
			continue
		}
		if majorCount[sv.Major] >= 2 {
			continue
		}
		majorCount[sv.Major]++
		channel := "current"
		ltsName := ""
		if s, ok := it.LTS.(string); ok && s != "" {
			channel = "lts"
			ltsName = "LTS " + s
		}
		lbl := "v" + ver
		if ltsName != "" {
			lbl += " · " + ltsName
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "node",
			Version:       ver,
			Label:         lbl,
			Channel:       channel,
			ReleaseDate:   it.Date,
			DownloadURL:   fmt.Sprintf("%s/v%s/node-v%s-win-%s.zip", dlBase, ver, ver, arch),
			InstallMethod: "direct_zip",
			InstallCmd:    "winget install OpenJS.NodeJS.LTS",
			Notes:         ltsName,
		})
		if len(out) >= 16 {
			break
		}
	}
	return out, nil
}

func fetchGoRemoteVersions(ctx context.Context, emit func(func(*RemoteFetchProgress))) ([]RemoteVersion, error) {
	client := buildEnvHTTPClient(12 * time.Second)
	urls := []string{
		"https://go.dev/dl/?mode=json&include=all",
		"https://golang.google.cn/dl/?mode=json&include=all",
	}
	if i18n.PreferChineseRegion(i18n.Active()) {
		urls[0], urls[1] = urls[1], urls[0]
	}

	type goFile struct {
		Filename string `json:"filename"`
		OS       string `json:"os"`
		Arch     string `json:"arch"`
		Kind     string `json:"kind"`
	}
	type goRel struct {
		Version string   `json:"version"`
		Stable  bool     `json:"stable"`
		Files   []goFile `json:"files"`
	}

	var rels []goRel
	var lastErr error
	dlHost := "https://go.dev/dl/"
	for _, u := range urls {
		if emit != nil {
			emit(func(p *RemoteFetchProgress) {
				p.Command = "GET " + u
				p.SourceURL = u
			})
		}
		body, status, rerr := readHTTPBodyWithProgress(ctx, client, u, 4<<20, func(readBytes, totalBytes int64, speedBps float64, _ int64) {
			if emit != nil {
				emit(func(p *RemoteFetchProgress) {
					p.Command = "GET " + u
					p.SourceURL = u
					p.BytesRead = readBytes
					p.TotalBytes = totalBytes
					p.SpeedBps = speedBps
				})
			}
		})
		if rerr != nil {
			if status > 0 {
				lastErr = fmt.Errorf("http %d", status)
			} else {
				lastErr = rerr
			}
			continue
		}
		if err := json.Unmarshal(body, &rels); err == nil && len(rels) > 0 {
			if strings.Contains(u, "golang.google.cn") {
				dlHost = "https://golang.google.cn/dl/"
			}
			break
		}
	}

	wantArch := runtime.GOARCH
	if wantArch == "" {
		wantArch = "amd64"
	}

	_, hasGo := exec.LookPath("go")
	_, hasWinget := exec.LookPath("winget")
	goInstallSpec := func(ver string) (method, cmd string) {
		if hasGo == nil {
			return "go_dl", fmt.Sprintf("go install golang.org/dl/go%s@latest && go%s download", ver, ver)
		}
		if hasWinget == nil {
			return "winget", "winget install GoLang.Go"
		}
		return "direct_zip", "winget install GoLang.Go"
	}

	if len(rels) == 0 {
		fallback := []string{"1.24.2", "1.23.8", "1.22.12"}
		out := make([]RemoteVersion, 0, len(fallback))
		for _, v := range fallback {
			m, c := goInstallSpec(v)
			out = append(out, RemoteVersion{
				RuntimeID:     "go",
				Version:       v,
				Label:         "Go " + v,
				Channel:       "stable",
				DownloadURL:   fmt.Sprintf("%sgo%s.windows-%s.zip", dlHost, v, wantArch),
				InstallMethod: m,
				InstallCmd:    c,
			})
		}
		return out, lastErr
	}

	seenMinor := map[string]int{}
	var out []RemoteVersion
	for _, r := range rels {
		if !r.Stable {
			continue
		}
		ver := strings.TrimPrefix(strings.TrimSpace(r.Version), "go")
		sv, ok := ParseSemVer(ver)
		if !ok {
			continue
		}
		minorKey := fmt.Sprintf("%d.%d", sv.Major, sv.Minor)
		if seenMinor[minorKey] >= 2 {
			continue
		}
		dlURL := ""
		for _, f := range r.Files {
			if f.OS == "windows" && f.Arch == wantArch && f.Kind == "archive" && strings.HasSuffix(f.Filename, ".zip") {
				dlURL = dlHost + f.Filename
				break
			}
		}
		if dlURL == "" {
			continue
		}
		seenMinor[minorKey]++
		m, c := goInstallSpec(ver)
		out = append(out, RemoteVersion{
			RuntimeID:     "go",
			Version:       ver,
			Label:         "Go " + ver,
			Channel:       "stable",
			DownloadURL:   dlURL,
			InstallMethod: m,
			InstallCmd:    c,
		})
		if len(out) >= 12 {
			break
		}
	}
	return out, nil
}

func fetchJavaRemoteVersions(ctx context.Context, emit func(func(*RemoteFetchProgress))) ([]RemoteVersion, error) {
	client := buildEnvHTTPClient(10 * time.Second)
	ltsList := []int{25, 21, 17, 11, 8}
	apiURL := "https://api.adoptium.net/v3/info/available_releases"
	if emit != nil {
		emit(func(p *RemoteFetchProgress) {
			p.Command = "GET " + apiURL
			p.SourceURL = apiURL
		})
	}
	if body, _, derr := readHTTPBodyWithProgress(ctx, client, apiURL, 256<<10, func(readBytes, totalBytes int64, speedBps float64, _ int64) {
		if emit != nil {
			emit(func(p *RemoteFetchProgress) {
				p.Command = "GET " + apiURL
				p.SourceURL = apiURL
				p.BytesRead = readBytes
				p.TotalBytes = totalBytes
				p.SpeedBps = speedBps
			})
		}
	}); derr == nil {
		var info struct {
			AvailableLTSReleases []int `json:"available_lts_releases"`
			MostRecentFeature    int   `json:"most_recent_feature_release"`
		}
		if json.Unmarshal(body, &info) == nil && len(info.AvailableLTSReleases) > 0 {
			var merged []int
			seen := map[int]bool{}
			if info.MostRecentFeature > 0 {
				merged = append(merged, info.MostRecentFeature)
				seen[info.MostRecentFeature] = true
			}
			for i := len(info.AvailableLTSReleases) - 1; i >= 0; i-- {
				v := info.AvailableLTSReleases[i]
				if !seen[v] {
					merged = append(merged, v)
					seen[v] = true
				}
			}
			if len(merged) > 0 {
				ltsList = merged
			}
		}
	}

	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	_, hasWinget := exec.LookPath("winget")
	out := make([]RemoteVersion, 0, len(ltsList))
	for _, maj := range ltsList {
		ch := "lts"
		if maj != 8 && maj != 11 && maj != 17 && maj != 21 && maj != 25 {
			ch = "current"
		}
		verStr := strconv.Itoa(maj)
		method := "direct_zip"
		note := "Official Adoptium OpenJDK ZIP"
		if hasWinget == nil {
			method = "winget"
			note = "Native WinGet Temurin JDK"
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "java",
			Version:       verStr,
			Label:         fmt.Sprintf("Eclipse Temurin JDK %d", maj),
			Channel:       ch,
			DownloadURL:   fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/%d/ga/windows/%s/jdk/hotspot/normal/eclipse?project=jdk", maj, arch),
			InstallMethod: method,
			InstallCmd:    fmt.Sprintf("winget install EclipseAdoptium.Temurin.%d.JDK", maj),
			Notes:         note,
		})
	}
	return out, nil
}

func fetchPythonRemoteVersions(ctx context.Context, manager string, emit func(func(*RemoteFetchProgress))) []RemoteVersion {
	if strings.Contains(strings.ToLower(manager), "uv") {
		if uvExe, err := exec.LookPath("uv"); err == nil {
			if emit != nil {
				emit(func(p *RemoteFetchProgress) {
					p.Command = "uv python list"
				})
			}
			if out, rerr := runCmdHiddenCross(ctx, 8*time.Second, uvExe, "python", "list"); rerr == nil {
				if emit != nil {
					emit(func(p *RemoteFetchProgress) {
						p.BytesRead = int64(len(out))
					})
				}
				if parsed := ParseUVPythonList(out); len(parsed) > 0 {
					return parsed
				}
			}
		}
	}
	return builtinPythonRemoteVersions(manager)
}

func builtinPythonRemoteVersions(manager string) []RemoteVersion {
	hasUV := strings.Contains(strings.ToLower(manager), "uv")
	vers := []struct {
		ver, ch, note string
	}{
		{"3.14", "current", "Python 3.14 Latest"},
		{"3.13", "stable", "Python 3.13 Active"},
		{"3.12", "lts", "Python 3.12 Recommended"},
		{"3.11", "stable", "Python 3.11 Security"},
		{"3.10", "stable", "Python 3.10 Security"},
	}
	out := make([]RemoteVersion, 0, len(vers))
	for _, v := range vers {
		method := "winget"
		cmd := "winget install Python.Python." + v.ver
		if hasUV {
			method = "uv"
			cmd = "uv python install " + v.ver
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "python",
			Version:       v.ver,
			Label:         "Python " + v.ver,
			Channel:       v.ch,
			InstallMethod: method,
			InstallCmd:    cmd,
			Notes:         v.note,
		})
	}
	return out
}

func builtinRustRemoteVersions(manager string) []RemoteVersion {
	hasRustup := strings.Contains(strings.ToLower(manager), "rustup")
	items := []struct {
		ver, ch, note string
	}{
		{"stable", "stable", "Official Stable Channel"},
		{"nightly", "nightly", "Nightly Experimental Features"},
		{"beta", "current", "Upcoming Release Beta"},
		{"1.86.0", "stable", "Pinned Release 1.86.0"},
		{"1.85.0", "stable", "Rust 2024 Edition"},
		{"1.84.1", "stable", "Pinned Release 1.84.1"},
	}
	out := make([]RemoteVersion, 0, len(items))
	for _, it := range items {
		method := "rustup"
		cmd := "rustup toolchain install " + it.ver
		if !hasRustup {
			method = "winget"
			cmd = "winget install Rustlang.Rustup"
		}
		out = append(out, RemoteVersion{
			RuntimeID:     "rust",
			Version:       it.ver,
			Label:         "Rust " + it.ver,
			Channel:       it.ch,
			InstallMethod: method,
			InstallCmd:    cmd,
			Notes:         it.note,
		})
	}
	return out
}

func builtinPHPRemoteVersions() []RemoteVersion {
	items := []struct {
		ver, ch, cmd, note string
	}{
		{"8.4", "current", "winget install PHP.PHP.8.4", "PHP 8.4 Official WinGet"},
		{"8.3", "stable", "winget install PHP.PHP.8.3", "PHP 8.3 Active Support"},
		{"8.2", "stable", "winget install PHP.PHP.8.2", "PHP 8.2 Security"},
		{"8.1", "stable", "winget install PHP.PHP.8.1", "PHP 8.1 Legacy"},
	}
	out := make([]RemoteVersion, 0, len(items))
	for _, it := range items {
		out = append(out, RemoteVersion{
			RuntimeID:     "php",
			Version:       it.ver,
			Label:         "PHP " + it.ver,
			Channel:       it.ch,
			InstallMethod: "winget",
			InstallCmd:    it.cmd,
			Notes:         it.note,
		})
	}
	return out
}

func builtinDotnetRemoteVersions() []RemoteVersion {
	items := []struct {
		ver, ch, cmd, note string
	}{
		{"10.0", "current", "winget install Microsoft.DotNet.SDK.10", ".NET 10 SDK"},
		{"9.0", "stable", "winget install Microsoft.DotNet.SDK.9", ".NET 9 STS SDK"},
		{"8.0", "lts", "winget install Microsoft.DotNet.SDK.8", ".NET 8 LTS SDK"},
	}
	out := make([]RemoteVersion, 0, len(items))
	for _, it := range items {
		out = append(out, RemoteVersion{
			RuntimeID:     "dotnet",
			Version:       it.ver,
			Label:         ".NET SDK " + it.ver,
			Channel:       it.ch,
			InstallMethod: "winget",
			InstallCmd:    it.cmd,
			Notes:         it.note,
		})
	}
	return out
}

// DownloadAndExtractRuntime 直接下载官方 ZIP 归档并安全解压至 AgentDeck 托管目录，返回安装目录路径
func DownloadAndExtractRuntime(ctx context.Context, rv RemoteVersion, onProgress func(DownloadProgress)) (string, error) {
	if strings.TrimSpace(rv.DownloadURL) == "" {
		return "", i18n.NewError("t_err_envmgr_no_download_url", "No direct download URL available for {label}", i18n.Args{"label": rv.Label}, nil)
	}
	managedRoot := ManagedRuntimesRoot()
	if managedRoot == "" {
		return "", i18n.NewError("t_err_envmgr_managed_dir_failed", "Failed to determine managed runtimes directory", nil, nil)
	}
	dlDir := filepath.Join(managedRoot, "_downloads")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return "", err
	}

	safeVer := sanitizeDirToken(rv.Version)
	if safeVer == "" {
		safeVer = fmt.Sprintf("%d", time.Now().Unix())
	}
	targetDir := filepath.Join(managedRoot, sanitizeDirToken(rv.RuntimeID), safeVer)
	tmpZip := filepath.Join(dlDir, fmt.Sprintf("%s_%s_%d.zip.part", sanitizeDirToken(rv.RuntimeID), safeVer, time.Now().UnixNano()))
	defer os.Remove(tmpZip)

	client := buildEnvHTTPClient(0) // 由 ctx 控制取消，大文件不限制固定短超时
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rv.DownloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AgentDeck-EnvManager/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed with HTTP %d", resp.StatusCode)
	}

	f, err := os.Create(tmpZip)
	if err != nil {
		return "", err
	}

	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	started := time.Now()
	lastReport := time.Time{}

	emit := func(stage string, pct float64) {
		if onProgress == nil {
			return
		}
		elapsed := time.Since(started).Seconds()
		speed := 0.0
		if elapsed > 0.05 {
			speed = float64(downloaded) / elapsed
		}
		etaSec := 0
		if total > downloaded && speed > 10 {
			etaSec = int(float64(total-downloaded) / speed)
		}
		onProgress(DownloadProgress{
			RuntimeID:  rv.RuntimeID,
			Version:    rv.Version,
			SourceURL:  rv.DownloadURL,
			Stage:      stage,
			Downloaded: downloaded,
			Total:      total,
			SpeedBps:   speed,
			Percent:    pct,
			ETASeconds: etaSec,
		})
	}

	emit("downloading", 0)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				return "", werr
			}
			downloaded += int64(n)
			now := time.Now()
			if now.Sub(lastReport) >= 120*time.Millisecond {
				lastReport = now
				pct := 0.0
				if total > 0 {
					pct = float64(downloaded) * 100.0 / float64(total)
				}
				emit("downloading", pct)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return "", rerr
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}

	emit("extracting", 100)
	tmpExtract := targetDir + ".extracting"
	_ = os.RemoveAll(tmpExtract)
	if err := extractZipSafe(ctx, tmpZip, tmpExtract); err != nil {
		_ = os.RemoveAll(tmpExtract)
		return "", err
	}
	_ = os.RemoveAll(targetDir)
	if err := os.MkdirAll(filepath.Dir(targetDir), 0o755); err != nil {
		_ = os.RemoveAll(tmpExtract)
		return "", err
	}
	if err := os.Rename(tmpExtract, targetDir); err != nil {
		_ = os.RemoveAll(tmpExtract)
		return "", err
	}
	emit("done", 100)
	return targetDir, nil
}

// extractZipSafe 解压 zip 并做严格防路径穿越 (ZipSlip) 校验
func extractZipSafe(ctx context.Context, zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0o755); err != nil {
		return err
	}
	for _, zf := range zr.File {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		target := filepath.Join(cleanDest, zf.Name)
		cleanTarget := filepath.Clean(target)
		if cleanTarget != cleanDest && !strings.HasPrefix(cleanTarget, cleanDest+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe zip entry path: %s", zf.Name)
		}
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(cleanTarget, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(cleanTarget), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(cleanTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, zf.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func sanitizeDirToken(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
