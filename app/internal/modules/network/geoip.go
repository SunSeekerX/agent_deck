package netcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// GeoCacheStore 定义 GeoIP 持久化缓存窄接口（由 UI 层按需桥接 Pebble v2 KV，保持核心包零存储依赖）
type GeoCacheStore interface {
	Get(key string) ([]byte, bool)
	Put(key string, value []byte)
}

// GeoPoint 描述单个 IP 或网络节点的地理坐标、ASN、运营商与骨干线路归属
type GeoPoint struct {
	IP          string    `json:"ip,omitempty"`
	Lat         float64   `json:"lat"`
	Lon         float64   `json:"lon"`
	Country     string    `json:"country,omitempty"`
	CountryCode string    `json:"countryCode,omitempty"`
	Region      string    `json:"region,omitempty"`
	City        string    `json:"city,omitempty"`
	ASN         string    `json:"asn,omitempty"`
	Org         string    `json:"org,omitempty"`
	ISP         string    `json:"isp,omitempty"`
	RouteTag    string    `json:"routeTag,omitempty"`    // 如 CN2 GIA / 163 / CU 4837 / CU 9929 / CMI / Cloudflare / AWS / Google
	NetworkType string    `json:"networkType,omitempty"` // local | proxy | residential | datacenter | cdn | backbone
	Source      string    `json:"source,omitempty"`      // offline_private | offline_colo | offline_prefix | online_ipwhois | online_ipinfo | online_batch | cache
	Resolved    bool      `json:"resolved"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}

// HasCoords 判断坐标是否已定位（排除未定位的零点）
func (g GeoPoint) HasCoords() bool {
	return g.Resolved && (g.Lat != 0 || g.Lon != 0)
}

// ShortLocation 返回紧凑的「城市, 国家代码」位置描述
func (g GeoPoint) ShortLocation() string {
	city := strings.TrimSpace(g.City)
	cc := strings.TrimSpace(g.CountryCode)
	country := strings.TrimSpace(g.Country)
	switch {
	case city != "" && cc != "":
		return city + ", " + cc
	case city != "":
		return city
	case country != "" && cc != "":
		return country + " (" + cc + ")"
	case country != "":
		return country
	case cc != "":
		return cc
	default:
		return ""
	}
}

const geoCacheTTL = 24 * time.Hour

// GeoResolver 实现「离线骨干网/云厂/CF机场码基线 + 全程 HTTPS 分批公网 GeoIP/ASN 补全 + 本地持久化缓存」三层混合定位引擎
type GeoResolver struct {
	mu        sync.RWMutex
	mem       map[string]GeoPoint
	storeMiss map[string]bool // 记忆持久层未命中的键，防止重复同步查盘
	store     GeoCacheStore
	baseURLs  geoEndpointConfig
}

type geoEndpointConfig struct {
	batchHTTPS string // 可选 HTTPS 批量端点（严格禁止对公网使用明文 HTTP）
	ipWhoisFmt string // 主 HTTPS GeoIP/ASN 端点
	ipInfoFmt  string // 备选 HTTPS GeoIP/ASN 端点
}

// NewGeoResolver 创建三层混合 GeoIP 定位引擎（默认全部在线接口强制 HTTPS 加密传输）
func NewGeoResolver(store GeoCacheStore) *GeoResolver {
	return &GeoResolver{
		mem:       make(map[string]GeoPoint, 128),
		storeMiss: make(map[string]bool, 128),
		store:     store,
		baseURLs: geoEndpointConfig{
			ipWhoisFmt: "https://ipwho.is/%s",
			ipInfoFmt:  "https://ipinfo.io/%s/json",
		},
	}
}

// LookupMemoryOnly 纯内存零磁盘 I/O 快速定位（专供 60/120fps UI 渲染与场景构建热路径调用，严禁访问持久层）
func (r *GeoResolver) LookupMemoryOnly(ipStr string, anchor GeoPoint) GeoPoint {
	ipStr = strings.TrimSpace(ipStr)
	if ipStr == "" {
		return GeoPoint{}
	}
	if localPt, ok := classifySpecialIPGeo(ipStr, anchor); ok {
		return localPt
	}
	if r != nil {
		r.mu.RLock()
		cached, ok := r.mem[ipStr]
		r.mu.RUnlock()
		if ok && (cached.UpdatedAt.IsZero() || time.Since(cached.UpdatedAt) < geoCacheTTL) {
			return cached
		}
	}
	return estimateOfflinePublicIP(ipStr)
}

// LookupOffline 离线/缓存定位单个 IP（按 内存缓存 -> 持久化缓存(带未命中记忆) -> 私网/FakeIP -> 内置知名云厂/骨干前缀 顺序查找）
// 供后台协程与批量定位流程调用；UI 渲染线程请一律使用零 I/O 的 LookupMemoryOnly。
func (r *GeoResolver) LookupOffline(ipStr string, anchor GeoPoint) GeoPoint {
	ipStr = strings.TrimSpace(ipStr)
	if ipStr == "" {
		return GeoPoint{}
	}

	if localPt, ok := classifySpecialIPGeo(ipStr, anchor); ok {
		return localPt
	}

	if r != nil {
		r.mu.RLock()
		cached, ok := r.mem[ipStr]
		missed := r.storeMiss[ipStr]
		r.mu.RUnlock()
		if ok && (cached.UpdatedAt.IsZero() || time.Since(cached.UpdatedAt) < geoCacheTTL) {
			return cached
		}

		if r.store != nil && !missed {
			if raw, found := r.store.Get("geo:" + ipStr); found && len(raw) > 0 {
				var pt GeoPoint
				if json.Unmarshal(raw, &pt) == nil && pt.HasCoords() && time.Since(pt.UpdatedAt) < geoCacheTTL {
					if pt.RouteTag == "" {
						pt.RouteTag = ClassifyRouteTag(pt.IP, pt.ASN, pt.Org, pt.ISP)
					}
					pt.Source = "cache"
					r.mu.Lock()
					r.mem[ipStr] = pt
					delete(r.storeMiss, ipStr)
					r.mu.Unlock()
					return pt
				}
			}
			r.mu.Lock()
			r.storeMiss[ipStr] = true
			r.mu.Unlock()
		}
	}

	return estimateOfflinePublicIP(ipStr)
}

// PutManual 写入外部已获取的精准坐标（如出口体检或演示模式）至内存与持久化缓存
func (r *GeoResolver) PutManual(pt GeoPoint) {
	if r == nil || strings.TrimSpace(pt.IP) == "" || !pt.HasCoords() {
		return
	}
	if pt.UpdatedAt.IsZero() {
		pt.UpdatedAt = time.Now()
	}
	if pt.RouteTag == "" {
		pt.RouteTag = ClassifyRouteTag(pt.IP, pt.ASN, pt.Org, pt.ISP)
	}
	r.mu.Lock()
	r.mem[pt.IP] = pt
	delete(r.storeMiss, pt.IP)
	r.mu.Unlock()
	if r.store != nil {
		if raw, err := json.Marshal(pt); err == nil {
			r.store.Put("geo:"+pt.IP, raw)
		}
	}
}

// ResolveBatch 对任意数量的 IP 执行去重、全量分批 HTTPS 定位（不丢弃超过 40 个的尾部目标，不向公网发明文 HTTP，且带有总预算与故障熔断防长阻塞）
func (r *GeoResolver) ResolveBatch(ctx context.Context, client *http.Client, ips []string, anchor GeoPoint) map[string]GeoPoint {
	out := make(map[string]GeoPoint, len(ips))
	if len(ips) == 0 {
		return out
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
	}

	needOnline := make([]string, 0, len(ips))
	seen := make(map[string]bool, len(ips))
	for _, raw := range ips {
		ipStr := strings.TrimSpace(raw)
		if ipStr == "" || seen[ipStr] {
			continue
		}
		seen[ipStr] = true
		pt := r.LookupOffline(ipStr, anchor)
		out[ipStr] = pt
		if pt.NetworkType == "local" || pt.NetworkType == "proxy" {
			continue
		}
		if pt.Source == "online_batch" || pt.Source == "online_ipwhois" || pt.Source == "online_ipinfo" || pt.Source == "cache" {
			continue
		}
		if net.ParseIP(ipStr) != nil {
			needOnline = append(needOnline, ipStr)
		}
	}

	if len(needOnline) == 0 || client == nil || ctx.Err() != nil {
		return out
	}

	resolvedOnline := make(map[string]GeoPoint, len(needOnline))

	// 1. 若配置了安全 HTTPS 批量接口，按 40 个/批全量分批查询（绝不截断丢弃尾部）
	if r != nil && isSafeGeoEndpoint(r.baseURLs.batchHTTPS) {
		const chunkSize = 40
		for start := 0; start < len(needOnline) && ctx.Err() == nil; start += chunkSize {
			end := min(start+chunkSize, len(needOnline))
			chunkRes := r.fetchHTTPSBatch(ctx, client, needOnline[start:end])
			for ip, pt := range chunkRes {
				resolvedOnline[ip] = pt
				out[ip] = pt
				r.PutManual(pt)
			}
		}
	}

	// 2. 主 HTTPS 单点并发接口（ipwho.is）：全量分波次有界并发补齐，支持任意数量公网 IP
	remaining := filterUnresolvedIPs(needOnline, resolvedOnline)
	if len(remaining) > 0 && ctx.Err() == nil && r != nil && isSafeGeoEndpoint(r.baseURLs.ipWhoisFmt) {
		whoRes := r.fetchIPWhoisAll(ctx, client, remaining)
		for ip, pt := range whoRes {
			resolvedOnline[ip] = pt
			out[ip] = pt
			r.PutManual(pt)
		}
	}

	// 3. 备选 HTTPS 接口（ipinfo.io）：对仍未命中的 IP 自动加密降级补齐
	remaining = filterUnresolvedIPs(needOnline, resolvedOnline)
	if len(remaining) > 0 && ctx.Err() == nil && r != nil && isSafeGeoEndpoint(r.baseURLs.ipInfoFmt) {
		infoRes := r.fetchIPInfoFallback(ctx, client, remaining)
		for ip, pt := range infoRes {
			resolvedOnline[ip] = pt
			out[ip] = pt
			r.PutManual(pt)
		}
	}

	return out
}

func filterUnresolvedIPs(all []string, resolved map[string]GeoPoint) []string {
	var rem []string
	for _, ip := range all {
		if _, ok := resolved[ip]; !ok {
			rem = append(rem, ip)
		}
	}
	return rem
}

// isSafeGeoEndpoint 强制所有公网 GeoIP 请求走 HTTPS，防止明文传输用户访问的目标 IP 列表（仅本机单元测试 loopback 允许 http）
func isSafeGeoEndpoint(rawURL string) bool {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return false
	}
	s = strings.ReplaceAll(s, "%s", "1.1.1.1")
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "https" {
		return true
	}
	if scheme == "http" {
		host := strings.ToLower(u.Hostname())
		if host == "127.0.0.1" || host == "::1" || host == "localhost" {
			return true
		}
	}
	return false
}

type geoBatchRow struct {
	Status      string  `json:"status"`
	Query       string  `json:"query"`
	Country     string  `json:"country"`
	CountryCode string  `json:"countryCode"`
	RegionName  string  `json:"regionName"`
	City        string  `json:"city"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	ISP         string  `json:"isp"`
	Org         string  `json:"org"`
	AS          string  `json:"as"`
	Hosting     bool    `json:"hosting"`
	Proxy       bool    `json:"proxy"`
}

func (r *GeoResolver) fetchHTTPSBatch(parent context.Context, client *http.Client, ips []string) map[string]GeoPoint {
	res := map[string]GeoPoint{}
	if len(ips) == 0 || r == nil || !isSafeGeoEndpoint(r.baseURLs.batchHTTPS) {
		return res
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()

	bodyBytes, err := json.Marshal(ips)
	if err != nil {
		return res
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.baseURLs.batchHTTPS, bytes.NewReader(bodyBytes))
	if err != nil {
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return res
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return res
	}
	var rows []geoBatchRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		return res
	}
	now := time.Now()
	for _, row := range rows {
		if !strings.EqualFold(row.Status, "success") || strings.TrimSpace(row.Query) == "" {
			continue
		}
		asn, asOrg := splitASField(row.AS)
		org := strings.TrimSpace(row.Org)
		if org == "" {
			org = asOrg
		}
		if org == "" {
			org = strings.TrimSpace(row.ISP)
		}
		tag := ClassifyRouteTag(row.Query, asn, org, row.ISP)
		netType := classifyNetworkType(row.Query, row.Hosting, row.Proxy, tag, org, row.ISP)
		res[row.Query] = GeoPoint{
			IP:          row.Query,
			Lat:         row.Lat,
			Lon:         row.Lon,
			Country:     strings.TrimSpace(row.Country),
			CountryCode: strings.ToUpper(strings.TrimSpace(row.CountryCode)),
			Region:      strings.TrimSpace(row.RegionName),
			City:        strings.TrimSpace(row.City),
			ASN:         asn,
			Org:         org,
			ISP:         strings.TrimSpace(row.ISP),
			RouteTag:    tag,
			NetworkType: netType,
			Source:      "online_batch",
			Resolved:    row.Lat != 0 || row.Lon != 0,
			UpdatedAt:   now,
		}
	}
	return res
}

type ipWhoisResp struct {
	Success     bool    `json:"success"`
	IP          string  `json:"ip"`
	Country     string  `json:"country"`
	CountryCode string  `json:"country_code"`
	Region      string  `json:"region"`
	City        string  `json:"city"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
	Connection  struct {
		ASN int    `json:"asn"`
		Org string `json:"org"`
		ISP string `json:"isp"`
	} `json:"connection"`
}

func (r *GeoResolver) fetchIPWhoisAll(parent context.Context, client *http.Client, ips []string) map[string]GeoPoint {
	res := map[string]GeoPoint{}
	if len(ips) == 0 || r == nil || r.baseURLs.ipWhoisFmt == "" {
		return res
	}

	provCtx, provCancel := context.WithCancel(parent)
	defer provCancel()

	var (
		wg               sync.WaitGroup
		mu               sync.Mutex
		consecutiveFails int
		successes        int
		sem              = make(chan struct{}, 6)
	)
	recordFailure := func() {
		mu.Lock()
		consecutiveFails++
		trip := (successes == 0 && consecutiveFails >= 6) || consecutiveFails >= 12
		mu.Unlock()
		if trip {
			provCancel()
		}
	}
	for _, ip := range ips {
		if provCtx.Err() != nil {
			break
		}
		acquired := false
		select {
		case sem <- struct{}{}:
			acquired = true
		case <-provCtx.Done():
		}
		if !acquired {
			break
		}
		if provCtx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func(targetIP string) {
			defer wg.Done()
			defer func() { <-sem }()
			if provCtx.Err() != nil {
				return
			}
			endpoint := fmt.Sprintf(r.baseURLs.ipWhoisFmt, url.PathEscape(targetIP))
			if !isSafeGeoEndpoint(endpoint) {
				return
			}
			qctx, cancel := context.WithTimeout(provCtx, 3200*time.Millisecond)
			defer cancel()
			req, err := http.NewRequestWithContext(qctx, http.MethodGet, endpoint, nil)
			if err != nil {
				recordFailure()
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			resp, err := client.Do(req)
			if err != nil {
				recordFailure()
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				recordFailure()
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			if err != nil {
				recordFailure()
				return
			}
			var item ipWhoisResp
			if err := json.Unmarshal(raw, &item); err != nil || !item.Success {
				recordFailure()
				return
			}
			asn := ""
			if item.Connection.ASN > 0 {
				asn = fmt.Sprintf("AS%d", item.Connection.ASN)
			}
			org := strings.TrimSpace(item.Connection.Org)
			if org == "" {
				org = strings.TrimSpace(item.Connection.ISP)
			}
			tag := ClassifyRouteTag(targetIP, asn, org, item.Connection.ISP)
			netType := classifyNetworkType(targetIP, false, false, tag, org, item.Connection.ISP)
			mu.Lock()
			successes++
			consecutiveFails = 0
			res[targetIP] = GeoPoint{
				IP:          targetIP,
				Lat:         item.Latitude,
				Lon:         item.Longitude,
				Country:     strings.TrimSpace(item.Country),
				CountryCode: strings.ToUpper(strings.TrimSpace(item.CountryCode)),
				Region:      strings.TrimSpace(item.Region),
				City:        strings.TrimSpace(item.City),
				ASN:         asn,
				Org:         org,
				ISP:         strings.TrimSpace(item.Connection.ISP),
				RouteTag:    tag,
				NetworkType: netType,
				Source:      "online_ipwhois",
				Resolved:    item.Latitude != 0 || item.Longitude != 0,
				UpdatedAt:   time.Now(),
			}
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	return res
}

type ipInfoResp struct {
	IP      string `json:"ip"`
	City    string `json:"city"`
	Region  string `json:"region"`
	Country string `json:"country"`
	Loc     string `json:"loc"` // "lat,lon"
	Org     string `json:"org"` // "AS13335 Cloudflare, Inc."
}

func (r *GeoResolver) fetchIPInfoFallback(parent context.Context, client *http.Client, ips []string) map[string]GeoPoint {
	res := map[string]GeoPoint{}
	if len(ips) == 0 || r == nil || r.baseURLs.ipInfoFmt == "" {
		return res
	}
	provCtx, provCancel := context.WithCancel(parent)
	defer provCancel()

	var (
		wg               sync.WaitGroup
		mu               sync.Mutex
		consecutiveFails int
		successes        int
		sem              = make(chan struct{}, 6)
	)
	recordFailure := func() {
		mu.Lock()
		consecutiveFails++
		trip := (successes == 0 && consecutiveFails >= 6) || consecutiveFails >= 12
		mu.Unlock()
		if trip {
			provCancel()
		}
	}
	for _, ip := range ips {
		if provCtx.Err() != nil {
			break
		}
		acquired := false
		select {
		case sem <- struct{}{}:
			acquired = true
		case <-provCtx.Done():
		}
		if !acquired {
			break
		}
		if provCtx.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func(targetIP string) {
			defer wg.Done()
			defer func() { <-sem }()
			if provCtx.Err() != nil {
				return
			}
			endpoint := fmt.Sprintf(r.baseURLs.ipInfoFmt, url.PathEscape(targetIP))
			if !isSafeGeoEndpoint(endpoint) {
				return
			}
			qctx, cancel := context.WithTimeout(provCtx, 3200*time.Millisecond)
			defer cancel()
			req, err := http.NewRequestWithContext(qctx, http.MethodGet, endpoint, nil)
			if err != nil {
				recordFailure()
				return
			}
			req.Header.Set("User-Agent", defaultUserAgent)
			req.Header.Set("Accept", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				recordFailure()
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				recordFailure()
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
			if err != nil {
				recordFailure()
				return
			}
			var item ipInfoResp
			if err := json.Unmarshal(raw, &item); err != nil {
				recordFailure()
				return
			}
			var lat, lon float64
			if latStr, lonStr, ok := strings.Cut(strings.TrimSpace(item.Loc), ","); ok {
				_, _ = fmt.Sscanf(strings.TrimSpace(latStr), "%f", &lat)
				_, _ = fmt.Sscanf(strings.TrimSpace(lonStr), "%f", &lon)
			}
			if lat == 0 && lon == 0 {
				recordFailure()
				return
			}
			asn, org := splitASField(item.Org)
			tag := ClassifyRouteTag(targetIP, asn, org, org)
			netType := classifyNetworkType(targetIP, false, false, tag, org, org)
			mu.Lock()
			successes++
			consecutiveFails = 0
			res[targetIP] = GeoPoint{
				IP:          targetIP,
				Lat:         lat,
				Lon:         lon,
				CountryCode: strings.ToUpper(strings.TrimSpace(item.Country)),
				Region:      strings.TrimSpace(item.Region),
				City:        strings.TrimSpace(item.City),
				ASN:         asn,
				Org:         org,
				ISP:         org,
				RouteTag:    tag,
				NetworkType: netType,
				Source:      "online_ipinfo",
				Resolved:    true,
				UpdatedAt:   time.Now(),
			}
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	return res
}

func splitASField(raw string) (asn string, org string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	parts := strings.SplitN(s, " ", 2)
	if strings.HasPrefix(strings.ToUpper(parts[0]), "AS") {
		asn = strings.ToUpper(parts[0])
		if len(parts) > 1 {
			org = strings.TrimSpace(parts[1])
		}
		return asn, org
	}
	return "", s
}

func classifySpecialIPGeo(ipStr string, anchor GeoPoint) (GeoPoint, bool) {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return GeoPoint{}, false
	}
	if !anchor.HasCoords() {
		anchor = DefaultLocalAnchor()
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return GeoPoint{
				IP:          ipStr,
				Lat:         anchor.Lat,
				Lon:         anchor.Lon,
				City:        anchor.City,
				CountryCode: anchor.CountryCode,
				Org:         "Proxy TUN / Fake-IP",
				RouteTag:    "Proxy TUN",
				NetworkType: "proxy",
				Source:      "offline_private",
				Resolved:    true,
			}, true
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return GeoPoint{
				IP:          ipStr,
				Lat:         anchor.Lat,
				Lon:         anchor.Lon,
				City:        anchor.City,
				CountryCode: anchor.CountryCode,
				Org:         "Carrier-Grade NAT / Overlay",
				RouteTag:    "CGNAT",
				NetworkType: "local",
				Source:      "offline_private",
				Resolved:    true,
			}, true
		}
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		org := "LAN Gateway"
		tag := "LAN"
		if ip.IsLoopback() {
			org = "Localhost"
			tag = "Local"
		}
		return GeoPoint{
			IP:          ipStr,
			Lat:         anchor.Lat,
			Lon:         anchor.Lon,
			City:        anchor.City,
			CountryCode: anchor.CountryCode,
			Org:         org,
			RouteTag:    tag,
			NetworkType: "local",
			Source:      "offline_private",
			Resolved:    true,
		}, true
	}
	return GeoPoint{}, false
}

// ClassifyRouteTag 基于 IP 网段前缀、ASN 与运营商名称精准识别主流国际骨干线路与云厂特征
func ClassifyRouteTag(ipStr, asn, org, isp string) string {
	asnUp := strings.ToUpper(strings.TrimSpace(asn))
	hay := strings.ToLower(org + " " + isp)

	if strings.HasPrefix(ipStr, "59.43.") {
		return "CN2 GIA"
	}
	if strings.HasPrefix(ipStr, "202.97.") {
		return "CT 163"
	}
	if strings.HasPrefix(ipStr, "218.105.") || strings.HasPrefix(ipStr, "210.51.") {
		return "CU 9929"
	}
	if strings.HasPrefix(ipStr, "219.158.") {
		return "CU 4837"
	}
	if strings.HasPrefix(ipStr, "223.120.") || strings.HasPrefix(ipStr, "223.118.") || strings.HasPrefix(ipStr, "223.119.") {
		return "CMI"
	}
	if strings.HasPrefix(ipStr, "221.183.") {
		return "CMNet"
	}

	switch asnUp {
	case "AS4809":
		return "CN2"
	case "AS4134":
		return "CT 163"
	case "AS4837":
		return "CU 4837"
	case "AS9929":
		return "CU 9929"
	case "AS58453":
		return "CMI"
	case "AS9808":
		return "CMNet"
	case "AS4538":
		return "CERNET"
	case "AS13335":
		return "Cloudflare"
	case "AS15169":
		return "Google"
	case "AS16509", "AS14618":
		return "AWS"
	case "AS8075":
		return "Azure"
	case "AS36459":
		return "GitHub"
	case "AS54113":
		return "Fastly"
	case "AS20940", "AS16625":
		return "Akamai"
	case "AS2914":
		return "NTT"
	case "AS1299":
		return "Arelion"
	case "AS3257":
		return "GTT"
	case "AS174":
		return "Cogent"
	case "AS3491":
		return "PCCW"
	case "AS6939":
		return "HE.net"
	case "AS45102", "AS37963":
		return "Aliyun"
	case "AS132203", "AS45090":
		return "Tencent"
	case "AS136907":
		return "HuaweiCloud"
	case "AS32934":
		return "Meta"
	case "AS20473":
		return "Vultr"
	case "AS14061":
		return "DigitalOcean"
	case "AS63949":
		return "Linode"
	case "AS24940":
		return "Hetzner"
	}

	switch {
	case strings.Contains(hay, "cloudflare"):
		return "Cloudflare"
	case strings.Contains(hay, "google"):
		return "Google"
	case strings.Contains(hay, "amazon"), strings.Contains(hay, "aws"):
		return "AWS"
	case strings.Contains(hay, "microsoft"), strings.Contains(hay, "azure"):
		return "Azure"
	case strings.Contains(hay, "github"):
		return "GitHub"
	case strings.Contains(hay, "fastly"):
		return "Fastly"
	case strings.Contains(hay, "akamai"):
		return "Akamai"
	case strings.Contains(hay, "alibaba"), strings.Contains(hay, "aliyun"):
		return "Aliyun"
	case strings.Contains(hay, "tencent"):
		return "Tencent"
	case strings.Contains(hay, "china telecom") && strings.Contains(hay, "cn2"):
		return "CN2"
	case strings.Contains(hay, "china telecom"), strings.Contains(hay, "chinanet"):
		return "CT 163"
	case strings.Contains(hay, "china unicom"):
		return "CU 4837"
	case strings.Contains(hay, "china mobile"):
		return "CMI"
	default:
		return ""
	}
}

// classifyNetworkType 按「显式代理 > 显式 CDN > 显式 hosting/云机房 > 显式骨干路由前缀 > 家宽/宽带运营商 > 骨干网」优先级准确分类
func classifyNetworkType(ipStr string, hosting, isProxy bool, routeTag, org, isp string) string {
	if isProxy {
		return "proxy"
	}
	hay := strings.ToLower(org + " " + isp)

	// 1. 明确 CDN 边缘
	switch routeTag {
	case "Cloudflare", "Fastly", "Akamai":
		return "cdn"
	}
	if strings.Contains(hay, "cdn") || strings.Contains(hay, "anycast") {
		return "cdn"
	}

	// 2. 上游显式 hosting=true 优先于运营商 ASN 归类，避免电信/联通托管机房被误标为 backbone
	if hosting {
		return "datacenter"
	}

	// 3. 明确公有云与 VPS 托管商
	switch routeTag {
	case "AWS", "Azure", "Google", "Aliyun", "Tencent", "HuaweiCloud", "Vultr", "DigitalOcean", "Linode", "Hetzner":
		return "datacenter"
	}
	if strings.Contains(hay, "cloud") || strings.Contains(hay, "datacenter") || strings.Contains(hay, "data center") ||
		strings.Contains(hay, "hosting") || strings.Contains(hay, "server") || strings.Contains(hay, "vps") ||
		strings.Contains(hay, "idc") || strings.Contains(hay, "colocation") {
		return "datacenter"
	}

	// 4. 明确的国际骨干路由器前缀或纯 Tier-1 传输商
	if strings.HasPrefix(ipStr, "59.43.") || strings.HasPrefix(ipStr, "202.97.") ||
		strings.HasPrefix(ipStr, "219.158.") || strings.HasPrefix(ipStr, "218.105.") ||
		strings.HasPrefix(ipStr, "210.51.") || strings.HasPrefix(ipStr, "223.120.") ||
		strings.HasPrefix(ipStr, "221.183.") {
		return "backbone"
	}
	switch routeTag {
	case "CN2 GIA", "CN2", "CU 9929", "NTT", "Arelion", "GTT", "Cogent", "PCCW", "HE.net":
		return "backbone"
	}

	// 5. 普通宽带接入运营商（家宽/移动网）
	if strings.Contains(hay, "telecom") || strings.Contains(hay, "unicom") || strings.Contains(hay, "mobile") ||
		strings.Contains(hay, "chinanet") || strings.Contains(hay, "comcast") || strings.Contains(hay, "verizon") ||
		strings.Contains(hay, "at&t") || strings.Contains(hay, "broadband") || strings.Contains(hay, "fiber") ||
		strings.Contains(hay, "cable") || strings.Contains(hay, "residential") {
		return "residential"
	}

	// 6. 其余未命中宽带特征的通用骨干标签
	switch routeTag {
	case "CT 163", "CU 4837", "CMI", "CMNet", "CERNET":
		return "backbone"
	}
	return "datacenter"
}

func estimateOfflinePublicIP(ipStr string) GeoPoint {
	pt := GeoPoint{
		IP:       ipStr,
		RouteTag: ClassifyRouteTag(ipStr, "", "", ""),
		Source:   "offline_prefix",
	}
	switch {
	case strings.HasPrefix(ipStr, "1.1.1.") || strings.HasPrefix(ipStr, "1.0.0.") || strings.HasPrefix(ipStr, "104.16.") ||
		strings.HasPrefix(ipStr, "104.17.") || strings.HasPrefix(ipStr, "104.18.") || strings.HasPrefix(ipStr, "104.19.") ||
		strings.HasPrefix(ipStr, "172.64.") || strings.HasPrefix(ipStr, "172.67."):
		pt.Lat, pt.Lon = 37.77, -122.42
		pt.City, pt.Country, pt.CountryCode = "San Francisco", "United States", "US"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS13335", "Cloudflare, Inc.", "Cloudflare", "cdn"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "8.8.8.") || strings.HasPrefix(ipStr, "8.8.4.") || strings.HasPrefix(ipStr, "142.250.") || strings.HasPrefix(ipStr, "172.217."):
		pt.Lat, pt.Lon = 37.39, -122.08
		pt.City, pt.Country, pt.CountryCode = "Mountain View", "United States", "US"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS15169", "Google LLC", "Google", "datacenter"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "140.82.") || strings.HasPrefix(ipStr, "20.205."):
		pt.Lat, pt.Lon = 37.77, -122.42
		pt.City, pt.Country, pt.CountryCode = "San Francisco", "United States", "US"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS36459", "GitHub, Inc.", "GitHub", "datacenter"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "223.5.") || strings.HasPrefix(ipStr, "223.6."):
		pt.Lat, pt.Lon = 30.27, 120.15
		pt.City, pt.Country, pt.CountryCode = "Hangzhou", "China", "CN"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS37963", "Alibaba Cloud", "Aliyun", "datacenter"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "59.43."):
		pt.Lat, pt.Lon = 31.23, 121.47
		pt.City, pt.Country, pt.CountryCode = "Shanghai", "China", "CN"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS4809", "China Telecom CN2", "CN2 GIA", "backbone"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "202.97."):
		pt.Lat, pt.Lon = 31.23, 121.47
		pt.City, pt.Country, pt.CountryCode = "Shanghai", "China", "CN"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS4134", "ChinaNet 163 Backbone", "CT 163", "backbone"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "219.158."):
		pt.Lat, pt.Lon = 39.90, 116.40
		pt.City, pt.Country, pt.CountryCode = "Beijing", "China", "CN"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS4837", "China Unicom Backbone", "CU 4837", "backbone"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "218.105.") || strings.HasPrefix(ipStr, "210.51."):
		pt.Lat, pt.Lon = 31.23, 121.47
		pt.City, pt.Country, pt.CountryCode = "Shanghai", "China", "CN"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS9929", "China Unicom Premium", "CU 9929", "backbone"
		pt.Resolved = true
	case strings.HasPrefix(ipStr, "223.120.") || strings.HasPrefix(ipStr, "223.118.") || strings.HasPrefix(ipStr, "223.119."):
		pt.Lat, pt.Lon = 22.32, 114.17
		pt.City, pt.Country, pt.CountryCode = "Hong Kong", "Hong Kong", "HK"
		pt.ASN, pt.Org, pt.RouteTag, pt.NetworkType = "AS58453", "China Mobile International", "CMI", "backbone"
		pt.Resolved = true
	}
	return pt
}

// DefaultLocalAnchor 返回离线尚未定位时的温和默认本机锚点（按地区与时区智能选择）
func DefaultLocalAnchor() GeoPoint {
	_, offset := time.Now().Zone()
	switch {
	case offset == 8*3600:
		return GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", Country: "China", CountryCode: "CN", NetworkType: "local", Source: "offline_colo", Resolved: true}
	case offset == 9*3600:
		return GeoPoint{Lat: 35.68, Lon: 139.69, City: "Tokyo", Country: "Japan", CountryCode: "JP", NetworkType: "local", Source: "offline_colo", Resolved: true}
	case offset >= -8*3600 && offset <= -5*3600:
		return GeoPoint{Lat: 37.77, Lon: -122.42, City: "San Francisco", Country: "United States", CountryCode: "US", NetworkType: "local", Source: "offline_colo", Resolved: true}
	case offset >= 0 && offset <= 2*3600:
		return GeoPoint{Lat: 50.11, Lon: 8.68, City: "Frankfurt", Country: "Germany", CountryCode: "DE", NetworkType: "local", Source: "offline_colo", Resolved: true}
	default:
		return GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", Country: "China", CountryCode: "CN", NetworkType: "local", Source: "offline_colo", Resolved: true}
	}
}

// LookupCloudflareColo 根据 Cloudflare 3 字母 IATA 机场码离线秒查精准经纬度与城市
func LookupCloudflareColo(colo string) (GeoPoint, bool) {
	code := strings.ToUpper(strings.TrimSpace(colo))
	if code == "" {
		return GeoPoint{}, false
	}
	entry, ok := cloudflareColoCoords[code]
	if !ok {
		return GeoPoint{}, false
	}
	return GeoPoint{
		Lat:         entry.lat,
		Lon:         entry.lon,
		City:        entry.city,
		CountryCode: entry.cc,
		Org:         "Cloudflare Edge (" + code + ")",
		RouteTag:    "Cloudflare",
		NetworkType: "cdn",
		Source:      "offline_colo",
		Resolved:    true,
	}, true
}

type coloGeoEntry struct {
	city string
	cc   string
	lat  float64
	lon  float64
}

var cloudflareColoCoords = map[string]coloGeoEntry{
	"HKG": {"Hong Kong", "HK", 22.31, 113.91},
	"SIN": {"Singapore", "SG", 1.36, 103.99},
	"NRT": {"Tokyo", "JP", 35.76, 140.39},
	"HND": {"Tokyo", "JP", 35.55, 139.78},
	"KIX": {"Osaka", "JP", 34.43, 135.24},
	"FUK": {"Fukuoka", "JP", 33.59, 130.45},
	"ICN": {"Seoul", "KR", 37.46, 126.44},
	"TPE": {"Taipei", "TW", 25.08, 121.23},
	"KHH": {"Kaohsiung", "TW", 22.58, 120.35},
	"MFM": {"Macau", "MO", 22.15, 113.59},
	"BKK": {"Bangkok", "TH", 13.69, 100.75},
	"KUL": {"Kuala Lumpur", "MY", 2.75, 101.71},
	"CGK": {"Jakarta", "ID", -6.13, 106.66},
	"MNL": {"Manila", "PH", 14.51, 121.02},
	"SGN": {"Ho Chi Minh City", "VN", 10.82, 106.65},
	"HAN": {"Hanoi", "VN", 21.22, 105.81},
	"BOM": {"Mumbai", "IN", 19.09, 72.87},
	"DEL": {"New Delhi", "IN", 28.57, 77.10},
	"MAA": {"Chennai", "IN", 12.99, 80.17},
	"BLR": {"Bengaluru", "IN", 13.20, 77.71},
	"SYD": {"Sydney", "AU", -33.95, 151.18},
	"MEL": {"Melbourne", "AU", -37.67, 144.84},
	"BNE": {"Brisbane", "AU", -27.38, 153.12},
	"PER": {"Perth", "AU", -31.94, 115.97},
	"AKL": {"Auckland", "NZ", -37.01, 174.79},
	"SJC": {"San Jose", "US", 37.36, -121.93},
	"SFO": {"San Francisco", "US", 37.62, -122.38},
	"LAX": {"Los Angeles", "US", 33.94, -118.41},
	"SEA": {"Seattle", "US", 47.45, -122.31},
	"PDX": {"Portland", "US", 45.59, -122.60},
	"LAS": {"Las Vegas", "US", 36.08, -115.15},
	"DEN": {"Denver", "US", 39.86, -104.67},
	"DFW": {"Dallas", "US", 32.90, -97.04},
	"IAH": {"Houston", "US", 29.98, -95.34},
	"ORD": {"Chicago", "US", 41.98, -87.90},
	"ATL": {"Atlanta", "US", 33.64, -84.43},
	"MIA": {"Miami", "US", 25.80, -80.29},
	"IAD": {"Ashburn", "US", 38.94, -77.46},
	"EWR": {"Newark", "US", 40.69, -74.17},
	"JFK": {"New York", "US", 40.64, -73.78},
	"BOS": {"Boston", "US", 42.36, -71.01},
	"YVR": {"Vancouver", "CA", 49.19, -123.18},
	"YYZ": {"Toronto", "CA", 43.68, -79.63},
	"YUL": {"Montreal", "CA", 45.47, -73.74},
	"LHR": {"London", "GB", 51.47, -0.45},
	"MAN": {"Manchester", "GB", 53.35, -2.27},
	"FRA": {"Frankfurt", "DE", 50.03, 8.57},
	"MUC": {"Munich", "DE", 48.35, 11.79},
	"DUS": {"Dusseldorf", "DE", 51.29, 6.77},
	"AMS": {"Amsterdam", "NL", 52.31, 4.76},
	"CDG": {"Paris", "FR", 49.01, 2.55},
	"MRS": {"Marseille", "FR", 43.44, 5.21},
	"MAD": {"Madrid", "ES", 40.47, -3.56},
	"BCN": {"Barcelona", "ES", 41.30, 2.08},
	"MXP": {"Milan", "IT", 45.63, 8.72},
	"FCO": {"Rome", "IT", 41.80, 12.24},
	"ZRH": {"Zurich", "CH", 47.46, 8.55},
	"VIE": {"Vienna", "AT", 48.11, 16.57},
	"PRG": {"Prague", "CZ", 50.10, 14.26},
	"WAW": {"Warsaw", "PL", 52.17, 20.97},
	"ARN": {"Stockholm", "SE", 59.65, 17.92},
	"CPH": {"Copenhagen", "DK", 55.62, 12.66},
	"OSL": {"Oslo", "NO", 60.19, 11.10},
	"HEL": {"Helsinki", "FI", 60.32, 24.96},
	"DUB": {"Dublin", "IE", 53.42, -6.27},
	"LIS": {"Lisbon", "PT", 38.77, -9.13},
	"IST": {"Istanbul", "TR", 41.28, 28.75},
	"DXB": {"Dubai", "AE", 25.25, 55.36},
	"DOH": {"Doha", "QA", 25.27, 51.61},
	"RUH": {"Riyadh", "SA", 24.96, 46.70},
	"JNB": {"Johannesburg", "ZA", -26.14, 28.25},
	"CPT": {"Cape Town", "ZA", -33.97, 18.60},
	"GRU": {"Sao Paulo", "BR", -23.43, -46.47},
	"GIG": {"Rio de Janeiro", "BR", -22.81, -43.25},
	"EZE": {"Buenos Aires", "AR", -34.82, -58.54},
	"SCL": {"Santiago", "CL", -33.39, -70.79},
	"BOG": {"Bogota", "CO", 4.70, -74.15},
	"MEX": {"Mexico City", "MX", 19.44, -99.07},
	"PEK": {"Beijing", "CN", 40.08, 116.58},
	"PVG": {"Shanghai", "CN", 31.14, 121.81},
	"SHA": {"Shanghai", "CN", 31.20, 121.34},
	"CAN": {"Guangzhou", "CN", 23.39, 113.30},
	"SZX": {"Shenzhen", "CN", 22.64, 113.81},
	"CTU": {"Chengdu", "CN", 30.58, 103.95},
	"HGH": {"Hangzhou", "CN", 30.23, 120.43},
	"WUH": {"Wuhan", "CN", 30.78, 114.21},
	"XIY": {"Xi'an", "CN", 34.45, 108.75},
	"NKG": {"Nanjing", "CN", 31.74, 118.86},
}

// BuiltinTargetFallbackGeo 为内置探测目标提供离线兜底坐标（在线 GeoIP 返回后自动替换为真实机房坐标）
func BuiltinTargetFallbackGeo(target ProbeTarget) GeoPoint {
	id := strings.ToLower(strings.TrimSpace(target.ID))
	rawURL := strings.ToLower(strings.TrimSpace(target.URL))
	switch {
	case id == "dom-baidu" || id == "dom-tuna" || id == "api-moonshot" || id == "api-zhipu" ||
		strings.Contains(rawURL, "baidu.com") || strings.Contains(rawURL, "tsinghua.edu.cn") ||
		strings.Contains(rawURL, "moonshot.cn") || strings.Contains(rawURL, "bigmodel.cn") ||
		strings.Contains(rawURL, "kimi.com") || strings.Contains(rawURL, "zhipu"):
		return GeoPoint{Lat: 39.90, Lon: 116.40, City: "Beijing", Country: "China", CountryCode: "CN", Source: "offline_prefix", Resolved: true}
	case id == "dom-aliyun" || id == "reg-npmmirror" || id == "api-deepseek" ||
		strings.Contains(rawURL, "aliyun.com") || strings.Contains(rawURL, "npmmirror.com") ||
		strings.Contains(rawURL, "deepseek.com") || strings.Contains(rawURL, "qwen"):
		return GeoPoint{Lat: 30.27, Lon: 120.15, City: "Hangzhou", Country: "China", CountryCode: "CN", Source: "offline_prefix", Resolved: true}
	case id == "dom-qq" || strings.Contains(rawURL, "qq.com") || strings.Contains(rawURL, "tencent") ||
		strings.Contains(rawURL, "codebuddy") || strings.Contains(rawURL, "workbuddy"):
		return GeoPoint{Lat: 22.54, Lon: 114.06, City: "Shenzhen", Country: "China", CountryCode: "CN", Source: "offline_prefix", Resolved: true}
	case strings.Contains(rawURL, "minimaxi") || strings.Contains(rawURL, "minimax"):
		return GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", Country: "China", CountryCode: "CN", Source: "offline_prefix", Resolved: true}
	case id == "glb-cf" || strings.Contains(rawURL, "cloudflare.com"):
		return GeoPoint{Lat: 35.68, Lon: 139.69, City: "Tokyo", Country: "Japan", CountryCode: "JP", RouteTag: "Cloudflare", Source: "offline_prefix", Resolved: true}
	case id == "glb-google" || id == "api-gemini" || strings.Contains(rawURL, "google.com") ||
		strings.Contains(rawURL, "googleapis.com") || strings.Contains(rawURL, "antigravity"):
		return GeoPoint{Lat: 37.39, Lon: -122.08, City: "Mountain View", Country: "United States", CountryCode: "US", RouteTag: "Google", Source: "offline_prefix", Resolved: true}
	case id == "glb-ms" || strings.Contains(rawURL, "microsoft.com") || strings.Contains(rawURL, "kiro.dev") || strings.Contains(rawURL, "aws"):
		return GeoPoint{Lat: 47.61, Lon: -122.33, City: "Seattle", Country: "United States", CountryCode: "US", RouteTag: "AWS", Source: "offline_prefix", Resolved: true}
	case id == "api-anthropic" || strings.Contains(rawURL, "anthropic.com") || strings.Contains(rawURL, "claude.ai") ||
		id == "api-openrouter" || id == "reg-pypi" || id == "reg-crates" ||
		strings.Contains(rawURL, "openrouter") || strings.Contains(rawURL, "pypi.org") || strings.Contains(rawURL, "crates.io"):
		return GeoPoint{Lat: 39.04, Lon: -77.49, City: "Ashburn", Country: "United States", CountryCode: "US", RouteTag: "AWS", Source: "offline_prefix", Resolved: true}
	case id == "api-xai" || strings.Contains(rawURL, "x.ai") || strings.Contains(rawURL, "grok"):
		return GeoPoint{Lat: 35.15, Lon: -90.05, City: "Memphis", Country: "United States", CountryCode: "US", Source: "offline_prefix", Resolved: true}
	case id == "glb-github" || id == "glb-gh-api" || id == "reg-gh-raw" || strings.Contains(rawURL, "github"):
		return GeoPoint{Lat: 38.94, Lon: -77.46, City: "Virginia", Country: "United States", CountryCode: "US", RouteTag: "GitHub", Source: "offline_prefix", Resolved: true}
	case strings.Contains(rawURL, "opencode") || strings.Contains(rawURL, "mistral") || strings.Contains(rawURL, "jetbrains"):
		return GeoPoint{Lat: 50.11, Lon: 8.68, City: "Frankfurt", Country: "Germany", CountryCode: "DE", Source: "offline_prefix", Resolved: true}
	case strings.Contains(rawURL, "zed.dev") || strings.Contains(rawURL, "aider") || strings.Contains(rawURL, "goose") || strings.Contains(rawURL, "cline") || strings.Contains(rawURL, "roocode"):
		return GeoPoint{Lat: 40.71, Lon: -74.01, City: "New York", Country: "United States", CountryCode: "US", Source: "offline_prefix", Resolved: true}
	case id == "api-openai" || id == "reg-npm" || strings.Contains(rawURL, "openai.com") || strings.Contains(rawURL, "cursor.com") || strings.Contains(rawURL, "npmjs.org"):
		return GeoPoint{Lat: 37.77, Lon: -122.42, City: "San Francisco", Country: "United States", CountryCode: "US", Source: "offline_prefix", Resolved: true}
	case target.Category == CatDomestic:
		return GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", Country: "China", CountryCode: "CN", Source: "offline_prefix", Resolved: true}
	default:
		return GeoPoint{Lat: 1.35, Lon: 103.82, City: "Singapore", Country: "Singapore", CountryCode: "SG", Source: "offline_prefix", Resolved: true}
	}
}
