package telemetry

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agent_deck/internal/core/config"
)

const (
	summaryFileName = "heatmap_summary.json"
	pendingFileName = "pending_events.jsonl"
)

// Collector 是面向 GPU UI 的无阻塞功能热力图采集与本地聚合引擎：
// UI 线程调用 Track 仅做轻量内存入队，后台单协程合并写盘并在 Close 时同步冲刷。
type Collector struct {
	dir        string
	appVersion string
	sessionID  string
	enabled    atomic.Bool

	mu              sync.RWMutex
	pendingMu       sync.Mutex // 保护 pending_events.jsonl 的追加、裁剪与上传确认原子性
	summary         HeatmapSummary
	pendingCount    int
	lastUploadAt    time.Time
	lastUploadErr   string
	lastUploadCount int

	// 模块停留时长跟踪
	activeModule   string
	activeModuleAt time.Time

	totalEvents atomic.Int64
	version     atomic.Uint64
	loaded      atomic.Bool
	loadedCh    chan struct{}

	// 不可变快照缓存（仅在版本号、UTC 日期或活跃模块停留秒数变化时重建，避免高频 UI 帧深拷贝与排序）
	snapMu           sync.RWMutex
	snapValid        bool
	snapVersion      uint64
	snapDay          string
	snapActiveMod    string
	snapLiveDwellSec int64
	snapCached       Snapshot

	inCh     chan Event
	flushCh  chan chan struct{}
	stopCh   chan struct{}
	doneCh   chan struct{}
	stopOnce sync.Once
	seq      atomic.Uint64
}

// NewCollector 初始化并启动后台热力图采集器；dir 为空时以纯内存模式运行（便于测试/演示模式）
func NewCollector(dataDir, appVersion, userRole string, enabled bool) *Collector {
	dir := ""
	if strings.TrimSpace(dataDir) != "" {
		dir = filepath.Join(strings.TrimSpace(dataDir), "telemetry")
	}
	role := strings.TrimSpace(userRole)
	c := &Collector{
		dir:        dir,
		appVersion: strings.TrimSpace(appVersion),
		sessionID:  newRandHex(6),
		summary: HeatmapSummary{
			SchemaVersion:  SchemaVersion,
			InstallID:      "inst_" + newRandHex(8),
			UserRole:       role,
			UpdatedAt:      time.Now().UTC(),
			ModuleDwellSec: map[string]int64{},
			RoleCounts:     map[string]int64{},
			Features:       map[string]*FeatureHeatStat{},
		},
		loadedCh: make(chan struct{}),
		inCh:     make(chan Event, 512),
		flushCh:  make(chan chan struct{}, 4),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	c.enabled.Store(enabled)
	if dir == "" {
		c.loaded.Store(true)
		close(c.loadedCh)
	}
	go c.runLoop(role)
	return c
}

func (c *Collector) waitLoaded() {
	if c == nil || c.loaded.Load() {
		return
	}
	<-c.loadedCh
}

// TotalEvents 无锁返回已聚合的事件总数（冷加载完成后仅执行单次原子读，零锁零分配）
func (c *Collector) TotalEvents() int64 {
	if c == nil {
		return 0
	}
	c.waitLoaded()
	return c.totalEvents.Load()
}

// SetEnabled 动态开关本地热力采集；关闭时立即停止模块停留计时，重新开启时从当前时刻恢复计时
func (c *Collector) SetEnabled(enabled bool) {
	if c == nil {
		return
	}
	c.waitLoaded()
	now := time.Now().UTC()
	c.mu.Lock()
	wasEnabled := c.enabled.Swap(enabled)
	if wasEnabled && !enabled {
		if c.activeModule != "" && !c.activeModuleAt.IsZero() {
			secs := int64(now.Sub(c.activeModuleAt).Seconds())
			if secs > 0 && secs < 12*3600 {
				if c.summary.ModuleDwellSec == nil {
					c.summary.ModuleDwellSec = map[string]int64{}
				}
				c.summary.ModuleDwellSec[c.activeModule] += secs
			}
		}
		c.activeModuleAt = time.Time{}
	} else if !wasEnabled && enabled {
		if c.activeModule != "" {
			c.activeModuleAt = now
		}
	}
	c.version.Add(1)
	c.mu.Unlock()
}

// Enabled 返回当前采集开关状态
func (c *Collector) Enabled() bool {
	if c == nil {
		return false
	}
	return c.enabled.Load()
}

// SetUserRole 更新当前用户角色画像（立即生效于后续采集事件与汇总元数据）
func (c *Collector) SetUserRole(role string) {
	if c == nil {
		return
	}
	c.waitLoaded()
	norm := strings.TrimSpace(role)
	c.mu.Lock()
	c.summary.UserRole = norm
	c.summary.UpdatedAt = time.Now().UTC()
	c.version.Add(1)
	c.mu.Unlock()
}

// Track 非阻塞记录一条功能点击/切换/快捷键行为事件（安全在 UI 线程调用，绝不卡帧）
func (c *Collector) Track(category EventCategory, targetID, module string, meta map[string]string) {
	if c == nil || !c.enabled.Load() {
		return
	}
	tid := sanitizeToken(targetID)
	if tid == "" {
		return
	}
	c.mu.RLock()
	role := c.summary.UserRole
	c.mu.RUnlock()

	var cleanMeta map[string]string
	if len(meta) > 0 {
		cleanMeta = make(map[string]string, len(meta))
		for k, v := range meta {
			ck := sanitizeToken(k)
			cv := sanitizeToken(v)
			if ck != "" && cv != "" {
				cleanMeta[ck] = cv
			}
		}
		if len(cleanMeta) == 0 {
			cleanMeta = nil
		}
	}

	ev := Event{
		ID:        fmt.Sprintf("%s_%d", c.sessionID, c.seq.Add(1)),
		Timestamp: time.Now().UTC(),
		SessionID: c.sessionID,
		Category:  category,
		TargetID:  tid,
		Module:    sanitizeToken(module),
		UserRole:  role,
		Meta:      cleanMeta,
	}
	select {
	case c.inCh <- ev:
	default:
		// 极端洪峰时静默丢弃而不阻塞主渲染线程
	}
}

// EnterModule 切换当前活跃模块，自动将上一模块的停留时长计入 ModuleDwellSec 并记录一次导航事件
func (c *Collector) EnterModule(module string) {
	if c == nil {
		return
	}
	mod := sanitizeToken(module)
	if mod == "" {
		return
	}
	c.waitLoaded()
	if !c.enabled.Load() {
		c.mu.Lock()
		c.activeModule = mod
		c.activeModuleAt = time.Time{}
		c.version.Add(1)
		c.mu.Unlock()
		return
	}
	now := time.Now().UTC()

	c.mu.Lock()
	prevMod := c.activeModule
	prevAt := c.activeModuleAt
	if prevMod == mod {
		if c.activeModuleAt.IsZero() {
			c.activeModuleAt = now
			c.version.Add(1)
		}
		c.mu.Unlock()
		return
	}
	if prevMod != "" && !prevAt.IsZero() {
		secs := int64(now.Sub(prevAt).Seconds())
		if secs > 0 && secs < 12*3600 {
			if c.summary.ModuleDwellSec == nil {
				c.summary.ModuleDwellSec = map[string]int64{}
			}
			c.summary.ModuleDwellSec[prevMod] += secs
		}
	}
	c.activeModule = mod
	c.activeModuleAt = now
	c.version.Add(1)
	c.mu.Unlock()

	c.Track(CategoryNav, "nav.enter."+mod, mod, nil)
}

// Flush 同步冲刷缓冲事件与最新模块停留时长至磁盘
func (c *Collector) Flush() {
	if c == nil {
		return
	}
	c.waitLoaded()
	c.flushActiveDwell()
	ack := make(chan struct{})
	select {
	case c.flushCh <- ack:
		select {
		case <-ack:
		case <-c.doneCh:
		}
	case <-c.doneCh:
	}
}

// Close 优雅结束采集协程并确保待落盘数据全部刷入磁盘
func (c *Collector) Close() {
	if c == nil {
		return
	}
	c.waitLoaded()
	c.flushActiveDwell()
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	<-c.doneCh
}

// Snapshot 返回当前热力聚合快照的线程安全不可变视图（带版本/日期/停留秒数缓存，避免高频 UI 帧重复克隆与排序）
func (c *Collector) Snapshot() Snapshot {
	if c == nil {
		return Snapshot{}
	}
	c.waitLoaded()
	now := time.Now().UTC()
	todayKey := now.Format("2006-01-02")

	c.mu.RLock()
	defer c.mu.RUnlock()

	ver := c.version.Load()
	activeMod := ""
	var liveDwell int64
	if c.enabled.Load() && c.activeModule != "" && !c.activeModuleAt.IsZero() {
		activeMod = c.activeModule
		if live := int64(now.Sub(c.activeModuleAt).Seconds()); live > 0 && live < 12*3600 {
			liveDwell = live
		}
	}

	c.snapMu.RLock()
	if c.snapValid && c.snapVersion == ver && c.snapDay == todayKey && c.snapActiveMod == activeMod && c.snapLiveDwellSec == liveDwell {
		snap := c.snapCached
		c.snapMu.RUnlock()
		return snap
	}
	c.snapMu.RUnlock()

	var todayCount int64
	features := make([]FeatureHeatStat, 0, len(c.summary.Features))
	for _, st := range c.summary.Features {
		if st == nil {
			continue
		}
		cp := *st
		if st.RecentDays != nil {
			cp.RecentDays = make(map[string]int64, len(st.RecentDays))
			for d, v := range st.RecentDays {
				cp.RecentDays[d] = v
			}
			todayCount += st.RecentDays[todayKey]
		}
		cp.Last7dCount = sumLastNDays(st.RecentDays, 7, now)
		features = append(features, cp)
	}
	sort.Slice(features, func(i, j int) bool {
		if features[i].TotalCount != features[j].TotalCount {
			return features[i].TotalCount > features[j].TotalCount
		}
		return features[i].TargetID < features[j].TargetID
	})

	dwell := make(map[string]int64, len(c.summary.ModuleDwellSec)+1)
	for k, v := range c.summary.ModuleDwellSec {
		dwell[k] = v
	}
	if activeMod != "" && liveDwell > 0 {
		dwell[activeMod] += liveDwell
	}

	roles := make(map[string]int64, len(c.summary.RoleCounts))
	for k, v := range c.summary.RoleCounts {
		roles[k] = v
	}

	snap := Snapshot{
		InstallID:       c.summary.InstallID,
		UserRole:        c.summary.UserRole,
		UpdatedAt:       c.summary.UpdatedAt,
		TotalEvents:     c.summary.TotalEvents,
		TodayEvents:     todayCount,
		PendingQueueLen: c.pendingCount,
		LastUploadAt:    c.lastUploadAt,
		LastUploadErr:   c.lastUploadErr,
		LastUploadCount: c.lastUploadCount,
		HourlyUTC:       c.summary.HourlyUTC,
		ModuleDwellSec:  dwell,
		RoleCounts:      roles,
		Features:        features,
	}

	c.snapMu.Lock()
	c.snapCached = snap
	c.snapVersion = ver
	c.snapDay = todayKey
	c.snapActiveMod = activeMod
	c.snapLiveDwellSec = liveDwell
	c.snapValid = true
	c.snapMu.Unlock()

	return snap
}

// Clear 清空本地热力统计与待上传事件队列（保留匿名 InstallID 与 UserRole）
func (c *Collector) Clear() error {
	if c == nil {
		return nil
	}
	c.waitLoaded()
	c.Flush()
	c.mu.Lock()
	installID := c.summary.InstallID
	role := c.summary.UserRole
	c.summary = HeatmapSummary{
		SchemaVersion:  SchemaVersion,
		InstallID:      installID,
		UserRole:       role,
		UpdatedAt:      time.Now().UTC(),
		ModuleDwellSec: map[string]int64{},
		RoleCounts:     map[string]int64{},
		Features:       map[string]*FeatureHeatStat{},
	}
	c.pendingCount = 0
	c.lastUploadErr = ""
	if c.enabled.Load() && c.activeModule != "" {
		c.activeModuleAt = time.Now().UTC()
	} else {
		c.activeModuleAt = time.Time{}
	}
	c.totalEvents.Store(0)
	c.version.Add(1)
	dir := c.dir
	c.mu.Unlock()

	if dir != "" {
		c.pendingMu.Lock()
		_ = os.Remove(filepath.Join(dir, pendingFileName))
		c.pendingMu.Unlock()
		return c.persistSummary()
	}
	return nil
}

// ExportJSON 将当前完整功能热力报告序列化为标准格式化 JSON 字节
func (c *Collector) ExportJSON() ([]byte, error) {
	snap := c.Snapshot()
	payload := struct {
		SchemaVersion  string            `json:"schemaVersion"`
		ExportedAt     time.Time         `json:"exportedAt"`
		AppVersion     string            `json:"appVersion"`
		InstallID      string            `json:"installId"`
		UserRole       string            `json:"userRole,omitempty"`
		TotalEvents    int64             `json:"totalEvents"`
		HourlyUTC      [24]int64         `json:"hourlyUtc"`
		ModuleDwellSec map[string]int64  `json:"moduleDwellSec"`
		RoleCounts     map[string]int64  `json:"roleCounts,omitempty"`
		Features       []FeatureHeatStat `json:"features"`
	}{
		SchemaVersion:  SchemaVersion,
		ExportedAt:     time.Now().UTC(),
		AppVersion:     c.appVersion,
		InstallID:      snap.InstallID,
		UserRole:       snap.UserRole,
		TotalEvents:    snap.TotalEvents,
		HourlyUTC:      snap.HourlyUTC,
		ModuleDwellSec: snap.ModuleDwellSec,
		RoleCounts:     snap.RoleCounts,
		Features:       snap.Features,
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// SeedDemoStats 在演示模式下注入逼真的功能热力样本，直观预览热力图分析界面
func (c *Collector) SeedDemoStats(role string) {
	if c == nil {
		return
	}
	c.waitLoaded()
	now := time.Now().UTC()
	d0 := now.Format("2006-01-02")
	d1 := now.AddDate(0, 0, -1).Format("2006-01-02")
	d2 := now.AddDate(0, 0, -2).Format("2006-01-02")

	c.mu.Lock()
	defer c.mu.Unlock()
	c.summary = HeatmapSummary{
		SchemaVersion: SchemaVersion,
		InstallID:     "demo_install_01",
		UserRole:      firstNonEmpty(role, "ai_coder"),
		UpdatedAt:     now,
		TotalEvents:   486,
		HourlyUTC: [24]int64{
			4, 2, 18, 42, 56, 39, 48, 61, 52, 34, 21, 14,
			19, 28, 32, 12, 4, 0, 0, 0, 0, 0, 0, 0,
		},
		ModuleDwellSec: map[string]int64{
			"workspace": 6420,
			"agents":    1840,
			"terminal":  2310,
			"sessions":  920,
			"accounts":  460,
			"gateway":   380,
		},
		RoleCounts: map[string]int64{
			"ai_coder": 486,
		},
		Features: map[string]*FeatureHeatStat{
			"workspace.launch.wsl_claude": {
				TargetID: "workspace.launch.wsl_claude", Category: CategoryLaunch, Module: "workspace",
				TotalCount: 94, LastAt: now.Add(-4 * time.Minute),
				RecentDays: map[string]int64{d0: 22, d1: 31, d2: 24},
			},
			"workspace.file.open": {
				TargetID: "workspace.file.open", Category: CategoryWorkspace, Module: "workspace",
				TotalCount: 86, LastAt: now.Add(-2 * time.Minute),
				RecentDays: map[string]int64{d0: 19, d1: 28, d2: 20},
			},
			"workspace.launch.win_shell": {
				TargetID: "workspace.launch.win_shell", Category: CategoryLaunch, Module: "workspace",
				TotalCount: 63, LastAt: now.Add(-8 * time.Minute),
				RecentDays: map[string]int64{d0: 14, d1: 21, d2: 15},
			},
			"agents.profile.switch": {
				TargetID: "agents.profile.switch", Category: CategorySwitch, Module: "agents",
				TotalCount: 52, LastAt: now.Add(-18 * time.Minute),
				RecentDays: map[string]int64{d0: 11, d1: 18, d2: 12},
			},
			"sidebar.mode.switch": {
				TargetID: "sidebar.mode.switch", Category: CategorySwitch, Module: "workspace",
				TotalCount: 47, LastAt: now.Add(-6 * time.Minute),
				RecentDays: map[string]int64{d0: 12, d1: 15, d2: 11},
			},
			"workspace.file.save": {
				TargetID: "workspace.file.save", Category: CategoryWorkspace, Module: "workspace",
				TotalCount: 41, LastAt: now.Add(-3 * time.Minute),
				RecentDays: map[string]int64{d0: 10, d1: 14, d2: 9},
			},
			"agents.quick_launch": {
				TargetID: "agents.quick_launch", Category: CategoryLaunch, Module: "agents",
				TotalCount: 38, LastAt: now.Add(-25 * time.Minute),
				RecentDays: map[string]int64{d0: 8, d1: 13, d2: 10},
			},
			"workspace.layout.switch": {
				TargetID: "workspace.layout.switch", Category: CategorySwitch, Module: "workspace",
				TotalCount: 34, LastAt: now.Add(-12 * time.Minute),
				RecentDays: map[string]int64{d0: 7, d1: 12, d2: 8},
			},
			"agents.filter.system": {
				TargetID: "agents.filter.system", Category: CategoryClick, Module: "agents",
				TotalCount: 31, LastAt: now.Add(-35 * time.Minute),
				RecentDays: map[string]int64{d0: 6, d1: 11, d2: 9},
			},
		},
	}
	c.pendingCount = 24
	c.totalEvents.Store(c.summary.TotalEvents)
	c.version.Add(1)
}

func (c *Collector) flushActiveDwell() {
	c.mu.Lock()
	if !c.enabled.Load() {
		c.activeModuleAt = time.Time{}
		c.mu.Unlock()
		return
	}
	if c.activeModule != "" && !c.activeModuleAt.IsZero() {
		now := time.Now().UTC()
		secs := int64(now.Sub(c.activeModuleAt).Seconds())
		if secs > 0 && secs < 12*3600 {
			if c.summary.ModuleDwellSec == nil {
				c.summary.ModuleDwellSec = map[string]int64{}
			}
			c.summary.ModuleDwellSec[c.activeModule] += secs
			c.activeModuleAt = now
			c.version.Add(1)
		}
	}
	c.mu.Unlock()
}

func (c *Collector) runLoop(initialRole string) {
	defer close(c.doneCh)
	if c.dir != "" {
		c.loadFromDisk(initialRole)
		c.loaded.Store(true)
		close(c.loadedCh)
	}

	var (
		timer   *time.Timer
		timerCh <-chan time.Time
	)
	armTimer := func() {
		if timer == nil {
			timer = time.NewTimer(DefaultFlushPeriod)
			timerCh = timer.C
		}
	}
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
			timerCh = nil
		}
	}
	defer stopTimer()

	batch := make([]Event, 0, 32)
	flushBatch := func(forcePersist bool) {
		stopTimer()
		if len(batch) > 0 {
			c.applyEvents(batch)
			c.appendPendingEvents(batch)
			batch = batch[:0]
			_ = c.persistSummary()
		} else if forcePersist && c.dir != "" {
			_ = c.persistSummary()
		}
	}

	for {
		select {
		case ev := <-c.inCh:
			batch = append(batch, ev)
			if len(batch) >= 32 {
				flushBatch(false)
			} else {
				armTimer()
			}
		case <-timerCh:
			timer = nil
			timerCh = nil
			if len(batch) > 0 {
				flushBatch(false)
			}
		case ack := <-c.flushCh:
			for {
				select {
				case ev := <-c.inCh:
					batch = append(batch, ev)
				default:
					goto drainedFlush
				}
			}
		drainedFlush:
			flushBatch(true)
			close(ack)
		case <-c.stopCh:
			for {
				select {
				case ev := <-c.inCh:
					batch = append(batch, ev)
				default:
					goto drainedStop
				}
			}
		drainedStop:
			flushBatch(true)
			return
		}
	}
}

func (c *Collector) applyEvents(events []Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.summary.Features == nil {
		c.summary.Features = map[string]*FeatureHeatStat{}
	}
	if c.summary.RoleCounts == nil {
		c.summary.RoleCounts = map[string]int64{}
	}
	cutoffDay := time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02")

	for i := range events {
		ev := &events[i]
		if ev.UserRole == "" && c.summary.UserRole != "" {
			ev.UserRole = c.summary.UserRole
		}
		ts := ev.Timestamp.UTC()
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		c.summary.TotalEvents++
		c.summary.UpdatedAt = ts
		c.summary.HourlyUTC[ts.Hour()]++
		if ev.UserRole != "" {
			c.summary.RoleCounts[ev.UserRole]++
		}

		st := c.summary.Features[ev.TargetID]
		if st == nil {
			st = &FeatureHeatStat{
				TargetID:   ev.TargetID,
				Category:   ev.Category,
				Module:     ev.Module,
				RecentDays: map[string]int64{},
			}
			c.summary.Features[ev.TargetID] = st
		}
		if st.RecentDays == nil {
			st.RecentDays = map[string]int64{}
		}
		st.TotalCount++
		st.LastAt = ts
		if ev.Module != "" {
			st.Module = ev.Module
		}
		dayKey := ts.Format("2006-01-02")
		st.RecentDays[dayKey]++
		for dk := range st.RecentDays {
			if dk < cutoffDay {
				delete(st.RecentDays, dk)
			}
		}
	}
	c.totalEvents.Store(c.summary.TotalEvents)
	c.version.Add(1)
}

func (c *Collector) loadFromDisk(defaultRole string) {
	if c.dir == "" {
		return
	}
	sumPath := filepath.Join(c.dir, summaryFileName)
	var (
		loaded    HeatmapSummary
		hasLoaded bool
	)
	if raw, err := os.ReadFile(sumPath); err == nil && len(raw) > 0 {
		if json.Unmarshal(raw, &loaded) == nil {
			hasLoaded = true
		}
	}
	pendingCnt := countJSONLLines(filepath.Join(c.dir, pendingFileName))

	c.mu.Lock()
	if hasLoaded {
		if loaded.InstallID == "" {
			loaded.InstallID = c.summary.InstallID
		}
		if loaded.SchemaVersion == "" {
			loaded.SchemaVersion = SchemaVersion
		}
		if loaded.ModuleDwellSec == nil {
			loaded.ModuleDwellSec = map[string]int64{}
		}
		if loaded.RoleCounts == nil {
			loaded.RoleCounts = map[string]int64{}
		}
		if loaded.Features == nil {
			loaded.Features = map[string]*FeatureHeatStat{}
		}
		if defaultRole != "" {
			loaded.UserRole = defaultRole
		}
		c.summary = loaded
	}
	c.pendingCount = pendingCnt
	c.totalEvents.Store(c.summary.TotalEvents)
	c.version.Add(1)
	c.mu.Unlock()
}

func (c *Collector) persistSummary() error {
	if c.dir == "" {
		return nil
	}
	c.mu.RLock()
	data, err := json.MarshalIndent(c.summary, "", "  ")
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return appcfg.AtomicWriteFile(filepath.Join(c.dir, summaryFileName), data, 0o600)
}

func (c *Collector) appendPendingEvents(events []Event) {
	if c.dir == "" || len(events) == 0 {
		return
	}
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	p := filepath.Join(c.dir, pendingFileName)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	written := 0
	for _, ev := range events {
		if b, merr := json.Marshal(ev); merr == nil {
			if _, werr := f.Write(append(b, '\n')); werr == nil {
				written++
			}
		}
	}
	_ = f.Close()

	c.mu.Lock()
	c.pendingCount += written
	if written > 0 {
		c.version.Add(1)
	}
	overLimit := c.pendingCount > MaxPendingEvents
	c.mu.Unlock()

	if overLimit {
		c.trimPendingQueueLocked(MaxPendingEvents)
	}
}

func (c *Collector) trimPendingQueueLocked(maxKeep int) {
	if c.dir == "" || maxKeep <= 0 {
		return
	}
	p := filepath.Join(c.dir, pendingFileName)
	lines, err := readJSONLLines(p)
	if err != nil || len(lines) <= maxKeep {
		return
	}
	kept := lines[len(lines)-maxKeep:]
	var buf strings.Builder
	for _, l := range kept {
		buf.WriteString(l)
		buf.WriteByte('\n')
	}
	if appcfg.AtomicWriteFile(p, []byte(buf.String()), 0o600) == nil {
		c.mu.Lock()
		c.pendingCount = len(kept)
		c.version.Add(1)
		c.mu.Unlock()
	}
}

func countJSONLLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	n := 0
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			n++
		}
	}
	return n
}

func readJSONLLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	var lines []string
	for sc.Scan() {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			lines = append(lines, t)
		}
	}
	return lines, sc.Err()
}

func sumLastNDays(days map[string]int64, n int, now time.Time) int64 {
	if len(days) == 0 || n <= 0 {
		return 0
	}
	cutoff := now.AddDate(0, 0, -(n - 1)).Format("2006-01-02")
	var total int64
	for d, v := range days {
		if d >= cutoff {
			total += v
		}
	}
	return total
}

func sanitizeToken(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > 96 {
		s = s[:96]
	}
	return s
}

func newRandHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err == nil {
		return hex.EncodeToString(b)
	}
	return fmt.Sprintf("%x", time.Now().UnixNano())
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}
