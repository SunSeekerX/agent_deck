package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"agent_deck/internal/core/storage"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/netproxy"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	mapModeTrace       = "trace"
	mapModeTopology    = "topology"
	mapModeConnections = "connections"

	mapStyleVector    = "vector"
	mapStyleDotMatrix = "dot_matrix"

	geoCacheKVNamespace = "net_geoip_v1"
)

type pebbleGeoCache struct {
	kv *storage.KVStore
}

func (c *pebbleGeoCache) Get(key string) ([]byte, bool) {
	if c == nil || c.kv == nil {
		return nil, false
	}
	raw, ok, err := c.kv.GetCompressed(geoCacheKVNamespace, key)
	if err != nil || !ok {
		return nil, false
	}
	return raw, true
}

func (c *pebbleGeoCache) Put(key string, val []byte) {
	if c == nil || c.kv == nil || len(val) == 0 {
		return
	}
	go func() {
		_ = c.kv.PutCompressed(geoCacheKVNamespace, key, val)
	}()
}

type vectorMapCacheKey struct {
	x, y       int
	w, h       int
	zoomBucket int
	panXBucket int
	panYBucket int
}

type arcPt2 struct {
	x, y float32
}

type cachedArcGeom struct {
	fromLat, fromLon float64
	toLat, toLon     float64
	dashed           bool
	pixelSegs        [][]arcPt2
	segLens          [][]float64
	cumLen           []float64
	flatFrom         []arcPt2
	flatTo           []arcPt2
	flatSegLen       []float64
	paths            []*ui.Path
	totalLen         float64
}

type geoMapSceneCacheKey struct {
	mode           string
	locale         string
	netMode        netcheck.ProxyMode
	dark           bool
	selectedNodeID string
	domLat, domLon float64
	domIP          string
	domResolved    bool
	glbLat, glbLon float64
	glbIP          string
	glbResolved    bool
	traceTarget    string
	traceUpdatedNs int64
	traceRounds    int
	traceHopsLen   int
	traceReached   bool
	traceFirstIP   string
	traceLastIP    string
	topoCatFilter  string
	netRepRev      uint64
	netRepLen      int
	netRepFinNs    int64
	netRepReach    int
	netRepFail     int
	topoGeoLen     int
	liveProcFilter string
	liveLastNs     int64
	liveConnsLen   int
	liveGeoLen     int
	sceneDataRev   uint64
}

type cachedGridOverlay struct {
	valid       bool
	key         vectorMapCacheKey
	gridPath    *ui.Path
	equatorPath *ui.Path
}

type cachedDotMatrixLayer struct {
	valid      bool
	key        vectorMapCacheKey
	innerRects []ui.Rect
	edgeRects  []ui.Rect
	dotR       float32
	edgeR      float32
}

type cachedRegionAnchor struct {
	x, y  float32
	label string
}

type cachedProjectedNode struct {
	node            geoMapNode
	x, y            float32
	visible         bool
	col             style.Color
	isActive        bool
	isImportant     bool
	outerR          float32
	coreR           float32
	glowPath        *ui.Path
	corePath        *ui.Path
	hasLabel        bool
	labelRect       ui.Rect
	labelBorderPath *ui.Path
	labelBorderCol  style.Color
	labelText       string
}

type cachedNodeTooltip struct {
	valid      bool
	card       ui.Rect
	borderPath *ui.Path
	borderCol  style.Color
	lines      []string
}

type nodeLayerCacheKey struct {
	cam         vectorMapCacheKey
	sceneGen    uint64
	dark        bool
	hoveredID   string
	selectedID  string
	privacyMask bool
}

type cachedNodeLayer struct {
	valid   bool
	key     nodeLayerCacheKey
	nodes   []cachedProjectedNode
	tooltip cachedNodeTooltip
}

type routeMapState struct {
	Mode       string // trace | topology | connections
	Style      string // vector | dot_matrix
	AnimPaused bool

	// 地图相机与交互态
	Zoom           float32
	PanX           float32
	PanY           float32
	DragActive     bool
	DragStartX     float32
	DragStartY     float32
	DragLastX      float32
	DragLastY      float32
	DragMoved      bool
	LastRect       ui.Rect
	HasRect        bool
	MouseX         float32
	MouseY         float32
	MouseInside    bool
	HoveredNodeID  string
	SelectedNodeID string

	// 矢量陆地路径、点阵底图、网格、节点与大圆弧几何缓存（仅在视口位置/尺寸、场景或主题变化时重建，确保 60/120fps 近零 CPU）
	vecCacheKey       vectorMapCacheKey
	vecLandPaths      []*ui.Path
	vecRegionAnchors  []cachedRegionAnchor
	vecCacheValid     bool
	gridCache         cachedGridOverlay
	dotMatrixCache    cachedDotMatrixLayer
	nodeLayerCache    cachedNodeLayer
	arcCacheKey       vectorMapCacheKey
	arcGeomCache      map[string]cachedArcGeom
	arcGeomBuilds     int
	sceneDataRev      uistore.Revision
	sceneCacheValid   bool
	sceneCacheKey     geoMapSceneCacheKey
	cachedScene       geoMapScene
	sceneCacheGen     uint64
	sceneBuilds       int
	lastThemeDark     bool
	lastSceneArcCount int

	// 共享三层混合 GeoIP 引擎
	GeoResolver *netcheck.GeoResolver

	// Mode 0: 路由追踪 & 持续 MTR
	TraceTarget     string
	TraceContinuous bool
	TraceRunning    bool
	TraceSession    netcheck.RouteTraceSession
	TraceRunner     uistore.LatestRunner

	// Mode 1: 连通性全景飞线
	TopoCatFilter     string // all | domestic | global | registry | ai_api | agent_site
	TopoGeoMap        map[string]netcheck.GeoPoint
	TopoEnriching     bool
	TopoLastReportAt  time.Time
	TopoLastReportRev uint64
	TopoReportSeen    bool
	TopoRetryAfter    time.Time
	TopoEnrichRunner  uistore.LatestRunner

	// Mode 2: 本机进程实时外连雷达
	LiveConns          []sysnet.ActiveConnection
	LiveGroups         []sysnet.ConnectionProcessGroup
	LiveGeoMap         map[string]netcheck.GeoPoint
	LiveProcFilter     string // all | ai_agent | proxy | node | browser | <processName>
	LiveIncludePrivate bool
	LiveAutoRefresh    bool
	LiveLoaded         bool
	LiveScanning       bool
	LiveLastAt         time.Time
	LiveErr            string
	LiveRunner         uistore.LatestRunner
	LiveGeoRunner      uistore.LatestRunner
	LiveGeoProxyKey    string

	// 出口画像、DNS 泄漏与 AI 服务地区可用性体检
	ExitAudit         netcheck.ExitAuditReport
	ExitAuditLoaded   bool
	ExitAuditRunning  bool
	ExitAuditExpanded bool
	ExitAuditProxyKey string
	ExitAuditRunner   uistore.LatestRunner
	ProxyContextKey   string
}

func (m *Module) ensureRouteMapUI() *routeMapState {
	if m.mapWS == nil {
		var store netcheck.GeoCacheStore
		if h := m.hub(); h != nil && h.KV != nil {
			store = &pebbleGeoCache{kv: h.KV}
		}
		m.mapWS = &routeMapState{
			Mode:              mapModeTrace,
			Style:             mapStyleVector,
			Zoom:              1.05,
			TraceTarget:       "api.openai.com",
			TopoCatFilter:     "all",
			TopoGeoMap:        map[string]netcheck.GeoPoint{},
			LiveGeoMap:        map[string]netcheck.GeoPoint{},
			LiveProcFilter:    "all",
			LiveAutoRefresh:   true,
			ExitAuditExpanded: false,
			GeoResolver:       netcheck.NewGeoResolver(store),
			ProxyContextKey:   m.currentProxyContextKey(),
		}
	}
	if m.mapWS.GeoResolver == nil {
		var store netcheck.GeoCacheStore
		if h := m.hub(); h != nil && h.KV != nil {
			store = &pebbleGeoCache{kv: h.KV}
		}
		m.mapWS.GeoResolver = netcheck.NewGeoResolver(store)
	}
	if m.mapWS.Zoom <= 0 {
		m.mapWS.Zoom = 1.05
	}
	if m.mapWS.Mode == "" {
		m.mapWS.Mode = mapModeTrace
	}
	if m.mapWS.Style == "" {
		m.mapWS.Style = mapStyleVector
	}
	if m.mapWS.TopoCatFilter == "" {
		m.mapWS.TopoCatFilter = "all"
	}
	if m.mapWS.LiveProcFilter == "" {
		m.mapWS.LiveProcFilter = "all"
	}
	return m.mapWS
}

func (m *Module) cancelRouteMapRunners() {
	ms := m.mapWS
	if ms == nil {
		return
	}
	ms.TraceRunner.Cancel()
	ms.TopoEnrichRunner.Cancel()
	ms.LiveRunner.Cancel()
	ms.LiveGeoRunner.Cancel()
	ms.ExitAuditRunner.Cancel()
	ms.TraceRunning = false
	ms.TraceSession.Running = false
	ms.TopoEnriching = false
	ms.LiveScanning = false
	ms.ExitAuditRunning = false
	ms.sceneDataRev.Bump()
	m.syncTickNeedFlags()
}

// stopRouteMapBackgroundWork 离开地图页签或整个网络模块时停止持续追踪/MTR 与实时外连采样，确保切出零后台轮询
func (m *Module) stopRouteMapBackgroundWork() {
	ms := m.mapWS
	if ms == nil {
		return
	}
	if ms.TraceRunning || ms.TraceSession.Running {
		m.StopRouteTrace()
	} else {
		ms.TraceRunner.Cancel()
	}
	ms.LiveRunner.Cancel()
	ms.LiveGeoRunner.Cancel()
	ms.LiveScanning = false
	ms.TopoEnrichRunner.Cancel()
	ms.TopoEnriching = false
	m.syncTickNeedFlags()
}

// setRouteMapMode 切换地图子模式并主动停止离开模式对应的后台持续探测任务
func (m *Module) setRouteMapMode(mode string) {
	ms := m.ensureRouteMapUI()
	prev := ms.Mode
	if prev == mapModeTrace && mode != mapModeTrace {
		m.StopRouteTrace()
	}
	if prev == mapModeConnections && mode != mapModeConnections {
		ms.LiveRunner.Cancel()
		ms.LiveGeoRunner.Cancel()
		ms.LiveScanning = false
	}
	if prev == mapModeTopology && mode != mapModeTopology {
		ms.TopoEnrichRunner.Cancel()
		ms.TopoEnriching = false
	}
	ms.Mode = mode
	ms.SelectedNodeID = ""
	ms.sceneDataRev.Bump()
	m.syncTickNeedFlags()
	m.mapRev.Bump()
}

// effectiveOriginGeo 返回当前地图的本机起点锚点（优先使用出口体检探测到的国内真实城市坐标）
func (m *Module) effectiveOriginGeo() netcheck.GeoPoint {
	ms := m.ensureRouteMapUI()
	if ms.ExitAudit.DomesticExit.HasCoords() {
		return ms.ExitAudit.DomesticExit
	}
	if ms.ExitAudit.GlobalExit.HasCoords() && m.netMode == netcheck.ProxyDirect {
		return ms.ExitAudit.GlobalExit
	}
	return netcheck.DefaultLocalAnchor()
}

// effectiveProxyExitGeo 返回当前生效代理的海外出口节点坐标（仅采信真实定位到的出口坐标，绝不用 Cloudflare 服务端机房伪装客户端出口）
func (m *Module) effectiveProxyExitGeo() *netcheck.GeoPoint {
	ms := m.ensureRouteMapUI()
	if m.netMode == netcheck.ProxyDirect {
		return nil
	}
	candidate := ms.ExitAudit.GlobalExit
	if !candidate.HasCoords() {
		return nil
	}
	origin := m.effectiveOriginGeo()
	if netcheck.HaversineDistanceKm(netcheck.MapCoord{Lon: origin.Lon, Lat: origin.Lat}, netcheck.MapCoord{Lon: candidate.Lon, Lat: candidate.Lat}) < 120 {
		return nil
	}
	cp := candidate
	return &cp
}

// StartRouteTraceAsync 启动单次路由追踪（3 轮）或持续 MTR 采样，并实时流式刷新地图与跳数表
func (m *Module) StartRouteTraceAsync(target string, continuous bool) {
	ms := m.ensureRouteMapUI()
	clean := strings.TrimSpace(target)
	if clean == "" {
		clean = strings.TrimSpace(ms.TraceTarget)
	}
	if clean == "" {
		return
	}
	ms.TraceTarget = clean
	ms.TraceContinuous = continuous
	ms.SelectedNodeID = ""

	if m.isDemo() {
		m.seedDemoRouteTraceFor(clean, continuous)
		m.mapRev.Bump()
		m.tabRev.Bump()
		return
	}

	ms.TraceRunning = true
	m.syncTickNeedFlags()
	m.mapRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()
	origin := m.effectiveOriginGeo()
	proxyExit := m.effectiveProxyExitGeo()
	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	resolver := ms.GeoResolver

	ctx, seq := ms.TraceRunner.Begin(context.Background())
	runner := m.routeTraceRunner
	if runner == nil {
		runner = netcheck.RunRouteTrace
	}
	go func() {
		finalSess := runner(ctx, netcheck.RouteTraceOptions{
			Target:      clean,
			Mode:        mode,
			CustomProxy: customProxy,
			Continuous:  continuous,
			MaxHops:     22,
			Origin:      origin,
			ProxyExit:   proxyExit,
		}, resolver, func(snap netcheck.RouteTraceSession) {
			m.updateUI(func() {
				cur := m.ensureRouteMapUI()
				if !cur.TraceRunner.IsCurrent(seq) {
					uikit.MarkScopedUpdate()
					return
				}
				cur.TraceSession = snap
				cur.sceneDataRev.Bump()
				m.syncTickNeedFlags()
				m.mapRev.Bump()
			})
		})

		m.updateUI(func() {
			cur := m.ensureRouteMapUI()
			if cur.TraceRunner.Finish(seq) {
				cur.TraceSession = finalSess
				cur.TraceRunning = false
				cur.sceneDataRev.Bump()
				m.syncTickNeedFlags()
				m.mapRev.Bump()
				m.tabRev.Bump()
				uikit.BumpChrome()
			} else {
				uikit.MarkScopedUpdate()
			}
		})
	}()
}

func (m *Module) stopRouteTraceSilent() {
	ms := m.ensureRouteMapUI()
	ms.TraceRunner.Cancel()
	ms.TraceRunning = false
	ms.TraceSession.Running = false
	ms.sceneDataRev.Bump()
	m.syncTickNeedFlags()
}

// StopRouteTrace 立即停止在途的路由追踪或持续 MTR 采样
func (m *Module) StopRouteTrace() {
	m.stopRouteTraceSilent()
	m.mapRev.Bump()
	m.tabRev.Bump()
	uikit.BumpChrome()
}

// JumpToTraceTarget 从连通性诊断列表任意行一键跳转到链路地图并开始追踪目标（保留非默认端口）
func (m *Module) JumpToTraceTarget(rawURLOrHost string) {
	target := extractTraceTarget(rawURLOrHost)
	if target == "" {
		uikit.MarkScopedUpdate()
		return
	}
	ms := m.ensureRouteMapUI()
	m.setRouteMapMode(mapModeTrace)
	ms.TraceTarget = target
	m.netTab = netTabMap
	m.tabRev.Bump()
	m.StartRouteTraceAsync(target, false)
}

// JumpToDNSCompare 从连通性诊断列表任意行一键跳转到多 DNS 对比工具并立即解析
func (m *Module) JumpToDNSCompare(rawURLOrHost string) {
	hostOnly := sysnet.CleanDomainInput(rawURLOrHost)
	if hostOnly == "" {
		return
	}
	st := m.ensureSysNetUI()
	st.DNSDomain = hostOnly
	m.setActiveTab(netTabTools)
	m.runDNSCompareAsync()
}

// JumpToTLSInspect 从连通性诊断列表任意行一键跳转到 TLS 证书体检工具并立即检测（保留显式端口）
func (m *Module) JumpToTLSInspect(rawURLOrHost string) {
	target := extractHostPortForTool(rawURLOrHost)
	if target == "" {
		return
	}
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(strings.Trim(target, "[]"), "443")
	}
	st := m.ensureSysNetUI()
	st.TLSTarget = target
	m.setActiveTab(netTabTools)
	m.inspectTLSCertAsync()
}

// extractHostPortForTool 提取用于追踪与 TLS 体检的目标地址：保留显式端口，避免 https://host:8443 被静默重置为 443
func extractHostPortForTool(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			host := u.Hostname()
			if port := strings.TrimSpace(u.Port()); port != "" {
				return net.JoinHostPort(host, port)
			}
			if strings.EqualFold(u.Scheme, "http") {
				return net.JoinHostPort(host, "80")
			}
			return host
		}
	}
	if idx := strings.IndexAny(s, "/?#"); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if h, p, err := net.SplitHostPort(s); err == nil && h != "" && p != "" {
		return net.JoinHostPort(strings.Trim(h, "[]"), p)
	}
	return sysnet.CleanDomainInput(s)
}

func extractTraceTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return ""
		}
		return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
	}
	return extractHostPortForTool(s)
}

func isUsableTargetIP(item netcheck.ProbeResult) bool {
	if strings.TrimSpace(item.ViaProxy) != "" {
		// 经 HTTP/SOCKS5 代理探测时 ConnectDone 记录的是代理服务器地址，绝不能当作远端目标服务器 IP 定位
		return false
	}
	ip := strings.TrimSpace(item.ResolvedIP)
	if ip == "" {
		return false
	}
	return sysnet.IsPublicRemoteIP(ip)
}

func maskTextIfIP(s string, privacy bool) string {
	if !privacy {
		return s
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return s
	}
	if net.ParseIP(trimmed) != nil {
		return netcheck.MaskIPPrivacy(trimmed)
	}
	if host, port, err := net.SplitHostPort(trimmed); err == nil && net.ParseIP(host) != nil {
		return net.JoinHostPort(netcheck.MaskIPPrivacy(host), port)
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && net.ParseIP(u.Hostname()) != nil {
			maskedHost := netcheck.MaskIPPrivacy(u.Hostname())
			if p := u.Port(); p != "" {
				u.Host = net.JoinHostPort(maskedHost, p)
			} else {
				u.Host = maskedHost
			}
			return u.String()
		}
	}
	return s
}

type autoProxyObservation struct {
	seq   uint64
	route *netcheck.AutoProxySnapshot
}

// 后台探测只传递本次观察值，旧回调不能覆盖较新的观察结果。
func (m *Module) observeAutoProxy(mode netcheck.ProxyMode) autoProxyObservation {
	if mode != netcheck.ProxyAuto {
		return autoProxyObservation{}
	}
	seq := m.autoObservationSeq.Add(1)
	if m.autoProxyResolver != nil {
		return autoProxyObservation{seq, netcheck.NewAutoProxySnapshot(m.autoProxyResolver())}
	}
	return autoProxyObservation{seq, netcheck.ReadAutoProxy()}
}

func (m *Module) applyAutoProxy(obs autoProxyObservation) {
	if m.netMode != netcheck.ProxyAuto || obs.route == nil || obs.seq <= m.autoAppliedSeq {
		return
	}
	m.autoAppliedSeq = obs.seq
	key := obs.route.Key()
	if m.autoProxyKnown && key == m.autoProxyKey {
		return
	}
	known := m.autoProxyKnown
	m.autoProxyKey = key
	m.lastAutoProxy = obs.route.Display()
	m.autoProxyKnown = true
	m.clearDiagnosticExit()
	if known {
		m.autoProxyNeedsRecheck = true
		m.netLiveChecked = false
		m.cancelDiagnosticContext()
		m.netCustomResult = nil
		m.invalidateMapProxyContext()
	} else {
		if ms := m.mapWS; ms != nil {
			ms.ProxyContextKey = m.currentProxyContextKey()
		}
		if st := m.ipAuditUI; st != nil {
			st.ProxyContext = m.currentProxyContextKey()
		}
	}
	m.tabRev.Bump()
	m.probeRev.Bump()
	m.mapRev.Bump()
}

func (m *Module) refreshAutoProxySnapshot() *netcheck.AutoProxySnapshot {
	if m.netMode != netcheck.ProxyAuto || m.isDemo() {
		return nil
	}
	obs := m.observeAutoProxy(m.netMode)
	m.applyAutoProxy(obs)
	return obs.route
}

func (m *Module) flushAutoProxyRecheck() {
	if !m.autoProxyNeedsRecheck {
		return
	}
	if m.netMode != netcheck.ProxyAuto {
		m.autoProxyNeedsRecheck = false
		return
	}
	if !m.isNetworkVisible() {
		return
	}
	m.autoProxyNeedsRecheck = false
	switch m.netTab {
	case netTabDiag:
		m.EnsureChecked()
		m.EnsureExitAuditLoaded(false)
	case netTabMap:
		m.EnsureExitAuditLoaded(false)
		if ms := m.ensureRouteMapUI(); ms.Mode == mapModeTopology {
			m.EnsureChecked()
			m.EnsureTopoGeoEnriched(false)
		}
	}
}

func (m *Module) refreshAutoProxySnapshotAsync() {
	if m.netMode != netcheck.ProxyAuto || m.isDemo() {
		return
	}
	if m.disableDesktop() {
		m.refreshAutoProxySnapshot()
		m.flushAutoProxyRecheck()
		return
	}
	mode := m.netMode
	go func() {
		obs := m.observeAutoProxy(mode)
		m.updateUI(func() {
			m.applyAutoProxy(obs)
			m.flushAutoProxyRecheck()
			uikit.MarkScopedUpdate()
		})
	}()
}

// 仅接受使用当前身份完成的探测。End 可能先于另一个已应用的刷新被排入 UI。
func (m *Module) acceptsProxyResult(mode netcheck.ProxyMode, key string, start *netcheck.AutoProxySnapshot, end autoProxyObservation) bool {
	if mode != m.netMode {
		return false
	}
	if mode == netcheck.ProxyAuto {
		m.applyAutoProxy(end)
		accepted := start != nil && start.Key() == m.autoProxyKey && end.route != nil && end.route.Key() == m.autoProxyKey
		if !accepted {
			m.autoProxyNeedsRecheck = true
		}
		return accepted
	}
	return key == m.currentProxyContextKey()
}

func (m *Module) clearDiagnosticExit() {
	m.netReport.ExitIP = netcheck.ExitIPInfo{}
	m.netExitKey = ""
	m.netReportRev.Bump()
}

func (m *Module) currentProxyContextKey() string {
	switch m.netMode {
	case netcheck.ProxyCustom:
		proxy := netproxy.NormalizeProxyURL(m.netCustomProxy, "http")
		if proxy == "" {
			proxy = "invalid|" + strings.TrimSpace(m.netCustomProxy)
		}
		return fmt.Sprintf("%s|%x", m.netMode, sha256.Sum256([]byte(proxy)))
	case netcheck.ProxyAuto:
		return string(m.netMode) + "|" + m.autoProxyKey
	default:
		return string(m.netMode)
	}
}

// reconcileProxyContext 检测代理模式或自定义代理地址是否变更：一旦变化立即取消旧体检/旧拓扑/旧追踪并清空陈旧结果
func (m *Module) reconcileProxyContext() bool {
	ms := m.mapWS
	if ms == nil {
		return false
	}
	curKey := m.currentProxyContextKey()
	stale := ms.ProxyContextKey != "" && ms.ProxyContextKey != curKey
	stale = stale || (ms.ExitAuditProxyKey != "" && ms.ExitAuditProxyKey != curKey)
	if !stale && ms.ExitAuditLoaded {
		if ms.ExitAudit.ProxyMode != "" && ms.ExitAudit.ProxyMode != m.netMode {
			stale = true
		} else if m.netMode == netcheck.ProxyCustom {
			want := redactProxyForDisplay(netproxy.NormalizeProxyURL(m.netCustomProxy, "http"))
			got := redactProxyForDisplay(netproxy.NormalizeProxyURL(ms.ExitAudit.EffectiveProxy, "http"))
			if got != "" && got != want {
				stale = true
			}
		}
	}
	if !stale {
		ms.ProxyContextKey = curKey
		return false
	}
	m.invalidateMapProxyContext()
	return true
}

func (m *Module) invalidateMapProxyContext() {
	ms := m.ensureRouteMapUI()
	ms.ProxyContextKey = m.currentProxyContextKey()
	ms.ExitAuditRunner.Cancel()
	ms.ExitAuditRunning = false
	ms.ExitAuditLoaded = false
	ms.ExitAudit = netcheck.ExitAuditReport{}
	ms.ExitAuditProxyKey = ""

	ms.TopoEnrichRunner.Cancel()
	ms.TopoEnriching = false
	ms.TopoLastReportAt = time.Time{}
	ms.TopoReportSeen = false
	ms.TopoRetryAfter = time.Time{}
	ms.TopoGeoMap = map[string]netcheck.GeoPoint{}
	ms.LiveGeoRunner.Cancel()
	ms.LiveGeoProxyKey = ""

	if ms.TraceRunning {
		m.stopRouteTraceSilent()
	}
	ms.sceneDataRev.Bump()
	m.invalidateIPAuditProxyContext()
	m.syncTickNeedFlags()
}

// SetCustomProxyAddress 更新自定义代理地址并立即失效旧出口体检、旧诊断出口 IP、IP 体检与全景缓存
func (m *Module) SetCustomProxyAddress(raw string) {
	if m.netCustomProxy == raw {
		return
	}
	m.netCustomProxy = raw
	m.customProxyEdited()
}

func (m *Module) customProxyEdited() {
	if m.netMode == netcheck.ProxyCustom {
		if ms := m.mapWS; ms == nil || ms.ProxyContextKey != m.currentProxyContextKey() {
			m.clearDiagnosticExit()
			m.cancelDiagnosticContext()
		}
	}
	m.reconcileProxyContext()
	m.invalidateIPAuditProxyContext()
	m.tabRev.Bump()
	m.probeRev.Bump()
	m.speedRev.Bump()
	m.mapRev.Bump()
	m.ipAuditRev.Bump()
}

// EnsureExitAuditLoaded 按需触发网络出口画像与 AI 可用性体检（感知自定义代理地址变化并立即失效旧结果）
func (m *Module) EnsureExitAuditLoaded(force bool) {
	ms := m.ensureRouteMapUI()
	changed := m.reconcileProxyContext()
	if m.isDemo() {
		if !ms.ExitAuditLoaded || force || changed {
			m.seedDemoExitAudit(ms)
			if force {
				m.mapRev.Bump()
				m.probeRev.Bump()
			}
		}
		return
	}
	if ms.ExitAuditRunning {
		return
	}
	if ms.ExitAuditLoaded && !force {
		return
	}
	if m.netMode == netcheck.ProxyCustom && !force {
		if strings.TrimSpace(m.netCustomProxy) == "" {
			return
		}
		if _, _, _, _, err := netcheck.ResolveEffectiveProxyWithBypass(netcheck.ProxyCustom, m.netCustomProxy); err != nil {
			return
		}
	}
	m.refreshExitAuditAsync(force)
}

// RefreshExitAuditAsync 异步执行网络出口双栈、ASN、DNS 泄漏与 5 大 AI 服务地区可用性体检
func (m *Module) RefreshExitAuditAsync() {
	m.refreshExitAuditAsync(true)
}

func (m *Module) refreshExitAuditAsync(bumpSync bool) {
	ms := m.ensureRouteMapUI()
	if m.isDemo() {
		m.seedDemoExitAudit(ms)
		if bumpSync {
			m.mapRev.Bump()
			m.probeRev.Bump()
		}
		return
	}
	proxyKey := m.currentProxyContextKey()
	ms.ExitAuditProxyKey = proxyKey
	ms.ExitAuditRunning = true
	m.syncTickNeedFlags()
	if bumpSync {
		m.mapRev.Bump()
		m.probeRev.Bump()
		uikit.BumpChrome()
	}
	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	resolver := ms.GeoResolver
	auditFn := m.exitAuditRunner
	if auditFn == nil {
		auditFn = netcheck.RunExitAudit
	}
	type exitResult struct {
		report netcheck.ExitAuditReport
		start  *netcheck.AutoProxySnapshot
		end    autoProxyObservation
	}
	uistore.RunLatest(
		&ms.ExitAuditRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) exitResult {
			start := m.observeAutoProxy(mode)
			rep := auditFn(ctx, netcheck.ExitAuditOptions{Mode: mode, CustomProxy: customProxy, AutoProxy: start.route, Timeout: 5500 * time.Millisecond}, resolver)
			return exitResult{rep, start.route, m.observeAutoProxy(mode)}
		},
		func(out exitResult) {
			cur := m.ensureRouteMapUI()
			cur.ExitAuditRunning = false
			if !m.acceptsProxyResult(mode, proxyKey, out.start, out.end) {
				cur.ExitAuditLoaded = false
				cur.ExitAudit = netcheck.ExitAuditReport{}
				cur.ExitAuditProxyKey = ""
				m.flushAutoProxyRecheck()
				m.syncTickNeedFlags()
				m.mapRev.Bump()
				m.probeRev.Bump()
				uikit.BumpChrome()
				return
			}
			rep := out.report
			proxyKey = m.currentProxyContextKey()
			cur.ProxyContextKey = proxyKey
			cur.ExitAuditLoaded = true
			cur.ExitAuditProxyKey = proxyKey
			cur.ExitAudit = rep
			m.flushAutoProxyRecheck()
			cur.sceneDataRev.Bump()
			m.syncTickNeedFlags()
			m.mapRev.Bump()
			m.probeRev.Bump()
			uikit.BumpChrome()
		},
	)
}

type topoEnrichOutcome struct {
	geoMap    map[string]netcheck.GeoPoint
	completed bool
}

// EnsureTopoGeoEnriched 批量补全当前连通性诊断报告内全部直连公网目标 IP 的真实经纬度与 ASN（过滤代理本地 IP 且完整分批不截断）
func (m *Module) EnsureTopoGeoEnriched(force bool) {
	ms := m.ensureRouteMapUI()
	if m.isDemo() || m.netRunning || ms.TopoEnriching || len(m.netReport.Results) == 0 {
		return
	}
	if !force && ms.TopoReportSeen && ms.TopoLastReportRev == m.netReportRev.Value() && ms.TopoLastReportAt.Equal(m.netReport.FinishedAt) {
		return
	}
	if !force && time.Now().Before(ms.TopoRetryAfter) {
		return
	}
	ips := make([]string, 0, len(m.netReport.Results))
	for _, r := range m.netReport.Results {
		if isUsableTargetIP(r) {
			ips = append(ips, strings.TrimSpace(r.ResolvedIP))
		}
	}
	if len(ips) == 0 {
		return
	}

	ms.TopoEnriching = true
	if force {
		m.mapRev.Bump()
	}
	mode := m.netMode
	customProxy := strings.TrimSpace(m.netCustomProxy)
	origin := m.effectiveOriginGeo()
	resolver := ms.GeoResolver
	repAt := m.netReport.FinishedAt
	repRev := m.netReportRev.Value()

	uistore.RunLatest(
		&ms.TopoEnrichRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) topoEnrichOutcome {
			proxyURL, _, noProxy, sysOverride, perr := netcheck.ResolveEffectiveProxyWithBypass(mode, customProxy)
			if perr != nil {
				return topoEnrichOutcome{}
			}
			client, err := netcheck.BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, 6*time.Second)
			if err != nil {
				return topoEnrichOutcome{}
			}
			defer client.CloseIdleConnections()
			geoCtx, geoCancel := context.WithTimeout(ctx, 12*time.Second)
			defer geoCancel()
			geoMap := resolver.ResolveBatch(geoCtx, client, ips, origin)
			return topoEnrichOutcome{
				geoMap:    geoMap,
				completed: ctx.Err() == nil && geoCtx.Err() == nil,
			}
		},
		func(out topoEnrichOutcome) {
			cur := m.ensureRouteMapUI()
			cur.TopoEnriching = false
			if cur.TopoGeoMap == nil {
				cur.TopoGeoMap = map[string]netcheck.GeoPoint{}
			}
			for ip, pt := range out.geoMap {
				cur.TopoGeoMap[ip] = pt
			}
			if out.completed {
				cur.TopoLastReportAt = repAt
				cur.TopoLastReportRev = repRev
				cur.TopoReportSeen = true
				cur.TopoRetryAfter = time.Time{}
			} else {
				cur.TopoRetryAfter = time.Now().Add(30 * time.Second)
			}
			cur.sceneDataRev.Bump()
			m.mapRev.Bump()
		},
	)
}

type liveConnectionSnapshot struct {
	conns  []sysnet.ActiveConnection
	groups []sysnet.ConnectionProcessGroup
	geo    map[string]netcheck.GeoPoint
	err    error
}

// RefreshLiveConnectionsAsync 立即发布连接快照；定位任务独立运行，不被每三秒的列表刷新取消。
func (m *Module) RefreshLiveConnectionsAsync(force bool) {
	ms := m.ensureRouteMapUI()
	if m.isDemo() {
		if !ms.LiveLoaded || force {
			m.seedDemoLiveConnections(ms)
			if force {
				m.mapRev.Bump()
			}
		}
		return
	}
	if ms.LiveScanning || (ms.LiveLoaded && !force && time.Since(ms.LiveLastAt) < 2500*time.Millisecond) {
		return
	}
	ms.LiveScanning = true
	m.syncTickNeedFlags()
	if force {
		m.mapRev.Bump()
	}
	includePrivate := ms.LiveIncludePrivate
	origin := m.effectiveOriginGeo()
	resolver := ms.GeoResolver
	lister := m.liveConnsLister
	if lister == nil {
		lister = sysnet.ListActiveConnections
	}
	uistore.RunLatest(&ms.LiveRunner, context.Background(), m.updateUI,
		func(ctx context.Context) liveConnectionSnapshot {
			conns, err := lister(ctx, includePrivate)
			out := liveConnectionSnapshot{conns: conns, err: err}
			if err != nil {
				return out
			}
			out.groups = sysnet.GroupActiveConnectionsByProcess(conns)
			out.geo = make(map[string]netcheck.GeoPoint)
			for _, conn := range conns {
				if conn.IsPrivate || conn.RemoteAddr == "" || resolver == nil {
					continue
				}
				if pt := resolver.LookupMemoryOnly(conn.RemoteAddr, origin); pt.HasCoords() {
					out.geo[conn.RemoteAddr] = pt
				}
			}
			return out
		},
		func(out liveConnectionSnapshot) {
			cur := m.ensureRouteMapUI()
			cur.LiveScanning = false
			cur.LiveLoaded = true
			cur.LiveLastAt = time.Now()
			defer func() {
				m.syncTickNeedFlags()
				m.mapRev.Bump()
			}()
			if out.err != nil {
				cur.LiveErr = i18n.FormatError(out.err)
				return
			}
			cur.LiveErr = ""
			cur.LiveConns = out.conns
			cur.LiveGroups = out.groups
			cur.LiveGeoMap = out.geo
			cur.sceneDataRev.Bump()
			m.enrichLiveConnections()
		},
	)
}

func (m *Module) enrichLiveConnections() {
	ms := m.ensureRouteMapUI()
	proxyKey := m.currentProxyContextKey()
	if ms.LiveGeoRunner.Running() {
		if ms.LiveGeoProxyKey == proxyKey {
			return
		}
		ms.LiveGeoRunner.Cancel()
	}
	ips := make([]string, 0, len(ms.LiveConns))
	seen := make(map[string]bool, len(ms.LiveConns))
	for _, conn := range ms.LiveConns {
		if conn.IsPrivate || conn.RemoteAddr == "" || seen[conn.RemoteAddr] {
			continue
		}
		seen[conn.RemoteAddr] = true
		ips = append(ips, conn.RemoteAddr)
	}
	resolver := ms.GeoResolver
	if len(ips) == 0 || resolver == nil {
		return
	}
	mode, customProxy := m.netMode, strings.TrimSpace(m.netCustomProxy)
	origin := m.effectiveOriginGeo()
	ms.LiveGeoProxyKey = proxyKey
	uistore.RunLatest(&ms.LiveGeoRunner, context.Background(), m.updateUI,
		func(ctx context.Context) map[string]netcheck.GeoPoint {
			proxyURL, _, noProxy, sysOverride, err := netcheck.ResolveEffectiveProxyWithBypass(mode, customProxy)
			if err != nil {
				return nil
			}
			client, err := netcheck.BuildHTTPClientWithBypass(proxyURL, noProxy, sysOverride, 3500*time.Millisecond)
			if err != nil {
				return nil
			}
			defer client.CloseIdleConnections()
			geoCtx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
			defer cancel()
			return resolver.ResolveBatch(geoCtx, client, ips, origin)
		},
		func(points map[string]netcheck.GeoPoint) {
			if m.currentProxyContextKey() != proxyKey {
				uikit.MarkScopedUpdate()
				return
			}
			cur := m.ensureRouteMapUI()
			if cur.LiveGeoMap == nil {
				cur.LiveGeoMap = make(map[string]netcheck.GeoPoint)
			}
			for _, conn := range cur.LiveConns {
				if pt, ok := points[conn.RemoteAddr]; ok && pt.HasCoords() {
					cur.LiveGeoMap[conn.RemoteAddr] = pt
				}
			}
			cur.sceneDataRev.Bump()
			m.mapRev.Bump()
		},
	)
}

// seedDemoRouteMap 填充演示模式下的完整链路地图、出口画像与本机外连雷达数据
func (m *Module) seedDemoRouteMap() {
	ms := m.ensureRouteMapUI()
	m.seedDemoExitAudit(ms)
	m.seedDemoRouteTraceFor(firstNonEmpty(ms.TraceTarget, "api.openai.com"), false)
	m.seedDemoLiveConnections(ms)
}

func (m *Module) seedDemoExitAudit(ms *routeMapState) {
	ms.ExitAuditLoaded = true
	ms.ExitAuditRunning = false
	ms.ExitAuditProxyKey = m.currentProxyContextKey()
	demoProxy := "http://127.0.0.1:7890"
	if m.netMode == netcheck.ProxyDirect {
		demoProxy = ""
	} else if m.netMode == netcheck.ProxyCustom {
		demoProxy = redactProxyForDisplay(strings.TrimSpace(m.netCustomProxy))
	}
	ytOK := true
	ms.ExitAudit = netcheck.ExitAuditReport{
		ProxyMode:      m.netMode,
		EffectiveProxy: demoProxy,
		LocalIPs:       []string{"192.168.1.108"},
		DomesticExit: netcheck.GeoPoint{
			IP: "116.231.42.88", Lat: 31.23, Lon: 121.47,
			Country: "China", CountryCode: "CN", City: "Shanghai",
			ASN: "AS4812", Org: "China Telecom Shanghai", ISP: "China Telecom",
			RouteTag: "CT 163", NetworkType: "residential", Source: "cache", Resolved: true,
		},
		GlobalExit: netcheck.GeoPoint{
			IP: "103.152.220.44", Lat: 35.68, Lon: 139.69,
			Country: "Japan", CountryCode: "JP", City: "Tokyo",
			ASN: "AS20473", Org: "Vultr Tokyo Edge", ISP: "Choopa LLC",
			RouteTag: "Vultr", NetworkType: "datacenter", Source: "cache", Resolved: true,
		},
		GlobalColo:        "NRT",
		IPv4Ready:         true,
		IPv6Ready:         true,
		IPv6Address:       "240e:3b4:2a11::108",
		HTTP2Supported:    true,
		TLSVersion:        "TLS 1.3",
		TUNDetected:       true,
		TUNName:           "Mihomo",
		FakeIPDetected:    true,
		DNSLeakStatus:     "unverified",
		YouTubeRegionCode: "JP",
		YouTubePremiumOK:  &ytOK,
		CNSendStatus:      netcheck.CNSendClean,
		CNSendReasonCode:  "channel_google_clean",
		GlobalGeoSources: []netcheck.GeoSourceVerdict{
			{Source: "youtube", Label: "YouTube", CountryCode: "JP", LiveProbe: true, Available: &ytOK},
			{Source: "cloudflare", Label: "Cloudflare", CountryCode: "JP", LiveProbe: true},
			{Source: "ipwhois", Label: "IPWhois", CountryCode: "JP"},
			{Source: "ipinfo", Label: "IPinfo", CountryCode: "JP"},
			{Source: "rdap", Label: "RIR · APNIC", CountryCode: "JP", RIR: "APNIC"},
		},
		AIServices: []netcheck.AIServiceAccess{
			{ID: "openai", Name: "OpenAI", Status: "reachable", RegionStatus: "unverified", LatencyMs: 112, StatusCode: 401},
			{ID: "anthropic", Name: "Claude", Status: "reachable", RegionStatus: "unverified", LatencyMs: 134, StatusCode: 404},
			{ID: "gemini", Name: "Gemini", Status: "reachable", RegionStatus: "unverified", LatencyMs: 96, StatusCode: 404},
			{ID: "xai", Name: "xAI Grok", Status: "reachable", RegionStatus: "unverified", LatencyMs: 148, StatusCode: 401},
			{ID: "copilot", Name: "Copilot", Status: "reachable", RegionStatus: "unverified", LatencyMs: 84, StatusCode: 200},
		},
		CheckedAt: time.Now(),
		ElapsedMs: 420,
	}
	ms.sceneDataRev.Bump()
}

func (m *Module) seedDemoRouteTraceFor(target string, continuous bool) {
	ms := m.ensureRouteMapUI()
	now := time.Now()
	origin := ms.ExitAudit.DomesticExit
	if !origin.HasCoords() {
		origin = netcheck.GeoPoint{Lat: 31.23, Lon: 121.47, City: "Shanghai", Country: "China", CountryCode: "CN", Resolved: true}
	}
	proxyExit := ms.ExitAudit.GlobalExit
	hops := []netcheck.RouteHop{
		{
			TTL: 1, IP: "192.168.1.1", Hostname: "router.lan",
			Geo:      netcheck.GeoPoint{IP: "192.168.1.1", Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", Org: "LAN Gateway", RouteTag: "LAN", NetworkType: "local", Resolved: true},
			RouteTag: "LAN", Sent: 5, Received: 5, LastMs: 1.1, AvgMs: 1.2, BestMs: 0.9, WorstMs: 1.6, StDevMs: 0.2,
			RecentMs: []float64{1.2, 1.0, 1.4, 1.1, 1.1}, IsLocalHop: true, Proto: "icmp",
		},
		{
			TTL: 2, IP: "59.43.188.65", Hostname: "cn2-sh-pop.chinatelecom.cn",
			Geo:      netcheck.GeoPoint{IP: "59.43.188.65", Lat: 31.23, Lon: 121.47, City: "Shanghai", CountryCode: "CN", ASN: "AS4809", Org: "China Telecom CN2", RouteTag: "CN2 GIA", NetworkType: "backbone", Resolved: true},
			RouteTag: "CN2 GIA", Sent: 5, Received: 5, LastMs: 9.4, AvgMs: 9.8, BestMs: 8.9, WorstMs: 11.2, StDevMs: 0.8,
			RecentMs: []float64{9.5, 9.1, 11.2, 9.8, 9.4}, Proto: "icmp",
		},
		{
			TTL: 3, IP: "59.43.246.122", Hostname: "cn2-hk-ix.chinatelecom.cn",
			Geo:      netcheck.GeoPoint{IP: "59.43.246.122", Lat: 22.32, Lon: 114.17, City: "Hong Kong", CountryCode: "HK", ASN: "AS4809", Org: "China Telecom Global HK", RouteTag: "CN2 GIA", NetworkType: "backbone", Resolved: true},
			RouteTag: "CN2 GIA", Sent: 5, Received: 5, LastMs: 28.6, AvgMs: 29.1, BestMs: 27.9, WorstMs: 31.0, StDevMs: 1.1,
			RecentMs: []float64{28.2, 29.5, 31.0, 28.1, 28.6}, Proto: "icmp",
		},
		{
			TTL: 4, IP: "103.152.220.44", Hostname: "edge-nrt.proxy.local",
			Geo:      proxyExit,
			RouteTag: "NTT", Sent: 5, Received: 5, LastMs: 49.2, AvgMs: 50.4, BestMs: 48.5, WorstMs: 54.0, StDevMs: 1.9,
			RecentMs: []float64{49.8, 51.0, 48.5, 53.5, 49.2}, IsProxyHop: true, Proto: "icmp",
		},
		{
			TTL: 5, IP: "129.250.3.82", Hostname: "ae-2.r24.snjsca04.us.bb.gin.ntt.net",
			Geo:      netcheck.GeoPoint{IP: "129.250.3.82", Lat: 37.33, Lon: -121.89, City: "San Jose", CountryCode: "US", ASN: "AS2914", Org: "NTT America", RouteTag: "NTT", NetworkType: "backbone", Resolved: true},
			RouteTag: "NTT", Sent: 5, Received: 4, LossPct: 20, LastMs: 121.5, AvgMs: 123.0, BestMs: 119.2, WorstMs: 128.4, StDevMs: 3.4,
			RecentMs: []float64{120.1, -1, 128.4, 122.0, 121.5}, Proto: "icmp",
		},
		{
			TTL: 6, IP: "104.18.7.192", Hostname: target,
			Geo:      netcheck.GeoPoint{IP: "104.18.7.192", Lat: 37.77, Lon: -122.42, City: "San Francisco", CountryCode: "US", ASN: "AS13335", Org: "Cloudflare / OpenAI Edge", RouteTag: "Cloudflare", NetworkType: "cdn", Resolved: true},
			RouteTag: "Cloudflare", Sent: 5, Received: 5, LastMs: 129.4, AvgMs: 131.2, BestMs: 127.8, WorstMs: 136.5, StDevMs: 2.8,
			RecentMs: []float64{130.0, 128.5, 136.5, 131.6, 129.4}, IsTarget: true, Proto: "icmp",
		},
	}

	ms.TraceRunning = false
	ms.TraceSession = netcheck.RouteTraceSession{
		TargetInput:     target,
		TargetHost:      target,
		TargetIP:        "104.18.7.192",
		TargetPort:      443,
		Mode:            m.netMode,
		EffectiveProxy:  "http://127.0.0.1:7890",
		Continuous:      continuous,
		Running:         false,
		Rounds:          5,
		MaxHops:         22,
		Origin:          origin,
		ProxyNode:       &proxyExit,
		Hops:            hops,
		Reached:         true,
		PrimaryRoute:    "CN2 GIA",
		TotalDistanceKm: 11860,
		StartedAt:       now.Add(-4 * time.Second),
		UpdatedAt:       now,
	}
	ms.sceneDataRev.Bump()
}

func (m *Module) seedDemoLiveConnections(ms *routeMapState) {
	conns := []sysnet.ActiveConnection{
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54120, RemoteAddr: "104.18.7.192", RemotePort: 443, State: "ESTABLISHED", PID: 12480, ProcessName: "codex.exe", Category: "codex"},
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54128, RemoteAddr: "160.79.104.10", RemotePort: 443, State: "ESTABLISHED", PID: 18912, ProcessName: "claude.exe", Category: "claude"},
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54135, RemoteAddr: "140.82.114.4", RemotePort: 443, State: "ESTABLISHED", PID: 9840, ProcessName: "cursor.exe", Category: "ai_agent"},
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54144, RemoteAddr: "103.152.220.44", RemotePort: 7890, State: "ESTABLISHED", PID: 4102, ProcessName: "mihomo.exe", Category: "proxy"},
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54155, RemoteAddr: "142.250.196.106", RemotePort: 443, State: "ESTABLISHED", PID: 16210, ProcessName: "node.exe", Category: "node"},
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54162, RemoteAddr: "52.94.236.248", RemotePort: 443, State: "ESTABLISHED", PID: 20440, ProcessName: "msedge.exe", Category: "browser"},
		{Protocol: "tcp", LocalAddr: "192.168.1.108", LocalPort: 54171, RemoteAddr: "13.226.40.12", RemotePort: 443, State: "ESTABLISHED", PID: 20440, ProcessName: "msedge.exe", Category: "browser"},
	}
	ms.LiveConns = conns
	ms.LiveGroups = sysnet.GroupActiveConnectionsByProcess(conns)
	ms.LiveGeoMap = map[string]netcheck.GeoPoint{
		"104.18.7.192":    {IP: "104.18.7.192", Lat: 37.77, Lon: -122.42, City: "San Francisco", Country: "United States", CountryCode: "US", ASN: "AS13335", Org: "Cloudflare / OpenAI", RouteTag: "Cloudflare", Resolved: true},
		"160.79.104.10":   {IP: "160.79.104.10", Lat: 39.04, Lon: -77.49, City: "Ashburn", Country: "United States", CountryCode: "US", ASN: "AS399358", Org: "Anthropic PBC", RouteTag: "AWS", Resolved: true},
		"140.82.114.4":    {IP: "140.82.114.4", Lat: 47.61, Lon: -122.33, City: "Seattle", Country: "United States", CountryCode: "US", ASN: "AS36459", Org: "GitHub, Inc.", RouteTag: "GitHub", Resolved: true},
		"103.152.220.44":  {IP: "103.152.220.44", Lat: 35.68, Lon: 139.69, City: "Tokyo", Country: "Japan", CountryCode: "JP", ASN: "AS20473", Org: "Vultr Tokyo", RouteTag: "Vultr", Resolved: true},
		"142.250.196.106": {IP: "142.250.196.106", Lat: 1.35, Lon: 103.82, City: "Singapore", Country: "Singapore", CountryCode: "SG", ASN: "AS15169", Org: "Google Asia", RouteTag: "Google", Resolved: true},
		"52.94.236.248":   {IP: "52.94.236.248", Lat: 50.11, Lon: 8.68, City: "Frankfurt", Country: "Germany", CountryCode: "DE", ASN: "AS16509", Org: "Amazon AWS EU", RouteTag: "AWS", Resolved: true},
		"13.226.40.12":    {IP: "13.226.40.12", Lat: 51.51, Lon: -0.13, City: "London", Country: "United Kingdom", CountryCode: "GB", ASN: "AS16509", Org: "Amazon CloudFront", RouteTag: "AWS", Resolved: true},
	}
	ms.LiveLoaded = true
	ms.LiveScanning = false
	ms.LiveLastAt = time.Now()
	ms.LiveErr = ""
	ms.sceneDataRev.Bump()
}
