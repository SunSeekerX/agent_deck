package ui

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"github.com/egoist/mygo/ui/editor"
)

const sysNetHostsSystemBaseID = "__system__"

// sysNetUIState 承载网络模块 3 个系统网络子页签（端口与进程 / Hosts 方案 / 系统代理与工具箱）的状态与异步控制
type sysNetUIState struct {
	// Tab 2: 本机端口与开发进程监控
	Ports           []sysnet.ListeningPort
	PortsLoaded     bool
	PortsScanning   bool
	PortsErr        string
	PortsScannedAt  time.Time
	PortSearch      string
	PortFilter      string // all | windows | wsl | public
	PortsIncludeWSL bool
	Perf            sysnet.LocalPerfSnapshot
	PerfLoaded      bool
	PerfRefreshing  bool
	LastPerfRefresh time.Time
	KillBusyPID       int
	PortsBatchKilling bool
	SelectedPorts     uistore.SelectionSet
	PortsRunner       uistore.LatestRunner
	PerfRunner        uistore.LatestRunner
	KillRunner        uistore.LatestRunner
	BatchKillRunner   uistore.LatestRunner

	// Tab 3: 可视化 Hosts 方案管理
	HostsLoaded          bool
	HostsLoading         bool
	HostsApplying        bool
	HostsSaving          bool
	HostsPath            string
	HostsSystemRaw       string
	HostsSystemBase      string
	HostsProfiles        []sysnet.HostsProfile
	SelectedProfileID    string
	HostsEditorBuf       *editor.Buffer
	HostsEditorState     *editor.State
	HostsEditorProfileID string
	HostsAddingNew       bool
	HostsNewNameDraft    string
	HostsConflicts       []sysnet.HostsConflict
	HostsDirty           bool
	HostsErr             string
	HostsLastAppliedAt   time.Time
	HostsRunner          uistore.LatestRunner
	HostsApplyRunner     uistore.LatestRunner

	// Tab 4: Windows WinINet 系统代理与高级网络工具箱
	ProxyLoaded     bool
	ProxyLoading    bool
	ProxySaving     bool
	ProxySupported  bool
	ProxyEnabled    bool
	ProxyServer     string
	ProxyOverride   string
	ProxyPAC        string
	ProxyErr        string
	ProxyRunner     uistore.LatestRunner
	ProxySaveRunner uistore.LatestRunner

	DNSDomain  string
	DNSRunning bool
	DNSResults []sysnet.DNSCompareResult
	DNSRunner  uistore.LatestRunner

	TCPingTarget  string
	TCPingRounds  int
	TCPingRunning bool
	TCPingSamples []sysnet.TCPingSample
	TCPingSummary sysnet.TCPingSummary
	TCPingRunner  uistore.LatestRunner

	TLSTarget  string
	TLSRunning bool
	TLSResult  *sysnet.TLSCertInfo
	TLSErr     string
	TLSRunner  uistore.LatestRunner

	AdaptersLoaded      bool
	AdaptersLoading     bool
	AdapterToggleBusy   bool
	Adapters            []sysnet.LocalAdapterInfo
	AdapterFilter       string // all | up | virtual | disabled
	SelectedAdapters    uistore.SelectionSet
	AdaptersRunner      uistore.LatestRunner
	AdapterToggleRunner uistore.LatestRunner

	// 扩展诊断工具箱（ICMP Ping / Traceroute / Port Check / Wake-on-LAN / CIDR 计算器）
	PingTarget  string
	PingCount   int
	PingRunning bool
	PingReplies []sysnet.PingReply
	PingSummary sysnet.PingSummary
	PingErr     string
	PingRunner  uistore.LatestRunner

	TraceTarget  string
	TraceMaxHops int
	TraceRunning bool
	TraceHops    []sysnet.TracerouteHop
	TraceErr     string
	TraceRunner  uistore.LatestRunner

	PortCheckHost    string
	PortCheckSpec    string
	PortCheckRunning bool
	PortCheckResults []sysnet.PortCheckResult
	PortCheckErr     string
	PortCheckRunner  uistore.LatestRunner

	WoLMAC       string
	WoLBroadcast string
	WoLPortTxt   string
	WoLSending   bool
	WoLStatus    string
	WoLErr       string
	WoLRunner    uistore.LatestRunner

	SubnetInput     string
	SubnetLastInput string
	SubnetResult    *sysnet.SubnetInfo
	SubnetErr       string

	// 细粒度子卡片数据修订号（避免单卡片数据或遥测刷新导致无关卡片重建）
	PortsVer     uint64
	HostsVer     uint64
	ProxyVer     uint64
	DNSVer       uint64
	TCPingVer    uint64
	TLSVer       uint64
	AdaptersVer  uint64
	PingVer      uint64
	TraceVer     uint64
	PortCheckVer uint64
	WoLVer       uint64
}

// ensureSysNetUI 惰性初始化并返回模块内部系统网络工具状态
func (m *Module) ensureSysNetUI() *sysNetUIState {
	if m.sysNetUI == nil {
		m.sysNetUI = &sysNetUIState{
			PortFilter:        "all",
			PortsIncludeWSL:   m.cfg().IncludeWSL,
			SelectedProfileID: sysNetHostsSystemBaseID,
			DNSDomain:         "github.com",
			TCPingTarget:      "1.1.1.1:443",
			TCPingRounds:      6,
			TLSTarget:         "api.openai.com:443",
			AdapterFilter:     "all",
			PingTarget:        "1.1.1.1",
			PingCount:         4,
			TraceTarget:       "1.1.1.1",
			TraceMaxHops:      20,
			PortCheckHost:     "127.0.0.1",
			PortCheckSpec:     "22,80,443,3306,5432,6379,8080",
			WoLBroadcast:      "255.255.255.255",
			WoLPortTxt:        "9",
			SubnetInput:       "192.168.1.10/24",
		}
	}
	if m.sysNetUI.PortFilter == "" {
		m.sysNetUI.PortFilter = "all"
	}
	if m.sysNetUI.AdapterFilter == "" {
		m.sysNetUI.AdapterFilter = "all"
	}
	if m.sysNetUI.TCPingRounds <= 0 {
		m.sysNetUI.TCPingRounds = 6
	}
	if m.sysNetUI.PingCount <= 0 {
		m.sysNetUI.PingCount = 4
	}
	if m.sysNetUI.TraceMaxHops <= 0 {
		m.sysNetUI.TraceMaxHops = 20
	}
	if m.sysNetUI.WoLBroadcast == "" {
		m.sysNetUI.WoLBroadcast = "255.255.255.255"
	}
	if m.sysNetUI.WoLPortTxt == "" {
		m.sysNetUI.WoLPortTxt = "9"
	}
	return m.sysNetUI
}

func (m *Module) cancelSysNetRunners() {
	st := m.sysNetUI
	if st == nil {
		return
	}
	st.PortsRunner.Cancel()
	st.PerfRunner.Cancel()
	st.KillRunner.Cancel()
	st.BatchKillRunner.Cancel()
	st.HostsRunner.Cancel()
	st.HostsApplyRunner.Cancel()
	st.ProxyRunner.Cancel()
	st.ProxySaveRunner.Cancel()
	st.DNSRunner.Cancel()
	st.TCPingRunner.Cancel()
	st.TLSRunner.Cancel()
	st.AdaptersRunner.Cancel()
	st.AdapterToggleRunner.Cancel()
	st.PingRunner.Cancel()
	st.TraceRunner.Cancel()
	st.PortCheckRunner.Cancel()
	st.WoLRunner.Cancel()
	st.PortsScanning = false
	st.PortsBatchKilling = false
	st.PerfRefreshing = false
	st.TCPingRunning = false
	st.DNSRunning = false
	st.TLSRunning = false
	st.AdapterToggleBusy = false
	st.PingRunning = false
	st.TraceRunning = false
	st.PortCheckRunning = false
	st.WoLSending = false
}

// --- Tab 2: 端口与开发进程 ---

type sysNetPortsScanResult struct {
	ports    []sysnet.ListeningPort
	portsErr error
	perf     sysnet.LocalPerfSnapshot
	perfOK   bool
}

func (m *Module) ensureSysNetPortsLoaded(force bool) {
	st := m.ensureSysNetUI()
	if m.isDemo() {
		if !st.PortsLoaded || force {
			m.seedDemoSysNetPorts(st)
			if force {
				m.sysnetRev.Bump()
				m.tabRev.Bump()
			}
		}
		return
	}
	if !force && (st.PortsLoaded || st.PortsScanning) {
		return
	}
	includeWSL := st.PortsIncludeWSL
	st.PortsScanning = true
	st.PortsErr = ""
	m.syncTickNeedFlags()
	if force {
		m.sysnetRev.Bump()
	}

	uistore.RunLatest(
		&st.PortsRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetPortsScanResult {
			var (
				wg  sync.WaitGroup
				res sysNetPortsScanResult
			)
			wg.Add(2)
			go func() {
				defer wg.Done()
				res.ports, res.portsErr = sysnet.ScanListeningPorts(ctx, includeWSL)
			}()
			go func() {
				defer wg.Done()
				if perf, err := sysnet.SnapshotDevProcesses(ctx); err == nil {
					res.perf = perf
					res.perfOK = true
				}
			}()
			wg.Wait()
			return res
		},
		func(res sysNetPortsScanResult) {
			cur := m.ensureSysNetUI()
			cur.PortsScanning = false
			cur.PortsLoaded = true
			cur.PortsScannedAt = time.Now()
			if res.portsErr != nil {
				cur.PortsErr = i18n.FormatError(res.portsErr)
			} else {
				cur.PortsErr = ""
				cur.Ports = res.ports
			}
			if res.perfOK {
				cur.Perf = res.perf
				cur.PerfLoaded = true
				cur.LastPerfRefresh = time.Now()
			}
			cur.PortsVer++
			m.syncTickNeedFlags()
			m.sysnetRev.Bump()
			m.tabRev.Bump()
		},
	)
}

type sysNetPerfOutcome struct {
	perf sysnet.LocalPerfSnapshot
	ok   bool
}

func (m *Module) refreshSysNetPerfAsync(now time.Time) {
	st := m.ensureSysNetUI()
	st.PerfRefreshing = true
	st.LastPerfRefresh = now
	m.syncTickNeedFlags()
	uistore.RunLatest(
		&st.PerfRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetPerfOutcome {
			perf, err := sysnet.SnapshotDevProcesses(ctx)
			if err != nil {
				return sysNetPerfOutcome{}
			}
			return sysNetPerfOutcome{perf: perf, ok: true}
		},
		func(out sysNetPerfOutcome) {
			cur := m.ensureSysNetUI()
			cur.PerfRefreshing = false
			if out.ok {
				cur.Perf = out.perf
				cur.PerfLoaded = true
			}
			m.syncTickNeedFlags()
			m.sysnetRev.Bump()
		},
	)
}

func (m *Module) requestKillListeningPort(port sysnet.ListeningPort) {
	st := m.ensureSysNetUI()
	if port.Protected || st.PortsBatchKilling || st.KillBusyPID != 0 {
		uikit.MarkScopedUpdate()
		return
	}
	uikit.MarkScopedUpdate()
	procName := firstNonEmpty(port.ProcessName, fmt.Sprintf("PID %d", port.PID))
	details := fmt.Sprintf("Env: %s\nListen: %s:%d (%s)\nPID: %d\nProcess: %s",
		port.Env, port.Address, port.Port, strings.ToUpper(port.Protocol), port.PID, procName)
	if port.ExePath != "" {
		details += "\nPath: " + port.ExePath
	}
	m.confirm(host.ConfirmSpec{
		Title: i18n.T("t_sysnet_ports_kill_confirm_title"),
		Message: i18n.Tf("t_sysnet_ports_kill_confirm_msg", i18n.Args{
			"port":  port.Port,
			"proto": strings.ToUpper(port.Protocol),
			"name":  procName,
			"pid":   port.PID,
		}),
		Details:      details,
		ConfirmLabel: i18n.T("t_sysnet_ports_kill_confirm_ok"),
		Danger:       true,
		OnConfirm: func() {
			m.killListeningPortAsync(port)
		},
	})
}

func (m *Module) killListeningPortAsync(port sysnet.ListeningPort) {
	st := m.ensureSysNetUI()
	procName := firstNonEmpty(port.ProcessName, fmt.Sprintf("PID %d", port.PID))
	if m.isDemo() {
		next := make([]sysnet.ListeningPort, 0, len(st.Ports))
		for _, item := range st.Ports {
			if item.PID == port.PID && item.Env == port.Env {
				continue
			}
			next = append(next, item)
		}
		st.Ports = next
		st.PortsVer++
		m.sysnetRev.Bump()
		m.tabRev.Bump()
		m.toast(
			i18n.T("t_sysnet_ports_kill_toast_ok"),
			i18n.Tf("t_sysnet_ports_demo_kill_desc", i18n.Args{"name": procName, "pid": port.PID}),
			"success",
		)
		return
	}

	st.KillBusyPID = port.PID
	st.PortsVer++
	m.sysnetRev.Bump()
	uistore.RunLatest(
		&st.KillRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) error {
			return sysnet.KillPortProcessSafe(ctx, port)
		},
		func(err error) {
			cur := m.ensureSysNetUI()
			cur.KillBusyPID = 0
			cur.PortsVer++
			m.sysnetRev.Bump()
			if err != nil {
				m.toast(i18n.T("t_sysnet_ports_kill_toast_fail"), i18n.FormatError(err), "error")
				return
			}
			m.toast(
				i18n.T("t_sysnet_ports_kill_toast_ok"),
				i18n.Tf("t_sysnet_ports_kill_toast_ok_desc", i18n.Args{"name": procName, "pid": port.PID, "port": port.Port}),
				"success",
			)
			m.ensureSysNetPortsLoaded(true)
		},
	)
}

func (m *Module) seedDemoSysNetPorts(st *sysNetUIState) {
	st.PortsLoaded = true
	st.PortsScanning = false
	st.PortsErr = ""
	st.PortsScannedAt = time.Now()
	st.Ports = []sysnet.ListeningPort{
		{Protocol: "tcp", Address: "0.0.0.0", Port: 3000, PID: 18420, ProcessName: "node.exe", ExePath: `C:\Program Files\nodejs\node.exe`, Env: "windows", ExposedPublic: true, State: "LISTENING"},
		{Protocol: "tcp", Address: "127.0.0.1", Port: 5173, PID: 4210, ProcessName: "node", Env: "wsl", Distro: "Ubuntu-24.04", ExposedPublic: false, State: "LISTEN"},
		{Protocol: "tcp", Address: "127.0.0.1", Port: 7890, PID: 9320, ProcessName: "mihomo.exe", ExePath: `C:\Program Files\Mihomo\mihomo.exe`, Env: "windows", ExposedPublic: false, State: "LISTENING"},
		{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 5304, ProcessName: "go", Env: "wsl", Distro: "Ubuntu-24.04", ExposedPublic: true, State: "LISTEN"},
		{Protocol: "tcp", Address: "127.0.0.1", Port: 11434, PID: 11208, ProcessName: "ollama.exe", ExePath: `C:\Users\dev\AppData\Local\Programs\Ollama\ollama.exe`, Env: "windows", ExposedPublic: false, State: "LISTENING"},
		{Protocol: "tcp", Address: "127.0.0.1", Port: 18787, PID: 7710, ProcessName: "agent_deck.exe", Env: "windows", ExposedPublic: false, Protected: true, State: "LISTENING"},
		{Protocol: "tcp6", Address: "::", Port: 445, PID: 4, ProcessName: "System", Env: "windows", ExposedPublic: true, Protected: true, State: "LISTENING"},
	}
	st.PerfLoaded = true
	st.Perf = sysnet.LocalPerfSnapshot{
		CapturedAt:     time.Now(),
		CPUCores:       16,
		CPUPercent:     24.6,
		MemUsedMB:      18432,
		MemTotalMB:     32768,
		MemPercent:     56.2,
		TotalProcesses: 192,
		GPU: sysnet.GPUSnapshot{
			Available:   true,
			Name:        "NVIDIA GeForce RTX 4080",
			UsedMB:      3640,
			TotalMB:     16376,
			UtilPercent: 18,
			TempC:       49,
		},
		DevProcesses: []sysnet.DevProcessStat{
			{Category: "wsl", Name: "vmmemWSL", Count: 1, MemoryMB: 4120, TopPID: 6024},
			{Category: "node", Name: "Node.js", Count: 6, MemoryMB: 1380, TopPID: 18420},
			{Category: "docker", Name: "Docker", Count: 4, MemoryMB: 960, TopPID: 8112},
			{Category: "go", Name: "Go", Count: 3, MemoryMB: 420, TopPID: 14510},
			{Category: "claude", Name: "Claude", Count: 2, MemoryMB: 310, TopPID: 19204},
		},
	}
	st.PortsVer++
}

// --- Tab 3: Hosts 方案管理 ---

type sysNetHostsLoadResult struct {
	hostsPath string
	sysRaw    string
	sysBase   string
	store     sysnet.HostsProfilesStore
	err       error
}

func (m *Module) ensureSysNetHostsLoaded(force bool) {
	st := m.ensureSysNetUI()
	if m.isDemo() {
		if !st.HostsLoaded || force {
			m.seedDemoSysNetHosts(st)
			if force {
				m.sysnetRev.Bump()
				m.tabRev.Bump()
			}
		}
		return
	}
	if !force && (st.HostsLoaded || st.HostsLoading) {
		return
	}
	dataDir := m.dataDir()
	st.HostsLoading = true
	st.HostsErr = ""
	if force {
		m.sysnetRev.Bump()
	}

	uistore.RunLatest(
		&st.HostsRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) sysNetHostsLoadResult {
			hPath, raw, base, rerr := sysnet.ReadSystemHosts()
			store, lerr := sysnet.LoadHostsProfiles(dataDir)
			err := rerr
			if err == nil {
				err = lerr
			}
			return sysNetHostsLoadResult{
				hostsPath: hPath,
				sysRaw:    raw,
				sysBase:   base,
				store:     store,
				err:       err,
			}
		},
		func(res sysNetHostsLoadResult) {
			cur := m.ensureSysNetUI()
			cur.HostsLoading = false
			cur.HostsLoaded = true
			cur.HostsPath = firstNonEmpty(res.hostsPath, sysnet.SystemHostsPath())
			cur.HostsSystemRaw = res.sysRaw
			cur.HostsSystemBase = res.sysBase
			if res.err != nil {
				cur.HostsErr = i18n.FormatError(res.err)
			} else {
				cur.HostsErr = ""
			}
			if len(res.store.Profiles) > 0 || cur.HostsProfiles == nil {
				cur.HostsProfiles = res.store.Profiles
			}
			cur.HostsDirty = false
			if cur.SelectedProfileID == "" || (cur.SelectedProfileID != sysNetHostsSystemBaseID && cur.findHostsProfileIndex(cur.SelectedProfileID) < 0) {
				if len(cur.HostsProfiles) > 0 {
					cur.SelectedProfileID = cur.HostsProfiles[0].ID
				} else {
					cur.SelectedProfileID = sysNetHostsSystemBaseID
				}
			}
			cur.syncHostsEditorToSelected(true)
			cur.recomputeHostsConflicts()
			cur.HostsVer++
			m.sysnetRev.Bump()
			m.tabRev.Bump()
		},
	)
}

func (st *sysNetUIState) findHostsProfileIndex(id string) int {
	for i := range st.HostsProfiles {
		if st.HostsProfiles[i].ID == id {
			return i
		}
	}
	return -1
}

func (st *sysNetUIState) syncHostsEditorBufferBack() {
	if st.HostsEditorBuf == nil || st.HostsEditorProfileID == "" || st.HostsEditorProfileID == sysNetHostsSystemBaseID {
		return
	}
	idx := st.findHostsProfileIndex(st.HostsEditorProfileID)
	if idx < 0 {
		return
	}
	cur := st.HostsEditorBuf.String()
	if cur != st.HostsProfiles[idx].Content {
		st.HostsProfiles[idx].Content = cur
		st.HostsProfiles[idx].UpdatedAt = time.Now().UTC()
		st.HostsDirty = true
		st.recomputeHostsConflicts()
		st.HostsVer++
	}
}

func (st *sysNetUIState) syncHostsEditorToSelected(forceReset bool) {
	if st.SelectedProfileID == sysNetHostsSystemBaseID {
		st.HostsEditorProfileID = sysNetHostsSystemBaseID
		return
	}
	idx := st.findHostsProfileIndex(st.SelectedProfileID)
	if idx < 0 {
		st.SelectedProfileID = sysNetHostsSystemBaseID
		st.HostsEditorProfileID = sysNetHostsSystemBaseID
		return
	}
	if !forceReset && st.HostsEditorProfileID == st.SelectedProfileID && st.HostsEditorState != nil && st.HostsEditorBuf != nil {
		return
	}
	content := st.HostsProfiles[idx].Content
	buf := editor.NewBuffer(content)
	buf.SetLanguage(editor.LanguageForText("hosts.conf", content))
	st.HostsEditorBuf = buf
	st.HostsEditorState = &editor.State{
		Buffer:   buf,
		SoftWrap: true,
	}
	st.HostsEditorProfileID = st.SelectedProfileID
}

func (st *sysNetUIState) recomputeHostsConflicts() {
	st.HostsConflicts = sysnet.DetectHostsConflicts(st.HostsSystemBase, st.HostsProfiles)
}

func (m *Module) selectHostsProfile(id string) {
	st := m.ensureSysNetUI()
	st.syncHostsEditorBufferBack()
	st.SelectedProfileID = id
	st.syncHostsEditorToSelected(true)
	st.HostsVer++
	m.sysnetRev.Bump()
}

func (m *Module) toggleHostsProfileEnabled(id string) {
	st := m.ensureSysNetUI()
	st.syncHostsEditorBufferBack()
	idx := st.findHostsProfileIndex(id)
	if idx < 0 {
		uikit.MarkScopedUpdate()
		return
	}
	st.HostsProfiles[idx].Enabled = !st.HostsProfiles[idx].Enabled
	st.HostsProfiles[idx].UpdatedAt = time.Now().UTC()
	st.HostsDirty = true
	st.recomputeHostsConflicts()
	st.HostsVer++
	m.sysnetRev.Bump()
	m.tabRev.Bump()
	m.saveHostsProfilesAsync(false)
}

func (m *Module) createNewHostsProfile() {
	st := m.ensureSysNetUI()
	name := strings.TrimSpace(st.HostsNewNameDraft)
	if name == "" {
		uikit.MarkScopedUpdate()
		return
	}
	st.syncHostsEditorBufferBack()
	id := fmt.Sprintf("prof_%d", time.Now().UnixMilli())
	prof := sysnet.HostsProfile{
		ID:        id,
		Name:      name,
		Enabled:   true,
		Content:   "# " + name + "\n127.0.0.1 app.local.test\n",
		UpdatedAt: time.Now().UTC(),
	}
	st.HostsProfiles = append(st.HostsProfiles, prof)
	st.HostsAddingNew = false
	st.HostsNewNameDraft = ""
	st.SelectedProfileID = id
	st.HostsDirty = true
	st.syncHostsEditorToSelected(true)
	st.recomputeHostsConflicts()
	st.HostsVer++
	m.sysnetRev.Bump()
	m.tabRev.Bump()
	m.saveHostsProfilesAsync(false)
}

func (m *Module) confirmDeleteHostsProfile(prof sysnet.HostsProfile) {
	uikit.MarkScopedUpdate()
	m.confirm(host.ConfirmSpec{
		Title:        i18n.T("t_sysnet_hosts_delete_title"),
		Message:      i18n.Tf("t_sysnet_hosts_delete_msg", i18n.Args{"name": prof.Name}),
		ConfirmLabel: i18n.T("t_sysnet_hosts_btn_delete"),
		Danger:       true,
		OnConfirm: func() {
			st := m.ensureSysNetUI()
			st.syncHostsEditorBufferBack()
			idx := st.findHostsProfileIndex(prof.ID)
			if idx < 0 {
				return
			}
			st.HostsProfiles = append(st.HostsProfiles[:idx], st.HostsProfiles[idx+1:]...)
			if st.SelectedProfileID == prof.ID {
				if len(st.HostsProfiles) > 0 {
					st.SelectedProfileID = st.HostsProfiles[0].ID
				} else {
					st.SelectedProfileID = sysNetHostsSystemBaseID
				}
			}
			st.HostsDirty = true
			st.syncHostsEditorToSelected(true)
			st.recomputeHostsConflicts()
			st.HostsVer++
			m.sysnetRev.Bump()
			m.tabRev.Bump()
			m.saveHostsProfilesAsync(false)
		},
	})
}

func (m *Module) saveHostsProfilesAsync(notify bool) {
	st := m.ensureSysNetUI()
	st.syncHostsEditorBufferBack()
	if m.isDemo() {
		st.HostsDirty = false
		st.HostsVer++
		m.sysnetRev.Bump()
		if notify {
			m.toast(i18n.T("t_sysnet_hosts_toast_saved"), "", "success")
		}
		return
	}
	dataDir := m.dataDir()
	profsSnap := append([]sysnet.HostsProfile(nil), st.HostsProfiles...)
	st.HostsSaving = true
	st.HostsVer++
	m.sysnetRev.Bump()
	go func() {
		err := sysnet.SaveHostsProfiles(dataDir, sysnet.HostsProfilesStore{
			Version:  1,
			Profiles: profsSnap,
		})
		m.updateUI(func() {
			cur := m.ensureSysNetUI()
			cur.HostsSaving = false
			cur.HostsVer++
			if err != nil {
				cur.HostsErr = i18n.FormatError(err)
				m.sysnetRev.Bump()
				if notify {
					m.toast(i18n.T("t_sysnet_hosts_toast_save_fail"), i18n.FormatError(err), "error")
				}
				return
			}
			cur.HostsDirty = false
			cur.HostsErr = ""
			m.sysnetRev.Bump()
			if notify {
				m.toast(i18n.T("t_sysnet_hosts_toast_saved"), "", "success")
			}
		})
	}()
}

type sysNetHostsApplyOutcome struct {
	res    sysnet.HostsApplyResult
	raw    string
	base   string
	record *appcfg.ChangeRecord
	err    error
}

func (m *Module) applyHostsToSystemAsync() {
	st := m.ensureSysNetUI()
	st.syncHostsEditorBufferBack()
	if st.HostsApplying {
		uikit.MarkScopedUpdate()
		return
	}
	if m.isDemo() {
		merged, lines := sysnet.MergeHostsContent(st.HostsSystemBase, st.HostsProfiles, runtime.GOOS == "windows")
		st.HostsSystemRaw = merged
		st.HostsDirty = false
		st.HostsLastAppliedAt = time.Now()
		st.HostsVer++
		m.sysnetRev.Bump()
		m.toast(
			i18n.T("t_sysnet_hosts_toast_applied"),
			i18n.Tf("t_sysnet_hosts_toast_demo_applied", i18n.Args{"lines": lines}),
			"success",
		)
		return
	}

	profsSnap := append([]sysnet.HostsProfile(nil), st.HostsProfiles...)
	dataDir := m.dataDir()
	snapDir := m.snapDir()
	maxSnaps := m.cfg().EffectiveMaxSnapshots()
	beforeRaw := st.HostsSystemRaw
	actionTitle := i18n.T("t_sysnet_hosts_changelog_action")
	st.HostsApplying = true
	st.HostsErr = ""
	st.HostsVer++
	m.sysnetRev.Bump()

	uistore.RunLatest(
		&st.HostsApplyRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetHostsApplyOutcome {
			_ = sysnet.SaveHostsProfiles(dataDir, sysnet.HostsProfilesStore{
				Version:  1,
				Profiles: profsSnap,
			})
			res, err := sysnet.ApplySystemHosts(ctx, snapDir, maxSnaps, profsSnap)
			if err != nil {
				return sysNetHostsApplyOutcome{res: res, err: err}
			}
			_, afterRaw, afterBase, _ := sysnet.ReadSystemHosts()
			diffText, add, del := appcfg.BuildCompactDiff(beforeRaw, afterRaw, 60)
			rec, rerr := appcfg.AppendChangeLog(dataDir, appcfg.ChangeRecord{
				Category:     "config",
				Action:       actionTitle,
				ActionCode:   "hosts_apply",
				AgentID:      "sysnet_hosts",
				AgentName:    "System Hosts",
				EnvID:        "windows",
				EnvLabel:     "Windows",
				TargetPath:   res.HostsPath,
				SnapshotPath: res.SnapshotPath,
				Summary:      i18n.Tf("t_sysnet_hosts_changelog_summary", i18n.Args{"lines": res.ActiveLines}),
				AddedLines:   add,
				RemovedLines: del,
				DiffPreview:  diffText,
				CanRollback:  res.SnapshotPath != "",
			})
			var savedRec *appcfg.ChangeRecord
			if rerr == nil {
				savedRec = &rec
			}
			return sysNetHostsApplyOutcome{
				res:    res,
				raw:    afterRaw,
				base:   afterBase,
				record: savedRec,
			}
		},
		func(out sysNetHostsApplyOutcome) {
			cur := m.ensureSysNetUI()
			cur.HostsApplying = false
			cur.HostsVer++
			if out.err != nil {
				cur.HostsErr = i18n.FormatError(out.err)
				m.sysnetRev.Bump()
				m.toast(i18n.T("t_sysnet_hosts_toast_apply_fail"), i18n.FormatError(out.err), "error")
				return
			}
			cur.HostsErr = ""
			cur.HostsDirty = false
			cur.HostsSystemRaw = out.raw
			cur.HostsSystemBase = out.base
			cur.HostsLastAppliedAt = time.Now()
			cur.recomputeHostsConflicts()
			m.sysnetRev.Bump()
			m.tabRev.Bump()
			if out.record != nil && m.host != nil {
				m.host.RecordChange(*out.record)
			}
			descKey := "t_sysnet_hosts_toast_applied_noflush"
			if out.res.DNSFlushed {
				descKey = "t_sysnet_hosts_toast_applied_desc"
			}
			m.toast(
				i18n.T("t_sysnet_hosts_toast_applied"),
				i18n.Tf(descKey, i18n.Args{"lines": out.res.ActiveLines}),
				"success",
			)
		},
	)
}

func (m *Module) flushSystemDNSAsync() {
	if m.isDemo() {
		m.toast(i18n.T("t_sysnet_hosts_toast_dns_flushed"), "", "success")
		uikit.MarkScopedUpdate()
		return
	}
	uikit.MarkScopedUpdate()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		err := sysnet.FlushDNS(ctx)
		cancel()
		m.updateUI(func() {
			uikit.MarkScopedUpdate()
			if err != nil {
				m.toast(i18n.T("t_sysnet_hosts_toast_dns_fail"), i18n.FormatError(err), "error")
				return
			}
			m.toast(i18n.T("t_sysnet_hosts_toast_dns_flushed"), "", "success")
		})
	}()
}

func (m *Module) seedDemoSysNetHosts(st *sysNetUIState) {
	st.HostsLoaded = true
	st.HostsLoading = false
	st.HostsPath = `C:\Windows\System32\drivers\etc\hosts`
	st.HostsSystemBase = "# Copyright (c) Microsoft Corp.\n127.0.0.1 localhost\n::1 localhost\n10.10.0.8 git.corp.internal\n"
	st.HostsProfiles = []sysnet.HostsProfile{
		{
			ID:      "local_dev",
			Name:    "Local Microservices",
			Enabled: true,
			Content: "# Local workspace services\n127.0.0.1 api.dev.local web.dev.local\n127.0.0.1 gateway.dev.local\n",
		},
		{
			ID:      "staging_env",
			Name:    "Staging Override",
			Enabled: true,
			Content: "# Staging environment override (triggers sample conflict)\n192.168.10.42 api.dev.local\n192.168.10.43 db.staging.local\n",
		},
		{
			ID:      "github_accel",
			Name:    "GitHub Direct",
			Enabled: false,
			Content: "# Optional GitHub CDN pinning\n140.82.114.4 github.com\n185.199.108.133 raw.githubusercontent.com\n",
		},
	}
	merged, _ := sysnet.MergeHostsContent(st.HostsSystemBase, st.HostsProfiles, true)
	st.HostsSystemRaw = merged
	st.SelectedProfileID = "local_dev"
	st.HostsDirty = false
	st.syncHostsEditorToSelected(true)
	st.recomputeHostsConflicts()
	st.HostsVer++
}

// --- Tab 4: 系统代理与高级网络工具箱 ---

type sysNetProxyReadOutcome struct {
	cfg sysnet.SystemProxyConfig
	err error
}

type sysNetAdaptersOutcome struct {
	list []sysnet.LocalAdapterInfo
	err  error
}

func (m *Module) ensureSysNetToolsLoaded(force bool) {
	st := m.ensureSysNetUI()
	if m.isDemo() {
		if !st.ProxyLoaded || !st.AdaptersLoaded || force {
			m.seedDemoSysNetTools(st)
			if force {
				m.sysnetRev.Bump()
			}
		}
		return
	}
	if force || (!st.ProxyLoaded && !st.ProxyLoading) {
		m.loadSystemProxyAsyncInternal(force)
	}
	if force || (!st.AdaptersLoaded && !st.AdaptersLoading) {
		m.loadLocalAdaptersAsyncInternal(force)
	}
}

func (m *Module) loadSystemProxyAsync() {
	m.loadSystemProxyAsyncInternal(true)
}

func (m *Module) loadSystemProxyAsyncInternal(bumpSync bool) {
	st := m.ensureSysNetUI()
	if m.isDemo() {
		m.seedDemoSysNetTools(st)
		if bumpSync {
			m.sysnetRev.Bump()
		}
		return
	}
	st.ProxyLoading = true
	st.ProxyErr = ""
	if bumpSync {
		st.ProxyVer++
		m.sysnetRev.Bump()
	}
	uistore.RunLatest(
		&st.ProxyRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) sysNetProxyReadOutcome {
			cfg, err := sysnet.ReadSystemProxy()
			return sysNetProxyReadOutcome{cfg: cfg, err: err}
		},
		func(out sysNetProxyReadOutcome) {
			cur := m.ensureSysNetUI()
			cur.ProxyLoading = false
			cur.ProxyLoaded = true
			cur.ProxySupported = out.cfg.Supported
			cur.ProxyVer++
			if out.err != nil {
				cur.ProxyErr = i18n.FormatError(out.err)
				m.sysnetRev.Bump()
				return
			}
			cur.ProxyErr = ""
			cur.ProxyEnabled = out.cfg.Enabled
			cur.ProxyServer = out.cfg.Server
			cur.ProxyOverride = out.cfg.Override
			cur.ProxyPAC = out.cfg.AutoConfigURL
			m.sysnetRev.Bump()
		},
	)
}

func (m *Module) applySystemProxyAsync() {
	st := m.ensureSysNetUI()
	cfg := sysnet.SystemProxyConfig{
		Supported:     st.ProxySupported,
		Enabled:       st.ProxyEnabled,
		Server:        strings.TrimSpace(st.ProxyServer),
		Override:      strings.TrimSpace(st.ProxyOverride),
		AutoConfigURL: strings.TrimSpace(st.ProxyPAC),
	}
	if cfg.Enabled && cfg.Server == "" {
		st.ProxyErr = i18n.T("t_sysnet_err_proxy_server_empty")
		st.ProxyVer++
		m.sysnetRev.Bump()
		return
	}
	st.ProxyErr = ""
	if m.isDemo() {
		st.ProxyVer++
		m.sysnetRev.Bump()
		if cfg.Enabled {
			m.toast(i18n.T("t_sysnet_proxy_toast_applied"), cfg.Server, "success")
		} else {
			m.toast(i18n.T("t_sysnet_proxy_toast_disabled"), "", "info")
		}
		return
	}
	st.ProxySaving = true
	st.ProxyVer++
	m.sysnetRev.Bump()
	uistore.RunLatest(
		&st.ProxySaveRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) error {
			return sysnet.WriteSystemProxy(cfg)
		},
		func(err error) {
			cur := m.ensureSysNetUI()
			cur.ProxySaving = false
			cur.ProxyVer++
			if err != nil {
				cur.ProxyErr = i18n.FormatError(err)
				m.sysnetRev.Bump()
				m.toast(i18n.T("t_sysnet_proxy_toast_fail"), i18n.FormatError(err), "error")
				return
			}
			cur.ProxyErr = ""
			m.sysnetRev.Bump()
			if cfg.Enabled {
				m.toast(i18n.T("t_sysnet_proxy_toast_applied"), cfg.Server, "success")
			} else {
				m.toast(i18n.T("t_sysnet_proxy_toast_disabled"), "", "info")
			}
		},
	)
}

func (m *Module) runDNSCompareAsync() {
	st := m.ensureSysNetUI()
	domain := strings.TrimSpace(st.DNSDomain)
	if domain == "" {
		uikit.MarkScopedUpdate()
		return
	}
	if m.isDemo() {
		clean := sysnet.CleanDomainInput(domain)
		demo := []sysnet.DNSCompareResult{
			{ServerID: "system", ServerName: "System DNS", Domain: clean, IPs: []string{"198.18.0.14"}, LatencyMs: 4},
			{ServerID: "alidns", ServerName: "Alibaba DNS", ServerAddr: "223.5.5.5:53", Domain: clean, IPs: []string{"20.205.243.166"}, LatencyMs: 18},
			{ServerID: "cloudflare", ServerName: "Cloudflare DNS", ServerAddr: "1.1.1.1:53", Domain: clean, IPs: []string{"20.205.243.166"}, LatencyMs: 36},
			{ServerID: "google", ServerName: "Google DNS", ServerAddr: "8.8.8.8:53", Domain: clean, IPs: []string{"20.205.243.166"}, LatencyMs: 44},
		}
		sysnet.AnalyzeDNSDivergence(demo)
		st.DNSResults = demo
		st.DNSVer++
		m.sysnetRev.Bump()
		return
	}
	st.DNSRunning = true
	st.DNSVer++
	m.sysnetRev.Bump()
	uistore.RunLatest(
		&st.DNSRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) []sysnet.DNSCompareResult {
			return sysnet.CompareDNSServers(ctx, domain)
		},
		func(results []sysnet.DNSCompareResult) {
			cur := m.ensureSysNetUI()
			cur.DNSRunning = false
			cur.DNSResults = results
			cur.DNSVer++
			m.sysnetRev.Bump()
		},
	)
}

func (m *Module) startTCPingAsync() {
	st := m.ensureSysNetUI()
	target := strings.TrimSpace(st.TCPingTarget)
	if target == "" {
		uikit.MarkScopedUpdate()
		return
	}
	rounds := st.TCPingRounds
	if rounds <= 0 {
		rounds = 6
	}
	if m.isDemo() {
		now := time.Now()
		samples := []sysnet.TCPingSample{
			{Seq: 1, Target: target, Resolved: "1.1.1.1:443", Reachable: true, LatencyMs: 24.2, At: now},
			{Seq: 2, Target: target, Resolved: "1.1.1.1:443", Reachable: true, LatencyMs: 21.8, At: now},
			{Seq: 3, Target: target, Resolved: "1.1.1.1:443", Reachable: true, LatencyMs: 23.1, At: now},
			{Seq: 4, Target: target, Resolved: "1.1.1.1:443", Reachable: true, LatencyMs: 26.5, At: now},
		}
		st.TCPingSamples = samples
		st.TCPingSummary = sysnet.SummarizeTCPing(samples)
		st.TCPingRunning = false
		st.TCPingVer++
		m.sysnetRev.Bump()
		return
	}

	st.TCPingSamples = nil
	st.TCPingSummary = sysnet.TCPingSummary{}
	st.TCPingRunning = true
	st.TCPingVer++
	m.syncTickNeedFlags()
	m.sysnetRev.Bump()
	ctx, seq := st.TCPingRunner.Begin(context.Background())

	go func() {
		samples := make([]sysnet.TCPingSample, 0, rounds)
	loop:
		for i := 1; i <= rounds; i++ {
			if ctx.Err() != nil || !st.TCPingRunner.IsCurrent(seq) {
				break
			}
			s := sysnet.RunTCPingSample(ctx, target)
			s.Seq = i
			samples = append(samples, s)
			snapSamples := append([]sysnet.TCPingSample(nil), samples...)
			snapSum := sysnet.SummarizeTCPing(snapSamples)
			m.updateUI(func() {
				cur := m.ensureSysNetUI()
				if !cur.TCPingRunner.IsCurrent(seq) {
					uikit.MarkScopedUpdate()
					return
				}
				cur.TCPingSamples = snapSamples
				cur.TCPingSummary = snapSum
				cur.TCPingVer++
				m.sysnetRev.Bump()
			})
			if i < rounds {
				select {
				case <-ctx.Done():
					break loop
				case <-time.After(450 * time.Millisecond):
				}
			}
		}
		m.updateUI(func() {
			cur := m.ensureSysNetUI()
			if cur.TCPingRunner.Finish(seq) {
				cur.TCPingRunning = false
				cur.TCPingVer++
				m.syncTickNeedFlags()
				m.sysnetRev.Bump()
			} else {
				uikit.MarkScopedUpdate()
			}
		})
	}()
}

func (m *Module) stopTCPing() {
	st := m.ensureSysNetUI()
	st.TCPingRunner.Cancel()
	st.TCPingRunning = false
	st.TCPingVer++
	m.syncTickNeedFlags()
	m.sysnetRev.Bump()
}

type sysNetTLSInspectOutcome struct {
	info sysnet.TLSCertInfo
	err  error
}

func (m *Module) inspectTLSCertAsync() {
	st := m.ensureSysNetUI()
	target := strings.TrimSpace(st.TLSTarget)
	if target == "" {
		uikit.MarkScopedUpdate()
		return
	}
	if m.isDemo() {
		now := time.Now()
		res := sysnet.TLSCertInfo{
			Target:        target,
			ServerName:    "api.openai.com",
			ResolvedIP:    "104.18.7.192:443",
			TLSVersion:    "TLS 1.3",
			CipherSuite:   "TLS_AES_128_GCM_SHA256",
			Subject:       "api.openai.com",
			Issuer:        "WE1 (Google Trust Services)",
			SANs:          []string{"api.openai.com", "*.api.openai.com"},
			NotBefore:     now.AddDate(0, -1, 0),
			NotAfter:      now.AddDate(0, 2, 18),
			DaysRemaining: 78,
			Verified:      true,
			Fingerprint:   "4A:9C:1E:7F:22:0B:83:D1:55:F0:6C:9A:E4:11:2B:89:3D:77:01:AA:BC:12:44:6E:99:0F:71:2C:5E:8A:31:0D",
			HandshakeMs:   62,
			Chain: []sysnet.TLSCertChainEntry{
				{Subject: "api.openai.com", Issuer: "WE1 (Google Trust Services)", NotBefore: now.AddDate(0, -1, 0), NotAfter: now.AddDate(0, 2, 18), IsCA: false},
				{Subject: "WE1 (Google Trust Services)", Issuer: "GTS Root R4", NotBefore: now.AddDate(-2, 0, 0), NotAfter: now.AddDate(3, 0, 0), IsCA: true},
			},
		}
		st.TLSResult = &res
		st.TLSErr = ""
		st.TLSVer++
		m.sysnetRev.Bump()
		return
	}

	st.TLSRunning = true
	st.TLSErr = ""
	st.TLSVer++
	m.sysnetRev.Bump()
	uistore.RunLatest(
		&st.TLSRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetTLSInspectOutcome {
			info, err := sysnet.InspectTLSCert(ctx, target)
			return sysNetTLSInspectOutcome{info: info, err: err}
		},
		func(out sysNetTLSInspectOutcome) {
			cur := m.ensureSysNetUI()
			cur.TLSRunning = false
			cur.TLSVer++
			if out.err != nil {
				cur.TLSErr = i18n.FormatError(out.err)
				cur.TLSResult = nil
				m.sysnetRev.Bump()
				return
			}
			cur.TLSErr = ""
			cp := out.info
			cur.TLSResult = &cp
			m.sysnetRev.Bump()
		},
	)
}

func (m *Module) loadLocalAdaptersAsync() {
	m.loadLocalAdaptersAsyncInternal(true)
}

func (m *Module) loadLocalAdaptersAsyncInternal(bumpSync bool) {
	st := m.ensureSysNetUI()
	if m.isDemo() {
		m.seedDemoSysNetTools(st)
		if bumpSync {
			m.sysnetRev.Bump()
		}
		return
	}
	st.AdaptersLoading = true
	if bumpSync {
		st.AdaptersVer++
		m.sysnetRev.Bump()
	}
	uistore.RunLatest(
		&st.AdaptersRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) sysNetAdaptersOutcome {
			list, err := sysnet.ListLocalAdapters()
			return sysNetAdaptersOutcome{list: list, err: err}
		},
		func(out sysNetAdaptersOutcome) {
			cur := m.ensureSysNetUI()
			cur.AdaptersLoading = false
			cur.AdaptersLoaded = true
			if out.err == nil {
				cur.Adapters = out.list
			}
			cur.AdaptersVer++
			m.sysnetRev.Bump()
		},
	)
}

func (m *Module) seedDemoSysNetTools(st *sysNetUIState) {
	st.ProxyLoaded = true
	st.ProxyLoading = false
	st.ProxySupported = true
	st.ProxyEnabled = true
	st.ProxyServer = "127.0.0.1:7890"
	st.ProxyOverride = sysnet.DefaultSystemProxyOverride
	st.ProxyPAC = ""
	st.ProxyErr = ""

	if len(st.DNSResults) == 0 {
		demoDNS := []sysnet.DNSCompareResult{
			{ServerID: "system", ServerName: "System DNS", Domain: "github.com", IPs: []string{"198.18.0.14"}, LatencyMs: 3},
			{ServerID: "alidns", ServerName: "Alibaba DNS", ServerAddr: "223.5.5.5:53", Domain: "github.com", IPs: []string{"20.205.243.166"}, LatencyMs: 19},
			{ServerID: "cloudflare", ServerName: "Cloudflare DNS", ServerAddr: "1.1.1.1:53", Domain: "github.com", IPs: []string{"20.205.243.166"}, LatencyMs: 34},
			{ServerID: "google", ServerName: "Google DNS", ServerAddr: "8.8.8.8:53", Domain: "github.com", IPs: []string{"20.205.243.166"}, LatencyMs: 41},
		}
		sysnet.AnalyzeDNSDivergence(demoDNS)
		st.DNSResults = demoDNS
	}

	st.AdaptersLoaded = true
	st.AdaptersLoading = false
	st.Adapters = []sysnet.LocalAdapterInfo{
		{Index: 1, Name: "Ethernet", InterfaceDesc: "Intel(R) Ethernet Controller I225-V", Kind: sysnet.AdapterPhysical, KindTag: "Ethernet", MAC: "A8:A1:59:2C:10:8F", MTU: 1500, Up: true, Running: true, CanToggle: true, IPv4Addrs: []string{"192.168.1.108/24"}, IPv6Addrs: []string{"fe80::21a9:10ff:fe88:12c/64"}},
		{Index: 2, Name: "Wi-Fi", InterfaceDesc: "Intel(R) Wi-Fi 6E AX211 160MHz", Kind: sysnet.AdapterPhysical, KindTag: "Wi-Fi", MAC: "D4:3B:04:91:22:7C", MTU: 1500, Up: false, Running: false, AdminDisabled: true, CanToggle: true},
		{Index: 3, Name: "Mihomo", InterfaceDesc: "Wintun Userspace Tunnel", Kind: sysnet.AdapterProxyTUN, KindTag: "Clash / Mihomo TUN", MTU: 9000, Up: true, Running: true, CanToggle: true, IPv4Addrs: []string{"198.18.0.1/30"}},
		{Index: 4, Name: "Tailscale", InterfaceDesc: "Tailscale Tunnel", Kind: sysnet.AdapterVPN, KindTag: "Tailscale", MTU: 1280, Up: true, Running: true, CanToggle: true, IPv4Addrs: []string{"100.88.42.19/32"}},
		{Index: 5, Name: "vEthernet (WSL (Hyper-V firewall))", InterfaceDesc: "Hyper-V Virtual Ethernet Adapter", Kind: sysnet.AdapterWSLHyperV, KindTag: "WSL2 / Hyper-V", MAC: "00:15:5D:32:7A:01", MTU: 1500, Up: true, Running: true, CanToggle: true, IPv4Addrs: []string{"172.24.160.1/20"}},
		{Index: 6, Name: "docker0", Kind: sysnet.AdapterDocker, KindTag: "Docker", MAC: "02:42:AC:11:00:01", MTU: 1500, Up: true, Running: true, CanToggle: true, IPv4Addrs: []string{"172.17.0.1/16"}},
		{Index: 7, Name: "Loopback Pseudo-Interface 1", Kind: sysnet.AdapterLoopback, KindTag: "Loopback", MTU: 65536, Up: true, Running: true, CanToggle: false, IPv4Addrs: []string{"127.0.0.1/8"}, IPv6Addrs: []string{"::1/128"}},
	}
	st.ProxyVer++
	st.DNSVer++
	st.AdaptersVer++
}

func formatMemoryMB(mb float64) string {
	if mb >= 1024 {
		return fmt.Sprintf("%.1f GB", mb/1024.0)
	}
	return fmt.Sprintf("%.0f MB", mb)
}
