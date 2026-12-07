package ui

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/modules/network"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type geoMapNode struct {
	ID          string
	Label       string
	SubLabel    string
	IP          string
	Location    string
	ASN         string
	RouteTag    string
	LatencyMs   float64
	LossPct     float64
	ConnCount   int
	Coord       netcheck.MapCoord
	Kind        string // origin | proxy | hop | target | endpoint
	Status      string // ok | warn | fail | proxy
	HopNum      int
	Priority    int
	TraceTarget string // 点击详情可联动一键追踪的域名/IP
}

type geoMapArc struct {
	ID          string
	FromID      string
	ToID        string
	From        netcheck.MapCoord
	To          netcheck.MapCoord
	Status      string // ok | warn | fail | proxy | timeout
	LatencyMs   float64
	Weight      float32
	Dashed      bool
	PulseCount  int
	PhaseOffset float64
}

type geoMapScene struct {
	Nodes       []geoMapNode
	Arcs        []geoMapArc
	FocusCoords []netcheck.MapCoord
}

func (m *Module) computeGeoMapSceneKey(ms *routeMapState) geoMapSceneCacheKey {
	sess := ms.TraceSession
	firstIP, lastIP := "", ""
	if n := len(sess.Hops); n > 0 {
		firstIP = sess.Hops[0].IP
		lastIP = sess.Hops[n-1].IP
	}
	dom := ms.ExitAudit.DomesticExit
	glb := ms.ExitAudit.GlobalExit
	return geoMapSceneCacheKey{
		mode:           ms.Mode,
		locale:         m.effectiveLocale(),
		netMode:        m.netMode,
		dark:           ms.lastThemeDark,
		selectedNodeID: ms.SelectedNodeID,
		domLat:         dom.Lat,
		domLon:         dom.Lon,
		domIP:          dom.IP,
		domResolved:    dom.Resolved,
		glbLat:         glb.Lat,
		glbLon:         glb.Lon,
		glbIP:          glb.IP,
		glbResolved:    glb.Resolved,
		traceTarget:    sess.TargetHost,
		traceUpdatedNs: sess.UpdatedAt.UnixNano(),
		traceRounds:    sess.Rounds,
		traceHopsLen:   len(sess.Hops),
		traceReached:   sess.Reached,
		traceFirstIP:   firstIP,
		traceLastIP:    lastIP,
		topoCatFilter:  ms.TopoCatFilter,
		netRepRev:      m.netReportRev.Value(),
		netRepLen:      len(m.netReport.Results),
		netRepFinNs:    m.netReport.FinishedAt.UnixNano(),
		netRepReach:    m.netReport.Summary.Reachable,
		netRepFail:     m.netReport.Summary.Failed,
		topoGeoLen:     len(ms.TopoGeoMap),
		liveProcFilter: ms.LiveProcFilter,
		liveLastNs:     ms.LiveLastAt.UnixNano(),
		liveConnsLen:   len(ms.LiveConns),
		liveGeoLen:     len(ms.LiveGeoMap),
		sceneDataRev:   ms.sceneDataRev.Value(),
	}
}

// buildGeoMapScene 根据当前地图模式（路由追踪 / 连通性全景 / 本机实时连接）构建或复用缓存的统一渲染场景
func (m *Module) buildGeoMapScene() geoMapScene {
	ms := m.ensureRouteMapUI()
	key := m.computeGeoMapSceneKey(ms)
	if ms.sceneCacheValid && ms.sceneCacheKey == key {
		return ms.cachedScene
	}
	var scene geoMapScene
	switch ms.Mode {
	case mapModeTopology:
		scene = m.buildTopologyMapScene(ms)
	case mapModeConnections:
		scene = m.buildConnectionsMapScene(ms)
	default:
		scene = m.buildTraceMapScene(ms)
	}
	ms.sceneCacheKey = key
	ms.cachedScene = scene
	ms.sceneCacheValid = true
	ms.sceneCacheGen++
	ms.sceneBuilds++
	ms.lastSceneArcCount = len(scene.Arcs)
	return scene
}

func (m *Module) buildTraceMapScene(ms *routeMapState) geoMapScene {
	scene := geoMapScene{}
	sess := ms.TraceSession
	origin := sess.Origin
	if !origin.HasCoords() {
		origin = m.effectiveOriginGeo()
	}

	originCoord := netcheck.MapCoord{Lon: origin.Lon, Lat: origin.Lat}
	originNode := geoMapNode{
		ID:       "origin",
		Label:    i18n.T("t_netmap_node_local"),
		SubLabel: firstNonEmpty(origin.ShortLocation(), "Local"),
		IP:       origin.IP,
		Location: origin.ShortLocation(),
		ASN:      origin.ASN,
		RouteTag: origin.RouteTag,
		Coord:    originCoord,
		Kind:     "origin",
		Status:   "ok",
		Priority: 100,
	}
	scene.Nodes = append(scene.Nodes, originNode)
	scene.FocusCoords = append(scene.FocusCoords, originCoord)

	prevID := originNode.ID
	prevCoord := originCoord
	hadTimeoutGap := false

	for idx, hop := range sess.Hops {
		if !hop.Geo.HasCoords() || (!hop.Synthetic && hop.IP == "") {
			hadTimeoutGap = true
			continue
		}
		coord := netcheck.MapCoord{Lon: hop.Geo.Lon, Lat: hop.Geo.Lat}
		// 对与起点同城或完全重合的相邻跳做轻微径向展开，避免多跳图标完全重叠
		if netcheck.HaversineDistanceKm(prevCoord, coord) < 35 && !hop.IsLocalHop {
			ang := float64(idx+1) * 1.15
			coord.Lon += math.Cos(ang) * 0.9
			coord.Lat += math.Sin(ang) * 0.6
		}
		if hop.IsLocalHop && idx == 0 {
			// 本地第一跳合入起点附近不产生冗余长飞线
			continue
		}

		status := latencyStatus(hop.AvgMs, hop.LossPct)
		if hop.Synthetic {
			status = "proxy"
		}
		kind := "hop"
		prio := 40
		if hop.IsProxyHop {
			kind = "proxy"
			status = "proxy"
			prio = 85
		}
		if hop.IsTarget {
			kind = "target"
			prio = 95
		}
		if hop.RouteTag == "CN2 GIA" || hop.RouteTag == "CU 9929" || hop.RouteTag == "CMI" {
			prio = max(prio, 75)
		}

		label := firstNonEmpty(hop.Geo.City, hop.RouteTag, fmt.Sprintf("#%d", hop.TTL))
		if hop.IsTarget && sess.TargetHost != "" {
			label = sess.TargetHost
		}
		nodeID := fmt.Sprintf("hop-%d", hop.TTL)
		traceTgt := hop.IP
		if hop.Synthetic && traceTgt == "" {
			traceTgt = ""
		}
		scene.Nodes = append(scene.Nodes, geoMapNode{
			ID:          nodeID,
			Label:       label,
			SubLabel:    firstNonEmpty(hop.RouteTag, hop.Geo.Org),
			IP:          hop.IP,
			Location:    hop.Geo.ShortLocation(),
			ASN:         hop.Geo.ASN,
			RouteTag:    hop.RouteTag,
			LatencyMs:   hop.AvgMs,
			LossPct:     hop.LossPct,
			Coord:       coord,
			Kind:        kind,
			Status:      status,
			HopNum:      hop.TTL,
			Priority:    prio,
			TraceTarget: traceTgt,
		})
		scene.FocusCoords = append(scene.FocusCoords, coord)

		arcStatus := status
		if hadTimeoutGap && arcStatus == "ok" {
			arcStatus = "warn"
		}
		pulses := 2
		if hop.IsTarget || hop.IsProxyHop {
			pulses = 3
		}
		scene.Arcs = append(scene.Arcs, geoMapArc{
			ID:          fmt.Sprintf("arc-%s-%s", prevID, nodeID),
			FromID:      prevID,
			ToID:        nodeID,
			From:        prevCoord,
			To:          coord,
			Status:      arcStatus,
			LatencyMs:   hop.AvgMs,
			Weight:      2.0,
			Dashed:      hadTimeoutGap || hop.LossPct >= 50,
			PulseCount:  pulses,
			PhaseOffset: float64(idx) * 0.23,
		})

		prevID = nodeID
		prevCoord = coord
		hadTimeoutGap = false
	}
	return scene
}

func (m *Module) buildTopologyMapScene(ms *routeMapState) geoMapScene {
	scene := geoMapScene{}
	origin := m.effectiveOriginGeo()
	originCoord := netcheck.MapCoord{Lon: origin.Lon, Lat: origin.Lat}
	scene.Nodes = append(scene.Nodes, geoMapNode{
		ID:       "origin",
		Label:    i18n.T("t_netmap_node_local"),
		SubLabel: firstNonEmpty(origin.ShortLocation(), "Local"),
		IP:       origin.IP,
		Location: origin.ShortLocation(),
		ASN:      origin.ASN,
		RouteTag: origin.RouteTag,
		Coord:    originCoord,
		Kind:     "origin",
		Status:   "ok",
		Priority: 100,
	})
	scene.FocusCoords = append(scene.FocusCoords, originCoord)

	proxyExit := m.effectiveProxyExitGeo()
	hasProxyNode := false
	var proxyCoord netcheck.MapCoord
	if proxyExit != nil && proxyExit.HasCoords() {
		hasProxyNode = true
		proxyCoord = netcheck.MapCoord{Lon: proxyExit.Lon, Lat: proxyExit.Lat}
		scene.Nodes = append(scene.Nodes, geoMapNode{
			ID:       "proxy-exit",
			Label:    i18n.T("t_netmap_node_proxy_exit"),
			SubLabel: firstNonEmpty(proxyExit.ShortLocation(), proxyExit.RouteTag),
			IP:       proxyExit.IP,
			Location: proxyExit.ShortLocation(),
			ASN:      proxyExit.ASN,
			RouteTag: firstNonEmpty(proxyExit.RouteTag, "Proxy"),
			Coord:    proxyCoord,
			Kind:     "proxy",
			Status:   "proxy",
			Priority: 92,
		})
		scene.FocusCoords = append(scene.FocusCoords, proxyCoord)
		scene.Arcs = append(scene.Arcs, geoMapArc{
			ID:          "arc-origin-proxy",
			FromID:      "origin",
			ToID:        "proxy-exit",
			From:        originCoord,
			To:          proxyCoord,
			Status:      "proxy",
			LatencyMs:   35,
			Weight:      2.4,
			PulseCount:  3,
			PhaseOffset: 0.1,
		})
	}

	coordUsage := map[string]int{}
	for idx, item := range m.netReport.Results {
		if item.Status == netcheck.StatusPending || item.Status == netcheck.StatusRunning {
			continue
		}
		if ms.TopoCatFilter != "all" && string(item.Target.Category) != ms.TopoCatFilter {
			continue
		}

		// 仅对直连公网目标使用 ResolvedIP 定位（HTTP/SOCKS5 代理模式下 ResolvedIP 可能是 127.0.0.1 或代理节点 IP，严禁错位到代理所在城市）
		var pt netcheck.GeoPoint
		usableIP := isUsableTargetIP(item)
		if usableIP {
			if cached, ok := ms.TopoGeoMap[item.ResolvedIP]; ok && cached.HasCoords() {
				pt = cached
			}
		}
		if !pt.HasCoords() {
			if item.Target.Category == netcheck.CatCustom && usableIP && ms.GeoResolver != nil {
				if off := ms.GeoResolver.LookupMemoryOnly(item.ResolvedIP, origin); off.HasCoords() && off.NetworkType != "local" && off.NetworkType != "proxy" {
					pt = off
				}
			}
			if !pt.HasCoords() {
				pt = netcheck.BuiltinTargetFallbackGeo(item.Target)
			}
		}

		// 同城多节点做螺旋微抖动展开，确保每个节点清晰可见且独立可点击
		key := fmt.Sprintf("%.1f,%.1f", pt.Lon, pt.Lat)
		dup := coordUsage[key]
		coordUsage[key] = dup + 1
		coord := netcheck.MapCoord{Lon: pt.Lon, Lat: pt.Lat}
		if dup > 0 {
			angle := float64(dup) * 2.39996 // 黄金角分布
			radius := 1.15 * math.Sqrt(float64(dup))
			if radius > 5.5 {
				radius = 5.5
			}
			coord.Lon = clampLon(coord.Lon + math.Cos(angle)*radius*1.3)
			coord.Lat = clampLat(coord.Lat + math.Sin(angle)*radius)
		}

		status := "ok"
		if !item.Reachable {
			status = "fail"
		} else if item.Status == netcheck.StatusWarn || item.TotalMs > 300 {
			status = "warn"
		}

		prio := 30
		switch item.Target.Category {
		case netcheck.CatAIAPI:
			prio = 80
		case netcheck.CatGlobal:
			prio = 70
		case netcheck.CatDomestic:
			prio = 65
		case netcheck.CatRegistry:
			prio = 55
		}
		if status == "fail" {
			prio += 10
		}

		nodeID := "topo-" + item.Target.ID
		name := networkTargetName(item.Target)
		nodeIP := ""
		if usableIP {
			nodeIP = item.ResolvedIP
		}
		scene.Nodes = append(scene.Nodes, geoMapNode{
			ID:          nodeID,
			Label:       name,
			SubLabel:    firstNonEmpty(pt.ShortLocation(), networkCategoryLabel(item.Target.Category)),
			IP:          nodeIP,
			Location:    pt.ShortLocation(),
			ASN:         pt.ASN,
			RouteTag:    pt.RouteTag,
			LatencyMs:   float64(item.TotalMs),
			Coord:       coord,
			Kind:        "target",
			Status:      status,
			Priority:    prio,
			TraceTarget: extractTraceTarget(item.Target.URL),
		})
		scene.FocusCoords = append(scene.FocusCoords, coord)

		// 忠实遵循实际观测到的 ViaProxy：只要请求经代理发出（含国内目标全局代理场景），飞线即从 Proxy Exit 发射
		fromID, fromCoord := "origin", originCoord
		if hasProxyNode && strings.TrimSpace(item.ViaProxy) != "" {
			fromID, fromCoord = "proxy-exit", proxyCoord
		}
		pulses := 1
		if item.Target.Category == netcheck.CatAIAPI || status == "fail" {
			pulses = 2
		}
		scene.Arcs = append(scene.Arcs, geoMapArc{
			ID:          "tarc-" + item.Target.ID,
			FromID:      fromID,
			ToID:        nodeID,
			From:        fromCoord,
			To:          coord,
			Status:      status,
			LatencyMs:   float64(item.TotalMs),
			Weight:      1.55,
			Dashed:      status == "fail",
			PulseCount:  pulses,
			PhaseOffset: math.Mod(float64(idx)*0.17, 1.0),
		})
	}
	return scene
}

func (m *Module) buildConnectionsMapScene(ms *routeMapState) geoMapScene {
	scene := geoMapScene{}
	origin := m.effectiveOriginGeo()
	originCoord := netcheck.MapCoord{Lon: origin.Lon, Lat: origin.Lat}
	scene.Nodes = append(scene.Nodes, geoMapNode{
		ID:       "origin",
		Label:    i18n.T("t_netmap_node_local"),
		SubLabel: firstNonEmpty(origin.ShortLocation(), "Local"),
		IP:       origin.IP,
		Location: origin.ShortLocation(),
		Coord:    originCoord,
		Kind:     "origin",
		Status:   "ok",
		Priority: 100,
	})
	scene.FocusCoords = append(scene.FocusCoords, originCoord)

	type aggEndpoint struct {
		ip       string
		count    int
		procs    []string
		procSet  map[string]bool
		hasProxy bool
		hasAgent bool
		topPort  int
	}
	byIP := map[string]*aggEndpoint{}
	order := make([]string, 0, len(ms.LiveConns))

	for _, conn := range ms.LiveConns {
		if conn.IsPrivate {
			continue
		}
		if !matchesLiveConnFilter(conn, ms.LiveProcFilter) {
			continue
		}
		ep := byIP[conn.RemoteAddr]
		if ep == nil {
			ep = &aggEndpoint{
				ip:      conn.RemoteAddr,
				procSet: map[string]bool{},
				topPort: conn.RemotePort,
			}
			byIP[conn.RemoteAddr] = ep
			order = append(order, conn.RemoteAddr)
		}
		ep.count++
		pName := firstNonEmpty(conn.ProcessName, "unknown")
		if !ep.procSet[pName] {
			ep.procSet[pName] = true
			ep.procs = append(ep.procs, pName)
		}
		if conn.Category == "proxy" {
			ep.hasProxy = true
		}
		if conn.Category == "claude" || conn.Category == "codex" || conn.Category == "ai_agent" {
			ep.hasAgent = true
		}
	}

	coordUsage := map[string]int{}
	for idx, ip := range order {
		ep := byIP[ip]
		var pt netcheck.GeoPoint
		if cached, ok := ms.LiveGeoMap[ip]; ok && cached.HasCoords() {
			pt = cached
		} else if ms.GeoResolver != nil {
			// UI 渲染热路径严禁同步读持久化存储：只读纯内存与静态前缀表，未命中由后台协程异步补齐
			pt = ms.GeoResolver.LookupMemoryOnly(ip, origin)
		}
		if !pt.HasCoords() {
			continue
		}

		key := fmt.Sprintf("%.1f,%.1f", pt.Lon, pt.Lat)
		dup := coordUsage[key]
		coordUsage[key] = dup + 1
		coord := netcheck.MapCoord{Lon: pt.Lon, Lat: pt.Lat}
		if dup > 0 {
			angle := float64(dup) * 2.39996
			radius := 1.0 * math.Sqrt(float64(dup))
			if radius > 4.5 {
				radius = 4.5
			}
			coord.Lon = clampLon(coord.Lon + math.Cos(angle)*radius*1.3)
			coord.Lat = clampLat(coord.Lat + math.Sin(angle)*radius)
		}

		status := "ok"
		if ep.hasProxy {
			status = "proxy"
		}
		prio := 52 + min(ep.count*5, 25)
		if ep.hasAgent || ep.hasProxy {
			prio += 20
		}
		lbl := firstNonEmpty(ep.procs[0], pt.City, ip)
		if len(ep.procs) > 1 {
			lbl = fmt.Sprintf("%s +%d", ep.procs[0], len(ep.procs)-1)
		}
		nodeID := "conn-" + ip
		scene.Nodes = append(scene.Nodes, geoMapNode{
			ID:          nodeID,
			Label:       lbl,
			SubLabel:    firstNonEmpty(pt.Org, pt.ShortLocation()),
			IP:          ip,
			Location:    pt.ShortLocation(),
			ASN:         pt.ASN,
			RouteTag:    pt.RouteTag,
			ConnCount:   ep.count,
			Coord:       coord,
			Kind:        "endpoint",
			Status:      status,
			Priority:    prio,
			TraceTarget: ip,
		})
		scene.FocusCoords = append(scene.FocusCoords, coord)

		weight := float32(1.5 + math.Min(float64(ep.count)*0.25, 1.4))
		pulses := 1
		if ep.count >= 2 || ep.hasAgent || ep.hasProxy {
			pulses = 2
		}
		scene.Arcs = append(scene.Arcs, geoMapArc{
			ID:          "carc-" + ip,
			FromID:      "origin",
			ToID:        nodeID,
			From:        originCoord,
			To:          coord,
			Status:      status,
			LatencyMs:   60,
			Weight:      weight,
			PulseCount:  pulses,
			PhaseOffset: math.Mod(float64(idx)*0.19, 1.0),
		})
	}
	return scene
}

func matchesLiveConnFilter(conn sysnet.ActiveConnection, filter string) bool {
	switch strings.ToLower(strings.TrimSpace(filter)) {
	case "", "all":
		return true
	case "ai_agent":
		return conn.Category == "ai_agent" || conn.Category == "claude" || conn.Category == "codex"
	case "proxy", "node", "browser", "go", "python", "docker", "system":
		return conn.Category == filter
	default:
		return strings.EqualFold(conn.ProcessName, filter)
	}
}

func latencyStatus(avgMs, lossPct float64) string {
	if lossPct >= 30 {
		return "fail"
	}
	if lossPct > 0 || avgMs > 180 {
		return "warn"
	}
	return "ok"
}

func clampLon(v float64) float64 {
	if v < -178 {
		return -178
	}
	if v > 178 {
		return 178
	}
	return v
}

func clampLat(v float64) float64 {
	if v < -56 {
		return -56
	}
	if v > 78 {
		return 78
	}
	return v
}

// projectMapCoord 将地理经纬度 (Lon, Lat) 映射到当前视口像素坐标
func projectMapCoord(coord netcheck.MapCoord, r ui.Rect, zoom, panX, panY float32) (float32, float32) {
	u := float32((coord.Lon + 180.0) / 360.0)
	v := float32((82.0 - coord.Lat) / 140.0)
	baseW := r.W * 0.98
	baseH := baseW / 2.22
	if baseH > r.H*0.95 {
		baseH = r.H * 0.95
		baseW = baseH * 2.22
	}
	w := baseW * zoom
	h := baseH * zoom
	cx := r.X + r.W*0.5 + panX
	cy := r.Y + r.H*0.5 + panY
	return cx + (u-0.5)*w, cy + (v-0.5)*h
}

func clampMapCamera(ms *routeMapState) {
	if ms.Zoom < 0.85 {
		ms.Zoom = 0.85
	}
	if ms.Zoom > 5.5 {
		ms.Zoom = 5.5
	}
	if !ms.HasRect || ms.LastRect.W <= 0 || ms.LastRect.H <= 0 {
		return
	}
	maxPanX := ms.LastRect.W * ms.Zoom * 0.52
	maxPanY := ms.LastRect.H * ms.Zoom * 0.48
	if ms.PanX < -maxPanX {
		ms.PanX = -maxPanX
	} else if ms.PanX > maxPanX {
		ms.PanX = maxPanX
	}
	if ms.PanY < -maxPanY {
		ms.PanY = -maxPanY
	} else if ms.PanY > maxPanY {
		ms.PanY = maxPanY
	}
}

func (m *Module) zoomMapAt(ms *routeMapState, cursorX, cursorY, newZoom float32) {
	oldZoom := ms.Zoom
	if oldZoom <= 0 {
		oldZoom = 1
	}
	if newZoom < 0.85 {
		newZoom = 0.85
	}
	if newZoom > 5.5 {
		newZoom = 5.5
	}
	if ms.HasRect && ms.LastRect.W > 0 && ms.LastRect.H > 0 {
		cx := ms.LastRect.X + ms.LastRect.W*0.5
		cy := ms.LastRect.Y + ms.LastRect.H*0.5
		relX := cursorX - cx - ms.PanX
		relY := cursorY - cy - ms.PanY
		ratio := newZoom / oldZoom
		ms.PanX = cursorX - cx - relX*ratio
		ms.PanY = cursorY - cy - relY*ratio
	}
	ms.Zoom = newZoom
	clampMapCamera(ms)
}

func (m *Module) resetMapCamera(ms *routeMapState) {
	ms.Zoom = 1.05
	ms.PanX = 0
	ms.PanY = 0
}

func (m *Module) focusMapOnScene(ms *routeMapState, scene geoMapScene) {
	if len(scene.FocusCoords) <= 1 || !ms.HasRect || ms.LastRect.W <= 40 || ms.LastRect.H <= 40 {
		m.resetMapCamera(ms)
		return
	}
	minLon, maxLon := scene.FocusCoords[0].Lon, scene.FocusCoords[0].Lon
	minLat, maxLat := scene.FocusCoords[0].Lat, scene.FocusCoords[0].Lat
	for _, pt := range scene.FocusCoords[1:] {
		if pt.Lon < minLon {
			minLon = pt.Lon
		}
		if pt.Lon > maxLon {
			maxLon = pt.Lon
		}
		if pt.Lat < minLat {
			minLat = pt.Lat
		}
		if pt.Lat > maxLat {
			maxLat = pt.Lat
		}
	}
	lonSpan := maxLon - minLon
	latSpan := maxLat - minLat
	// 跨太平洋或覆盖全球超过 200° 经度时回到舒展全局视角
	if lonSpan > 200 {
		m.resetMapCamera(ms)
		return
	}
	lonSpan = math.Max(lonSpan*1.38, 28)
	latSpan = math.Max(latSpan*1.45, 18)
	zLon := float32(360.0 / lonSpan)
	zLat := float32(140.0 / latSpan)
	targetZoom := min(zLon, zLat)
	if targetZoom < 1.05 {
		targetZoom = 1.05
	}
	if targetZoom > 3.6 {
		targetZoom = 3.6
	}
	midLon := (minLon + maxLon) * 0.5
	midLat := (minLat + maxLat) * 0.5

	ms.Zoom = targetZoom
	ms.PanX = 0
	ms.PanY = 0
	px, py := projectMapCoord(netcheck.MapCoord{Lon: midLon, Lat: midLat}, ms.LastRect, ms.Zoom, 0, 0)
	ms.PanX = (ms.LastRect.X + ms.LastRect.W*0.5) - px
	ms.PanY = (ms.LastRect.Y + ms.LastRect.H*0.5) - py
	clampMapCamera(ms)
}

func makeCameraCacheKey(r ui.Rect, zoom, panX, panY float32) vectorMapCacheKey {
	return vectorMapCacheKey{
		x:          int(math.Round(float64(r.X))),
		y:          int(math.Round(float64(r.Y))),
		w:          int(math.Round(float64(r.W))),
		h:          int(math.Round(float64(r.H))),
		zoomBucket: int(math.Round(float64(zoom * 100))),
		panXBucket: int(math.Round(float64(panX))),
		panYBucket: int(math.Round(float64(panY))),
	}
}

func (m *Module) ensureVectorBasemapPaths(ms *routeMapState, r ui.Rect, zoom, panX, panY float32) ([]*ui.Path, []cachedRegionAnchor) {
	key := makeCameraCacheKey(r, zoom, panX, panY)
	if ms.vecCacheValid && ms.vecCacheKey == key && len(ms.vecLandPaths) == len(netcheck.WorldLandPolygons) {
		return ms.vecLandPaths, ms.vecRegionAnchors
	}

	paths := make([]*ui.Path, 0, len(netcheck.WorldLandPolygons))
	for _, poly := range netcheck.WorldLandPolygons {
		if len(poly.Points) < 3 {
			continue
		}
		path := &ui.Path{}
		for i, coord := range poly.Points {
			x, y := projectMapCoord(coord, r, zoom, panX, panY)
			if i == 0 {
				path.MoveTo(x, y)
			} else {
				path.LineTo(x, y)
			}
		}
		path.Close()
		paths = append(paths, path)
	}
	var anchors []cachedRegionAnchor
	if zoom <= 1.8 {
		anchors = make([]cachedRegionAnchor, 0, len(netcheck.WorldRegionAnchors))
		for _, anc := range netcheck.WorldRegionAnchors {
			x, y := projectMapCoord(netcheck.MapCoord{Lon: anc.Lon, Lat: anc.Lat}, r, zoom, panX, panY)
			if x < r.X+16 || x > r.X+r.W-60 || y < r.Y+16 || y > r.Y+r.H-16 {
				continue
			}
			tw := float32(len(anc.Label)) * 4.8
			anchors = append(anchors, cachedRegionAnchor{x: x - tw*0.5, y: y - 4, label: anc.Label})
		}
	}
	ms.vecCacheKey = key
	ms.vecLandPaths = paths
	ms.vecRegionAnchors = anchors
	ms.vecCacheValid = true
	return paths, anchors
}

func (m *Module) ensureGridOverlay(ms *routeMapState, r ui.Rect, zoom, panX, panY float32) cachedGridOverlay {
	key := makeCameraCacheKey(r, zoom, panX, panY)
	if ms.gridCache.valid && ms.gridCache.key == key {
		return ms.gridCache
	}
	gridPath := &ui.Path{}
	hasGrid := false
	for lon := -150.0; lon <= 150.0; lon += 30.0 {
		x0, y0 := projectMapCoord(netcheck.MapCoord{Lon: lon, Lat: 82}, r, zoom, panX, panY)
		_, y1 := projectMapCoord(netcheck.MapCoord{Lon: lon, Lat: -58}, r, zoom, panX, panY)
		if x0 < r.X-2 || x0 > r.X+r.W+2 {
			continue
		}
		gridPath.MoveTo(x0, max(y0, r.Y))
		gridPath.LineTo(x0, min(y1, r.Y+r.H))
		hasGrid = true
	}
	var eqPath *ui.Path
	for lat := -40.0; lat <= 60.0; lat += 20.0 {
		x0, y0 := projectMapCoord(netcheck.MapCoord{Lon: -180, Lat: lat}, r, zoom, panX, panY)
		x1, _ := projectMapCoord(netcheck.MapCoord{Lon: 180, Lat: lat}, r, zoom, panX, panY)
		if y0 < r.Y-2 || y0 > r.Y+r.H+2 {
			continue
		}
		if lat == 0 {
			ep := &ui.Path{}
			ep.MoveTo(max(x0, r.X), y0)
			ep.LineTo(min(x1, r.X+r.W), y0)
			ep.Dash(0, 4, 4)
			eqPath = ep
		} else {
			gridPath.MoveTo(max(x0, r.X), y0)
			gridPath.LineTo(min(x1, r.X+r.W), y0)
			hasGrid = true
		}
	}
	if hasGrid {
		gridPath.Dash(0, 2, 5)
	} else {
		gridPath = nil
	}
	ms.gridCache = cachedGridOverlay{
		valid:       true,
		key:         key,
		gridPath:    gridPath,
		equatorPath: eqPath,
	}
	return ms.gridCache
}

func (m *Module) ensureDotMatrixLayer(ms *routeMapState, r ui.Rect, zoom, panX, panY float32) cachedDotMatrixLayer {
	key := makeCameraCacheKey(r, zoom, panX, panY)
	if ms.dotMatrixCache.valid && ms.dotMatrixCache.key == key {
		return ms.dotMatrixCache
	}
	dots := netcheck.WorldDotMatrix()
	dotR := float32(1.45) * float32(math.Sqrt(float64(zoom)))
	if dotR < 1.2 {
		dotR = 1.2
	}
	if dotR > 3.2 {
		dotR = 3.2
	}
	edgeR := dotR * 1.18
	innerRects := make([]ui.Rect, 0, len(dots))
	edgeRects := make([]ui.Rect, 0, len(dots)/3)
	minX, maxX := r.X-4, r.X+r.W+4
	minY, maxY := r.Y-4, r.Y+r.H+4
	for _, d := range dots {
		x, y := projectMapCoord(netcheck.MapCoord{Lon: d.Lon, Lat: d.Lat}, r, zoom, panX, panY)
		if x < minX || x > maxX || y < minY || y > maxY {
			continue
		}
		if d.Edge {
			edgeRects = append(edgeRects, ui.Rect{X: x - edgeR, Y: y - edgeR, W: edgeR * 2, H: edgeR * 2})
		} else {
			innerRects = append(innerRects, ui.Rect{X: x - dotR, Y: y - dotR, W: dotR * 2, H: dotR * 2})
		}
	}
	ms.dotMatrixCache = cachedDotMatrixLayer{
		valid:      true,
		key:        key,
		innerRects: innerRects,
		edgeRects:  edgeRects,
		dotR:       dotR,
		edgeR:      edgeR,
	}
	return ms.dotMatrixCache
}

func (m *Module) ensureNodeLayer(
	ms *routeMapState,
	r ui.Rect,
	p uikit.Palette,
	scene geoMapScene,
	zoom, panX, panY float32,
	hoveredID, selectedID string,
	privacyMask bool,
) cachedNodeLayer {
	camKey := makeCameraCacheKey(r, zoom, panX, panY)
	key := nodeLayerCacheKey{
		cam:         camKey,
		sceneGen:    ms.sceneCacheGen,
		dark:        p.Dark,
		hoveredID:   hoveredID,
		selectedID:  selectedID,
		privacyMask: privacyMask,
	}
	if ms.nodeLayerCache.valid && ms.nodeLayerCache.key == key {
		return ms.nodeLayerCache
	}

	nodes := make([]cachedProjectedNode, 0, len(scene.Nodes))
	drawnLabels := make([]ui.Rect, 0, len(scene.Nodes))
	activeID := hoveredID
	if activeID == "" {
		activeID = selectedID
	}
	var tooltip cachedNodeTooltip

	for _, nd := range scene.Nodes {
		x, y := projectMapCoord(nd.Coord, r, zoom, panX, panY)
		vis := !(x < r.X-24 || x > r.X+r.W+24 || y < r.Y-24 || y > r.Y+r.H+24)
		isActive := nd.ID == hoveredID || nd.ID == selectedID
		isImportant := nd.Kind == "origin" || nd.Kind == "proxy" || nd.Kind == "target" || isActive
		col := geoStatusColor(p, nd.Status)
		if nd.Kind == "origin" {
			col = style.Hex("#38BDF8")
			if !p.Dark {
				col = style.Hex("#0284C7")
			}
		}
		outerR := float32(6.5)
		coreR := float32(3.8)
		if nd.Kind == "origin" || nd.Kind == "proxy" || nd.Kind == "target" {
			outerR = 8.5
			coreR = 4.8
		}
		if isActive {
			outerR += 2.5
			coreR += 1.0
		}

		cn := cachedProjectedNode{
			node:        nd,
			x:           x,
			y:           y,
			visible:     vis,
			col:         col,
			isActive:    isActive,
			isImportant: isImportant,
			outerR:      outerR,
			coreR:       coreR,
		}
		if vis {
			glow := &ui.Path{}
			glow.Circle(x, y, outerR)
			cn.glowPath = glow

			core := &ui.Path{}
			core.Circle(x, y, coreR)
			cn.corePath = core

			if isImportant || nd.Priority >= 68 {
				dispLabel := maskTextIfIP(nd.Label, privacyMask)
				tagText := uikit.TruncateText(dispLabel, 16)
				if nd.HopNum > 0 && nd.Kind == "hop" {
					tagText = fmt.Sprintf("#%d %s", nd.HopNum, uikit.TruncateText(dispLabel, 13))
				} else if nd.LatencyMs > 0 && (nd.Kind == "target" || isActive) {
					tagText = fmt.Sprintf("%s %.0fms", uikit.TruncateText(dispLabel, 13), nd.LatencyMs)
				}
				tw := estimateCanvasTextWidth(tagText, 9.5) + 12
				th := float32(16)
				lx := x + outerR + 4
				ly := y - th*0.5
				if lx+tw > r.X+r.W-8 {
					lx = x - outerR - 4 - tw
				}
				if ly < r.Y+6 {
					ly = r.Y + 6
				}
				if ly+th > r.Y+r.H-6 {
					ly = r.Y + r.H - 6 - th
				}
				cand := ui.Rect{X: lx, Y: ly, W: tw, H: th}
				if isActive || !rectCollidesAny(cand, drawnLabels) {
					drawnLabels = append(drawnLabels, cand)
					bCol := p.BorderStrong.Alpha(0.65)
					if isActive {
						bCol = col
					}
					cn.hasLabel = true
					cn.labelRect = cand
					cn.labelBorderPath = rectPath(cand, 4)
					cn.labelBorderCol = bCol
					cn.labelText = tagText
				}
			}
		}
		if activeID != "" && nd.ID == activeID && !tooltip.valid {
			tooltip = buildCachedNodeTooltip(r, p, nd, x, y, privacyMask)
		}
		nodes = append(nodes, cn)
	}

	ms.nodeLayerCache = cachedNodeLayer{
		valid:   true,
		key:     key,
		nodes:   nodes,
		tooltip: tooltip,
	}
	return ms.nodeLayerCache
}

// paintCanvasText 使用 MyGo 1.0 ShapeText 在原生 GPU 画布上绘制单行矢量文字。
func paintCanvasText(pt *ui.Painter, x, y float32, text string, size float32, col style.Color) {
	if text == "" {
		return
	}
	pt.Text(pt.ShapeText(text, style.FontSize(size), 0), x, y, col)
}

// renderGeoMapCanvas 渲染支持双离线风格（精密矢量轮廓 / 赛博点阵）、60fps 发光流光数据包与缩放拖拽的原生 GPU 世界链路地图
func (m *Module) renderGeoMapCanvas(p uikit.Palette, ms *routeMapState, height float32) {
	oceanBg := style.Hex("#E8EEF6")
	if p.Dark {
		oceanBg = style.Hex("#0A101C")
	}

	dragSig := ui.NewSignal(ms.DragActive)
	zoomSig := ui.NewSignal(ms.Zoom)

	canvas := ui.Box().Key("netmap-gpu-canvas").Style(
		style.Width(style.Fill),
		style.Height(height),
		style.Radius(12),
		style.Background(oceanBg),
		style.BorderWidth(1),
		style.BorderColor(p.Border),
		style.Overflow(style.Clip),
		style.Cursor(func() style.CursorShape {
			if dragSig.Get() {
				return style.CursorGrabbing
			}
			return style.CursorGrab
		}),
	).Direction(ui.LeftToRight)

	// 仅在地图/探测子域状态变更时重绘地图画布，保持画布元素本身稳定不销毁（避免拖拽丢捕获或动画重建）
	ui.Watch(func() [2]uint64 {
		return [2]uint64{m.mapRev.Get(), m.probeRev.Get()}
	}, func(_, _ [2]uint64) {
		if zoomSig.Peek() != ms.Zoom {
			zoomSig.Set(ms.Zoom)
		}
		canvas.Repaint()
	})

	// 优先复用已缓存的投影节点坐标做命中测试，避免每帧重复投影全部节点
	findHitNode := func(px, py float32) string {
		if !ms.HasRect || ms.LastRect.W <= 20 || ms.LastRect.H <= 20 {
			return ""
		}
		bestID := ""
		bestDistSq := float32(15 * 15)
		camKey := makeCameraCacheKey(ms.LastRect, ms.Zoom, ms.PanX, ms.PanY)
		if ms.nodeLayerCache.valid && ms.nodeLayerCache.key.cam == camKey && ms.nodeLayerCache.key.sceneGen == ms.sceneCacheGen {
			for _, cn := range ms.nodeLayerCache.nodes {
				dx := px - cn.x
				dy := py - cn.y
				d2 := dx*dx + dy*dy
				if d2 <= bestDistSq {
					bestDistSq = d2
					bestID = cn.node.ID
				}
			}
			return bestID
		}
		scene := m.buildGeoMapScene()
		for _, nd := range scene.Nodes {
			x, y := projectMapCoord(nd.Coord, ms.LastRect, ms.Zoom, ms.PanX, ms.PanY)
			dx := px - x
			dy := py - y
			d2 := dx*dx + dy*dy
			if d2 <= bestDistSq {
				bestDistSq = d2
				bestID = nd.ID
			}
		}
		return bestID
	}

	canvas.OnPointerMove(func(lx, ly float32) {
		if !ms.HasRect {
			return
		}
		wx := ms.LastRect.X + lx
		wy := ms.LastRect.Y + ly
		ms.MouseX = wx
		ms.MouseY = wy
		ms.MouseInside = true
		hit := findHitNode(wx, wy)
		if hit != ms.HoveredNodeID {
			ms.HoveredNodeID = hit
			canvas.Repaint()
		}
	})

	canvas.OnHover(func(in bool) {
		ms.MouseInside = in
		if !in && ms.HoveredNodeID != "" {
			ms.HoveredNodeID = ""
			canvas.Repaint()
		}
	})

	canvas.OnPinch(func(pn ui.Pinch) {
		if pn.Scale > 0 && pn.Scale != 1 {
			wx := ms.LastRect.X + pn.X
			wy := ms.LastRect.Y + pn.Y
			m.zoomMapAt(ms, wx, wy, ms.Zoom*pn.Scale)
			zoomSig.Set(ms.Zoom)
			canvas.Repaint()
		}
	})

	canvas.OnScroll(func(ev ui.ScrollEvent) bool {
		if ev.DY != 0 {
			factor := float32(math.Exp(-float64(ev.DY) * 0.0022))
			if factor < 0.78 {
				factor = 0.78
			} else if factor > 1.28 {
				factor = 1.28
			}
			wx := ms.LastRect.X + ev.X
			wy := ms.LastRect.Y + ev.Y
			m.zoomMapAt(ms, wx, wy, ms.Zoom*factor)
			zoomSig.Set(ms.Zoom)
			canvas.Repaint()
			return true
		}
		return false
	})

	canvas.OnPointer(func(ev ui.PointerEvent) {
		wx := ev.Window.X
		wy := ev.Window.Y
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button == 0 || ev.Button == 2 {
				ms.DragActive = true
				ms.DragStartX = wx
				ms.DragStartY = wy
				ms.DragLastX = wx
				ms.DragLastY = wy
				ms.DragMoved = false
				dragSig.Set(true)
			}
		case ui.PointerMove:
			if ms.DragActive {
				dx := wx - ms.DragLastX
				dy := wy - ms.DragLastY
				if math.Abs(float64(wx-ms.DragStartX)) > 3 || math.Abs(float64(wy-ms.DragStartY)) > 3 {
					ms.DragMoved = true
				}
				ms.PanX += dx
				ms.PanY += dy
				ms.DragLastX = wx
				ms.DragLastY = wy
				clampMapCamera(ms)
				canvas.Repaint()
			}
		case ui.PointerRelease:
			if ms.DragActive {
				wasDrag := ms.DragMoved
				ms.DragActive = false
				ms.DragMoved = false
				dragSig.Set(false)
				if !wasDrag && ev.Button == 0 {
					hit := findHitNode(wx, wy)
					if hit != ms.SelectedNodeID {
						ms.SelectedNodeID = hit
						m.mapRev.Bump()
					}
				}
				canvas.Repaint()
			}
		case ui.PointerCancel:
			if ms.DragActive {
				ms.DragActive = false
				ms.DragMoved = false
				dragSig.Set(false)
				canvas.Repaint()
			}
		}
	})

	canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
		ms.LastRect = r
		ms.HasRect = true
		ms.lastThemeDark = p.Dark
		scene := m.buildGeoMapScene()
		ms.lastSceneArcCount = len(scene.Arcs)
		if r.W <= 20 || r.H <= 20 {
			return
		}

		privacyMask := m.privacyMask()
		zoomNow, panXNow, panYNow := ms.Zoom, ms.PanX, ms.PanY
		styleNow := ms.Style
		animPaused := ms.AnimPaused
		hoveredID := ms.HoveredNodeID
		selectedID := ms.SelectedNodeID

		// 仅在活跃流光未暂停且存在链路弧线时驱动 60fps 动画帧，空载或暂停零 GPU 唤醒
		nowSec := float64(pt.Now().UnixMilli()%600000) / 1000.0
		if !animPaused && len(scene.Arcs) > 0 {
			pt.AnimationFrame()
		}

		pt.Clip(r, 12, func() {
			// 1. 深邃海面层次背景与中心科技径向微光
			if p.Dark {
				pt.FillGradient(r, ui.LinearGradient{
					Angle: 165,
					Oklab: true,
					From:  style.Hex("#09101E"),
					To:    style.Hex("#0F1A2E"),
				}, 0)
				pt.FillRadialGradient(r, ui.RadialGradient{
					Center: ui.Point{X: 0.52, Y: 0.44},
					Radius: max(r.W, r.H) * 0.62,
					Oklab:  true,
					Stops: []ui.GradientStop{
						{Color: style.Hex("#0EA5E9").Alpha(0.11), At: 0},
						{Color: style.Hex("#3B82F6").Alpha(0.04), At: 0.52},
						{Color: style.Transparent, At: 1},
					},
				}, 0)
			} else {
				pt.FillGradient(r, ui.LinearGradient{
					Angle: 165,
					Oklab: true,
					From:  style.Hex("#EEF3F9"),
					To:    style.Hex("#E2EAF4"),
				}, 0)
				pt.FillRadialGradient(r, ui.RadialGradient{
					Center: ui.Point{X: 0.52, Y: 0.44},
					Radius: max(r.W, r.H) * 0.62,
					Oklab:  true,
					Stops: []ui.GradientStop{
						{Color: style.Hex("#0284C7").Alpha(0.08), At: 0},
						{Color: style.Hex("#3B82F6").Alpha(0.03), At: 0.55},
						{Color: style.Transparent, At: 1},
					},
				}, 0)
			}

			// 2. 经纬网格与赤道基准线（复用静态合批路径，零逐帧分配）
			gridCol := style.Hex("#64748B").Alpha(0.16)
			eqCol := style.Hex("#0284C7").Alpha(0.24)
			if p.Dark {
				gridCol = style.Hex("#38BDF8").Alpha(0.10)
				eqCol = style.Hex("#38BDF8").Alpha(0.22)
			}
			gridLayer := m.ensureGridOverlay(ms, r, zoomNow, panXNow, panYNow)
			if gridLayer.gridPath != nil {
				pt.StrokePath(gridLayer.gridPath, 0.85, gridCol)
			}
			if gridLayer.equatorPath != nil {
				pt.StrokePath(gridLayer.equatorPath, 1.0, eqCol)
			}

			// 3. 离线世界底图：双风格一键热切（精密矢量轮廓 vs 预投影赛博点阵）
			if styleNow == mapStyleDotMatrix {
				m.paintDotMatrixBasemap(pt, r, p, ms, zoomNow, panXNow, panYNow)
			} else {
				m.paintVectorBasemap(pt, r, p, ms, zoomNow, panXNow, panYNow)
			}

			// 4. 大圆弧发光链路与 60fps 动态流光数据包粒子（高密度全景自动衰减单弧透明度，几何路径与 cumLen[] 二分索引按相机视口缓存）
			arcCamKey := makeCameraCacheKey(r, zoomNow, panXNow, panYNow)
			if ms.arcGeomCache == nil || ms.arcCacheKey != arcCamKey || len(ms.arcGeomCache) > max(128, len(scene.Arcs)*2) {
				ms.arcCacheKey = arcCamKey
				ms.arcGeomCache = make(map[string]cachedArcGeom, len(scene.Arcs))
			}
			denseCrowd := len(scene.Arcs) > 16
			for _, arc := range scene.Arcs {
				highlighted := (hoveredID != "" && (arc.FromID == hoveredID || arc.ToID == hoveredID)) ||
					(selectedID != "" && (arc.FromID == selectedID || arc.ToID == selectedID))
				dimmed := (hoveredID != "" || selectedID != "") && !highlighted
				m.paintAnimatedGeoArc(pt, r, p, ms, arc, zoomNow, panXNow, panYNow, nowSec, animPaused, highlighted, dimmed, denseCrowd)
			}

			// 5. 节点雷达脉冲波纹与高对比度节点圆点（静态节点路径与标牌布局按相机/场景/选择缓存）
			nodeLayer := m.ensureNodeLayer(ms, r, p, scene, zoomNow, panXNow, panYNow, hoveredID, selectedID, privacyMask)
			pillBg := style.Hex("#0F172A").Alpha(0.84)
			pillFg := style.Hex("#E2E8F0")
			if !p.Dark {
				pillBg = style.Hex("#FFFFFF").Alpha(0.90)
				pillFg = style.Hex("#0F172A")
			}
			for _, cn := range nodeLayer.nodes {
				if !cn.visible {
					continue
				}
				// 动态雷达扩散环
				if !animPaused && (cn.isImportant || cn.node.Status == "fail") {
					phase := math.Mod(nowSec*0.65+float64(cn.node.HopNum)*0.19, 1.0)
					rad := float32(6.0 + 13.0*phase)
					alpha := float32((1.0 - phase) * 0.55)
					ring := &ui.Path{}
					ring.Circle(cn.x, cn.y, rad)
					pt.StrokePath(ring, 1.35, cn.col.Alpha(alpha))
				}

				if cn.glowPath != nil {
					pt.FillPath(cn.glowPath, cn.col.Alpha(0.24))
				}
				if cn.corePath != nil {
					pt.FillPath(cn.corePath, cn.col)
					pt.StrokePath(cn.corePath, 1.3, style.Hex("#FFFFFF").Alpha(0.85))
				}

				if cn.hasLabel {
					pt.Fill(cn.labelRect, pillBg, 4)
					if cn.labelBorderPath != nil {
						pt.StrokePath(cn.labelBorderPath, 1.0, cn.labelBorderCol)
					}
					paintCanvasText(pt, cn.labelRect.X+6, cn.labelRect.Y+3, cn.labelText, 9.5, pillFg)
				}
			}

			// 6. 悬停或选中节点玻璃感浮动详情卡（复用缓存布局与边框路径）
			if nodeLayer.tooltip.valid {
				m.paintCachedNodeTooltip(pt, p, nodeLayer.tooltip)
			}
		})
	})

	// 画布四角覆盖紧凑功能 HUD（全部采用清晰简短文字标签）
	canvas.Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(10, 12), style.Justify(style.SpaceBetween)).Children(func() {
			// 顶部悬浮栏：左=模式状态摘要，右=双风格切换 + 动画开关 + 缩放聚焦控制
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				// 左上角轻态指标徽章
				hudBg := style.Hex("#FFFFFF").Alpha(0.86)
				if p.Dark {
					hudBg = style.Hex("#0F172A").Alpha(0.80)
				}

				ui.Row().Style(style.Padding(4, 9), style.Gap(7), style.Radius(8), style.Background(hudBg), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
					ui.Box().Style(uikit.SizeAttr(6.5, 6.5), style.Radius(99), style.Background(p.Cyan), style.NoShrink(true))

					ui.Text(func() string {
						m.mapRev.Track()
						m.probeRev.Track()
						ms.lastThemeDark = p.Dark
						scene := m.buildGeoMapScene()
						return i18n.Tf("t_netmap_hud_nodes_arcs", i18n.Args{
							"nodes": len(scene.Nodes),
							"arcs":  len(scene.Arcs),
						})
					}).Style(style.FontSize(p.FS(10.5)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Text), style.SingleLine(true))

					ui.Show(func() bool {
						m.mapRev.Track()
						return ms.Mode == mapModeTrace && ms.TraceSession.PrimaryRoute != ""
					}, func() {
						ui.Row().Style(style.Padding(2, 6), style.Radius(5), style.Background(p.AccentSoft), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							ui.Text(func() string {
								m.mapRev.Track()
								return ms.TraceSession.PrimaryRoute
							}).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.Accent), style.SingleLine(true))
						})
					})

					ui.Show(func() bool {
						m.mapRev.Track()
						return ms.Mode == mapModeTrace && ms.TraceSession.TotalDistanceKm > 0
					}, func() {
						ui.Row().Style(style.Padding(2, 6), style.Radius(5), style.Background(p.SurfaceSub), style.Align(style.Center), style.NoShrink(true)).Children(func() {
							ui.Text(func() string {
								m.mapRev.Track()
								return fmt.Sprintf("%.0f km", ms.TraceSession.TotalDistanceKm)
							}).Style(style.FontSize(p.FS(10)), style.FontWeight(style.Weight(p.FW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
						})
					})
				})

				ui.Spacer()

				// 右上角双风格切换 + 动效 + 相机工具条（外框与相机控制稳定挂载一次）
				ui.Row().Style(style.Padding(3, 5), style.Gap(4), style.Radius(9), style.Background(hudBg), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {
					ui.DynamicOn(func() struct {
						style  string
						paused bool
						locale string
					} {
						m.mapRev.Track()
						return struct {
							style  string
							paused bool
							locale string
						}{style: ms.Style, paused: ms.AnimPaused, locale: m.effectiveLocale()}
					}, func(k struct {
						style  string
						paused bool
						locale string
					}) {
						uikit.RenderToggleChip(p, "nm-style-vec", i18n.T("t_netmap_style_vector"), k.style == mapStyleVector, func() {
							ms.Style = mapStyleVector
							m.mapRev.Bump()
						})

						uikit.RenderToggleChip(p, "nm-style-dot", i18n.T("t_netmap_style_dot"), k.style == mapStyleDotMatrix, func() {
							ms.Style = mapStyleDotMatrix
							m.mapRev.Bump()
						})

						ui.Box().Style(style.Width(1), style.Height(15), style.Background(p.Divider), style.NoShrink(true))
						animLbl := i18n.T("t_netmap_btn_pause_anim")
						if k.paused {
							animLbl = i18n.T("t_netmap_btn_resume_anim")
						}
						uikit.RenderToggleChip(p, "nm-anim-toggle", animLbl, !k.paused, func() {
							ms.AnimPaused = !ms.AnimPaused
							m.syncTickNeedFlags()
							m.mapRev.Bump()
						})
					})

					uikit.RenderToggleChip(p, "nm-cam-focus", i18n.T("t_netmap_btn_focus"), false, func() {
						m.focusMapOnScene(ms, m.buildGeoMapScene())
						zoomSig.Set(ms.Zoom)
						canvas.Repaint()
						uikit.MarkScopedUpdate()
					})

					uikit.RenderToggleChip(p, "nm-cam-reset", i18n.T("t_netmap_btn_reset_view"), false, func() {
						m.resetMapCamera(ms)
						zoomSig.Set(ms.Zoom)
						canvas.Repaint()
						uikit.MarkScopedUpdate()
					})

					uikit.RenderToggleChip(p, "nm-cam-zin", "+", false, func() {
						m.zoomMapAt(ms, ms.LastRect.X+ms.LastRect.W*0.5, ms.LastRect.Y+ms.LastRect.H*0.5, ms.Zoom*1.25)
						zoomSig.Set(ms.Zoom)
						canvas.Repaint()
						uikit.MarkScopedUpdate()
					})

					uikit.RenderToggleChip(p, "nm-cam-zout", "-", false, func() {
						m.zoomMapAt(ms, ms.LastRect.X+ms.LastRect.W*0.5, ms.LastRect.Y+ms.LastRect.H*0.5, ms.Zoom*0.8)
						zoomSig.Set(ms.Zoom)
						canvas.Repaint()
						uikit.MarkScopedUpdate()
					})
				})
			})

			// 底部图例条：左=延迟色标图例，右=当前缩放比例与操作提示
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
				hudBg := style.Hex("#FFFFFF").Alpha(0.84)
				if p.Dark {
					hudBg = style.Hex("#0F172A").Alpha(0.78)
				}

				ui.Row().Style(style.Padding(4, 9), style.Gap(10), style.Radius(8), style.Background(hudBg), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center), style.Wrap(true)).Children(func() {
					renderMapLegendDot(p, style.Hex("#10B981"), i18n.T("t_netmap_legend_fast"))
					renderMapLegendDot(p, style.Hex("#F59E0B"), i18n.T("t_netmap_legend_slow"))
					renderMapLegendDot(p, style.Hex("#EF4444"), i18n.T("t_netmap_legend_loss"))
					renderMapLegendDot(p, style.Hex("#A855F7"), i18n.T("t_netmap_legend_proxy"))
				})
				ui.Spacer()

				ui.Row().Style(style.Padding(4, 9), style.Gap(8), style.Radius(8), style.Background(hudBg), style.BorderWidth(1), style.BorderColor(p.Border), style.Align(style.Center)).Children(func() {

					ui.Text(i18n.T("t_netmap_hint_pan_zoom")).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextMuted), style.SingleLine(true))

					ui.Text(func() string {
						return fmt.Sprintf("%.0f%%", zoomSig.Get()*100)
					}).Style(style.FontSize(p.FS(10)), style.Font(p.Mono()), style.FontWeight(style.Weight(p.MonoFW(600))), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
			})
		})
	})
}

func renderMapLegendDot(p uikit.Palette, col style.Color, label string) {
	ui.Row().Style(style.Align(style.Center), style.Gap(4), style.NoShrink(true)).Children(func() {
		ui.Box().Style(uikit.SizeAttr(6.5, 6.5), style.Radius(99), style.Background(col), style.NoShrink(true))

		ui.Text(label).Style(style.FontSize(p.FS(10)), style.TextColor(p.TextSecondary), style.SingleLine(true))
	})
}

func (m *Module) paintVectorBasemap(pt *ui.Painter, r ui.Rect, p uikit.Palette, ms *routeMapState, zoom, panX, panY float32) {
	paths, anchors := m.ensureVectorBasemapPaths(ms, r, zoom, panX, panY)
	landFill := style.Hex("#D4DFEE")
	coastStroke := style.Hex("#64748B").Alpha(0.55)
	coastGlow := style.Hex("#0284C7").Alpha(0.10)
	regionCol := style.Hex("#64748B").Alpha(0.38)
	if p.Dark {
		landFill = style.Hex("#162338")
		coastStroke = style.Hex("#38BDF8").Alpha(0.34)
		coastGlow = style.Hex("#38BDF8").Alpha(0.09)
		regionCol = style.Hex("#94A3B8").Alpha(0.24)
	}
	for _, polyPath := range paths {
		pt.StrokePath(polyPath, 3.2, coastGlow)
		pt.FillPath(polyPath, landFill)
		pt.StrokePath(polyPath, 1.0, coastStroke)
	}
	for _, anc := range anchors {
		paintCanvasText(pt, anc.x, anc.y, anc.label, 8.5, regionCol)
	}
}

func (m *Module) paintDotMatrixBasemap(pt *ui.Painter, r ui.Rect, p uikit.Palette, ms *routeMapState, zoom, panX, panY float32) {
	layer := m.ensureDotMatrixLayer(ms, r, zoom, panX, panY)
	innerCol := style.Hex("#94ACC9").Alpha(0.68)
	edgeCol := style.Hex("#0284C7").Alpha(0.76)
	if p.Dark {
		innerCol = style.Hex("#253D5E").Alpha(0.88)
		edgeCol = style.Hex("#38BDF8").Alpha(0.70)
	}
	for _, rect := range layer.innerRects {
		pt.Fill(rect, innerCol, layer.dotR)
	}
	for _, rect := range layer.edgeRects {
		pt.Fill(rect, edgeCol, layer.edgeR)
	}
}

func buildArcCumulativeIndex(geom *cachedArcGeom) {
	totalSegs := 0
	for _, lens := range geom.segLens {
		totalSegs += len(lens)
	}
	if totalSegs == 0 {
		return
	}
	geom.cumLen = make([]float64, 0, totalSegs)
	geom.flatFrom = make([]arcPt2, 0, totalSegs)
	geom.flatTo = make([]arcPt2, 0, totalSegs)
	geom.flatSegLen = make([]float64, 0, totalSegs)
	acc := 0.0
	for si, pts := range geom.pixelSegs {
		lens := geom.segLens[si]
		for i := 1; i < len(pts); i++ {
			segL := lens[i-1]
			if segL <= 0 {
				continue
			}
			acc += segL
			geom.cumLen = append(geom.cumLen, acc)
			geom.flatFrom = append(geom.flatFrom, pts[i-1])
			geom.flatTo = append(geom.flatTo, pts[i])
			geom.flatSegLen = append(geom.flatSegLen, segL)
		}
	}
	geom.totalLen = acc
}

// sampleArcAtDist uses binary search over precomputed cumulative arc lengths for O(log N) packet placement.
func sampleArcAtDist(geom cachedArcGeom, targetDist float64) (arcPt2, bool) {
	n := len(geom.cumLen)
	if n == 0 || geom.totalLen <= 0 || targetDist < 0 {
		return arcPt2{}, false
	}
	if targetDist > geom.totalLen {
		targetDist = geom.totalLen
	}
	idx := sort.Search(n, func(i int) bool {
		return geom.cumLen[i] >= targetDist
	})
	if idx >= n {
		idx = n - 1
	}
	prevCum := 0.0
	if idx > 0 {
		prevCum = geom.cumLen[idx-1]
	}
	segLen := geom.flatSegLen[idx]
	if segLen <= 0 {
		return geom.flatTo[idx], true
	}
	u := float32((targetDist - prevCum) / segLen)
	if u < 0 {
		u = 0
	} else if u > 1 {
		u = 1
	}
	from := geom.flatFrom[idx]
	to := geom.flatTo[idx]
	return arcPt2{
		x: from.x + (to.x-from.x)*u,
		y: from.y + (to.y-from.y)*u,
	}, true
}

func (m *Module) ensureCachedArcGeom(
	ms *routeMapState,
	r ui.Rect,
	arc geoMapArc,
	zoom, panX, panY float32,
) (cachedArcGeom, bool) {
	if ms != nil && ms.arcGeomCache != nil {
		if cached, ok := ms.arcGeomCache[arc.ID]; ok &&
			cached.fromLat == arc.From.Lat && cached.fromLon == arc.From.Lon &&
			cached.toLat == arc.To.Lat && cached.toLon == arc.To.Lon &&
			cached.dashed == arc.Dashed {
			return cached, cached.totalLen >= 4
		}
	}

	segments := netcheck.GreatCircleArcPoints(arc.From, arc.To, 28)
	geom := cachedArcGeom{
		fromLat: arc.From.Lat,
		fromLon: arc.From.Lon,
		toLat:   arc.To.Lat,
		toLon:   arc.To.Lon,
		dashed:  arc.Dashed,
	}
	if len(segments) > 0 {
		geom.pixelSegs = make([][]arcPt2, 0, len(segments))
		geom.segLens = make([][]float64, 0, len(segments))
		geom.paths = make([]*ui.Path, 0, len(segments))
		for _, seg := range segments {
			if len(seg) < 2 {
				continue
			}
			pts := make([]arcPt2, len(seg))
			lens := make([]float64, len(seg)-1)
			xStart, yStart := projectMapCoord(seg[0], r, zoom, panX, panY)
			xEnd, yEnd := projectMapCoord(seg[len(seg)-1], r, zoom, panX, panY)
			chord := math.Hypot(float64(xEnd-xStart), float64(yEnd-yStart))
			lift := 0.0
			if len(segments) == 1 && chord > 18 && chord < 380 {
				lift = math.Min(36.0, chord*0.16)
			}
			path := &ui.Path{}
			path.Cap(ui.RoundCap)
			for i, c := range seg {
				x, y := projectMapCoord(c, r, zoom, panX, panY)
				if lift > 0 {
					t := float64(i) / float64(len(seg)-1)
					y -= float32(math.Sin(t*math.Pi) * lift)
				}
				pts[i] = arcPt2{x: x, y: y}
				if i == 0 {
					path.MoveTo(x, y)
				} else {
					path.LineTo(x, y)
					segL := math.Hypot(float64(pts[i].x-pts[i-1].x), float64(pts[i].y-pts[i-1].y))
					lens[i-1] = segL
					geom.totalLen += segL
				}
			}
			if arc.Dashed {
				path.Dash(0, 5, 5)
			}
			geom.pixelSegs = append(geom.pixelSegs, pts)
			geom.segLens = append(geom.segLens, lens)
			geom.paths = append(geom.paths, path)
		}
		buildArcCumulativeIndex(&geom)
	}
	if ms != nil {
		if ms.arcGeomCache == nil {
			ms.arcGeomCache = map[string]cachedArcGeom{}
		}
		ms.arcGeomCache[arc.ID] = geom
		ms.arcGeomBuilds++
	}
	return geom, geom.totalLen >= 4
}

func (m *Module) paintAnimatedGeoArc(
	pt *ui.Painter,
	r ui.Rect,
	p uikit.Palette,
	ms *routeMapState,
	arc geoMapArc,
	zoom, panX, panY float32,
	nowSec float64,
	animPaused bool,
	highlighted, dimmed, denseCrowd bool,
) {
	geom, ok := m.ensureCachedArcGeom(ms, r, arc, zoom, panX, panY)
	if !ok {
		return
	}

	baseCol := geoStatusColor(p, arc.Status)
	alphaScale := float32(1.0)
	if denseCrowd && !highlighted && arc.Status != "proxy" && arc.Status != "fail" {
		alphaScale = 0.42
	}
	if dimmed {
		alphaScale = 0.22
	}
	strokeW := arc.Weight
	if strokeW <= 0 {
		strokeW = 1.6
	}
	if denseCrowd && !highlighted && arc.Status != "proxy" {
		strokeW = 1.15
	}
	if highlighted {
		strokeW += 1.0
	}

	// 1. 发光底层 + 清晰主弧线（直接复用缓存的 *ui.Path，零每帧大圆弧重算与路径分配）
	glowAlpha := float32(0.18) * alphaScale
	if p.Dark {
		glowAlpha = 0.26 * alphaScale
	}
	if highlighted {
		glowAlpha *= 1.45
	}
	for _, path := range geom.paths {
		pt.StrokePath(path, strokeW*3.1, baseCol.Alpha(glowAlpha))
		pt.StrokePath(path, strokeW, baseCol.Alpha(0.86*alphaScale))
	}

	// 2. 60fps 彗星尾流光数据包粒子（cumLen[] 二分查找 + GPU 圆角矩形零路径分配）
	if animPaused || dimmed {
		return
	}
	pulses := arc.PulseCount
	if pulses <= 0 {
		pulses = 1
	}
	// 速率柔和映射真实延迟（低延迟流畅敏捷，高延迟沉稳滑行）
	speed := 0.42
	if arc.LatencyMs > 0 {
		speed = 0.56 - math.Min(0.32, arc.LatencyMs/750.0)
	}
	if arc.Status == "fail" {
		speed = 0.22
	}

	totalLen := geom.totalLen
	whiteCore := style.Hex("#FFFFFF").Alpha(0.95)
	haloCol := baseCol.Alpha(0.38)

	for k := 0; k < pulses; k++ {
		t := math.Mod(nowSec*speed+arc.PhaseOffset+float64(k)/float64(pulses), 1.0)
		headDist := t * totalLen
		head, ok := sampleArcAtDist(geom, headDist)
		if !ok {
			continue
		}
		// 绘制彗星高亮拖尾（4 段渐淡尾迹）
		tailLen := math.Min(26.0, totalLen*0.18)
		prevPt := head
		for step := 1; step <= 4; step++ {
			d := headDist - tailLen*float64(step)/4.0
			if d < 0 {
				break
			}
			curPt, ok2 := sampleArcAtDist(geom, d)
			if !ok2 {
				break
			}
			// 跨日期变更线跳变保护
			if math.Hypot(float64(curPt.x-prevPt.x), float64(curPt.y-prevPt.y)) > 60 {
				break
			}
			fade := float32(1.0-float64(step)/4.6) * 0.85
			pt.Line(prevPt.x, prevPt.y, curPt.x, curPt.y, strokeW*1.65, baseCol.Alpha(fade))
			prevPt = curPt
		}
		// 数据包光核（零 *ui.Path 堆分配）
		pt.Fill(ui.Rect{X: head.x - 5.2, Y: head.y - 5.2, W: 10.4, H: 10.4}, haloCol, 5.2)
		pt.Fill(ui.Rect{X: head.x - 2.4, Y: head.y - 2.4, W: 4.8, H: 4.8}, whiteCore, 2.4)
	}
}

func buildCachedNodeTooltip(r ui.Rect, p uikit.Palette, nd geoMapNode, nx, ny float32, privacyMask bool) cachedNodeTooltip {
	lines := make([]string, 0, 4)
	dispLabel := maskTextIfIP(nd.Label, privacyMask)
	title := dispLabel
	if nd.HopNum > 0 {
		title = fmt.Sprintf("Hop #%d · %s", nd.HopNum, dispLabel)
	}
	lines = append(lines, uikit.TruncateText(title, 34))

	if nd.IP != "" {
		ipDisp := nd.IP
		if privacyMask {
			ipDisp = netcheck.MaskIPPrivacy(ipDisp)
		}
		meta := ipDisp
		if nd.ASN != "" {
			meta += " · " + nd.ASN
		}
		if nd.RouteTag != "" {
			meta += " · " + nd.RouteTag
		}
		lines = append(lines, uikit.TruncateText(meta, 40))
	} else if nd.SubLabel != "" {
		lines = append(lines, uikit.TruncateText(maskTextIfIP(nd.SubLabel, privacyMask), 38))
	}

	if nd.Location != "" {
		lines = append(lines, nd.Location)
	}

	var statParts []string
	if nd.LatencyMs > 0 {
		statParts = append(statParts, fmt.Sprintf("RTT %.1f ms", nd.LatencyMs))
	}
	if nd.LossPct > 0 {
		statParts = append(statParts, fmt.Sprintf("Loss %.0f%%", nd.LossPct))
	}
	if nd.ConnCount > 0 {
		statParts = append(statParts, fmt.Sprintf("TCP ×%d", nd.ConnCount))
	}
	if len(statParts) > 0 {
		lines = append(lines, strings.Join(statParts, " · "))
	}

	maxW := float32(130)
	for i, ln := range lines {
		fs := float32(10)
		if i == 0 {
			fs = 11
		}
		if w := estimateCanvasTextWidth(ln, fs); w > maxW {
			maxW = w
		}
	}
	boxW := maxW + 22
	if boxW < 152 {
		boxW = 152
	}
	if boxW > 246 {
		boxW = 246
	}
	boxH := float32(len(lines))*15.5 + 14

	tx := nx + 14
	ty := ny - boxH*0.5
	if tx+boxW > r.X+r.W-12 {
		tx = nx - 14 - boxW
	}
	if tx < r.X+10 {
		tx = r.X + 10
	}
	if ty < r.Y+44 {
		ty = r.Y + 44
	}
	if ty+boxH > r.Y+r.H-42 {
		ty = r.Y + r.H - 42 - boxH
	}

	card := ui.Rect{X: tx, Y: ty, W: boxW, H: boxH}
	col := geoStatusColor(p, nd.Status)
	return cachedNodeTooltip{
		valid:      true,
		card:       card,
		borderPath: rectPath(card, 8),
		borderCol:  col.Alpha(0.72),
		lines:      lines,
	}
}

func (m *Module) paintCachedNodeTooltip(pt *ui.Painter, p uikit.Palette, tip cachedNodeTooltip) {
	bg := style.Hex("#FFFFFF").Alpha(0.95)
	fgTitle := style.Hex("#0F172A")
	fgSub := style.Hex("#475569")
	if p.Dark {
		bg = style.Hex("#0D1526").Alpha(0.94)
		fgTitle = style.Hex("#F8FAFC")
		fgSub = style.Hex("#94A3B8")
	}
	pt.Fill(tip.card, bg, 8)
	if tip.borderPath != nil {
		pt.StrokePath(tip.borderPath, 1.2, tip.borderCol)
	}

	yCur := tip.card.Y + 8
	for i, ln := range tip.lines {
		if i == 0 {
			paintCanvasText(pt, tip.card.X+10, yCur, ln, 11, fgTitle)
		} else {
			paintCanvasText(pt, tip.card.X+10, yCur, ln, 10, fgSub)
		}
		yCur += 15.5
	}
}

func geoStatusColor(p uikit.Palette, status string) style.Color {
	switch status {
	case "proxy":
		return style.Hex("#A855F7")
	case "fail":
		return style.Hex("#EF4444")
	case "warn":
		return style.Hex("#F59E0B")
	case "timeout":
		return p.TextMuted
	default:
		if p.Dark {
			return style.Hex("#10B981")
		}
		return style.Hex("#059669")
	}
}

func rectCollidesAny(a ui.Rect, list []ui.Rect) bool {
	for _, b := range list {
		if a.X < b.X+b.W+4 && a.X+a.W+4 > b.X && a.Y < b.Y+b.H+3 && a.Y+a.H+3 > b.Y {
			return true
		}
	}
	return false
}

func estimateCanvasTextWidth(s string, fontSize float32) float32 {
	var total float32
	for _, r := range s {
		if r > 0x7F {
			total += fontSize * 0.96
		} else {
			total += fontSize * 0.54
		}
	}
	return total
}

func rectPath(r ui.Rect, rad float32) *ui.Path {
	p := &ui.Path{}
	if rad < 0 {
		rad = 0
	}
	p.MoveTo(r.X+rad, r.Y)
	p.LineTo(r.X+r.W-rad, r.Y)
	p.LineTo(r.X+r.W, r.Y+rad)
	p.LineTo(r.X+r.W, r.Y+r.H-rad)
	p.LineTo(r.X+r.W-rad, r.Y+r.H)
	p.LineTo(r.X+rad, r.Y+r.H)
	p.LineTo(r.X, r.Y+r.H-rad)
	p.LineTo(r.X, r.Y+rad)
	p.Close()
	return p
}
