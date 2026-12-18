package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent_deck/internal/core/host"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	netcheck "agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestIPAuditStopAfterCurrentExitTakesOver(t *testing.T) {
	m, h := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	st := m.ensureIPAuditUI()
	st.Results = []netcheck.IPAuditResult{
		{Input: netcheck.IPAuditInput{ID: "current-exit", Kind: netcheck.IPAuditKindCurrentExit}, Status: netcheck.CNSendUnverified, ResolvedIP: "8.8.8.8", YouTubeRegionCode: "CN", Sources: []netcheck.GeoSourceVerdict{{Source: "youtube", CountryCode: "CN"}}, LatencyMs: 15},
		{Input: netcheck.IPAuditInput{ID: "other", Kind: netcheck.IPAuditKindDomain, Target: "other.test"}, Status: netcheck.CNSendClean, ResolvedIP: "8.8.4.4", ConsensusCountry: "US", LatencyMs: 42},
	}
	m.ipAuditSingleRunner = func(_ context.Context, in netcheck.IPAuditInput, _ netcheck.IPAuditOptions) netcheck.IPAuditResult {
		return netcheck.IPAuditResult{Input: in, Status: netcheck.CNSendClean, ResolvedIP: "1.1.1.1"}
	}
	m.ipAuditBatchRunner = func(_ context.Context, inputs []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, _ func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		return []netcheck.IPAuditResult{{Input: inputs[0], Status: netcheck.CNSendClean, ResolvedIP: "9.9.9.9"}}
	}
	m.RetestSingleIPAuditAsync("other")
	m.RetryFailedIPAuditsAsync()
	if len(st.BatchRowIDs) != 1 || !st.BatchRowIDs["current-exit"] {
		t.Fatal("retry must only own current exit")
	}
	if stale := netcheck.FormatIPAuditReport(st.Results, false); strings.Contains(stale, "8.8.") || strings.Contains(stale, "youtube=CN") || strings.Contains(stale, "42ms") || strings.Contains(stale, "region=US") {
		t.Fatalf("stale evidence during retest: %s", stale)
	}
	m.StartCurrentExitIPAuditAsync()
	m.StopBatchIPAudit()
	for _, r := range st.Results {
		if r.Status != netcheck.CNSendRunning {
			t.Fatalf("batch stop canceled independent task: %+v", r)
		}
	}
	for i := 0; i < 3; i++ {
		applyMapUpdate(t, h)
	}
	if st.hasActiveSingles() || st.Running || m.NeedsUITick(time.Now(), 0) {
		t.Fatal("UI remained active after all completions")
	}
	for _, r := range st.Results {
		if r.ResolvedIP != "1.1.1.1" || r.Status != netcheck.CNSendClean {
			t.Fatalf("stale batch overwrote newer run: %+v", r)
		}
	}
}

func TestIPAuditStopClearsPreviousEvidence(t *testing.T) {
	m, h := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	st := m.ensureIPAuditUI()
	st.Results = []netcheck.IPAuditResult{{
		Input: netcheck.IPAuditInput{ID: "current-exit", Kind: netcheck.IPAuditKindCurrentExit}, Status: netcheck.CNSendUnverified, ResolvedIP: "8.8.8.8", YouTubeRegionCode: "CN", ExitSplit: true, LatencyMs: 15,
	}}
	m.ipAuditBatchRunner = func(_ context.Context, inputs []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, _ func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		return []netcheck.IPAuditResult{{Input: inputs[0], Status: netcheck.CNSendClean, ResolvedIP: "9.9.9.9"}}
	}
	m.RetryFailedIPAuditsAsync()
	m.StopBatchIPAudit()
	applyMapUpdate(t, h)
	row := st.Results[0]
	if row.Status != netcheck.CNSendUnverified || row.ReasonCode != "canceled" || row.ResolvedIP != "" || row.YouTubeRegionCode != "" || row.LatencyMs != 0 || row.ExitSplit || !row.LiveMode {
		t.Fatalf("canceled row retained stale evidence: %+v", row)
	}
}

func TestIPAuditAutoProxyObservationOrderAndIdentity(t *testing.T) {
	m, _ := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	m.netMode = netcheck.ProxyAuto
	const raw = "http://user:Secret@proxy.test:8080"
	orig := netcheck.NewAutoProxySnapshot(raw, "env", "", "", nil)
	m.applyAutoProxy(autoProxyObservation{seq: 1, route: orig})
	first := m.currentProxyContextKey()
	if strings.Contains(first, "Secret") || strings.Contains(m.currentExitDisplayTarget(), "Secret") {
		t.Error("raw credentials in proxy context")
	}
	m.netReport.EffectiveProxy = "http://other.test:3128"
	if m.currentProxyContextKey() != first {
		t.Error("report changed live proxy context")
	}
	for i, proxy := range []*netcheck.AutoProxySnapshot{
		netcheck.NewAutoProxySnapshot("http://user:Changed@proxy.test:8080", "env", "", "", nil),
		netcheck.NewAutoProxySnapshot(raw, "env", "www.google.com", "", nil),
		netcheck.NewAutoProxySnapshot(raw, "env", "", "*.youtube.com", nil),
	} {
		m.netReport.Mode = m.netMode
		m.netReport.ExitIP.GlobalIP = "1.1.1.1"
		m.netExitKey = m.currentProxyContextKey()
		m.applyAutoProxy(autoProxyObservation{seq: uint64(i + 2), route: proxy})
		m.applyAutoProxy(autoProxyObservation{seq: 1, route: orig})
		if m.autoProxyKey != proxy.Key() || m.currentProxyContextKey() == first || m.netReportMatchesCurrentProxy() || m.netReport.ExitIP.GlobalIP != "" {
			t.Fatalf("stale or equivalent context at %d", i)
		}
	}
}

func TestIPAuditAutoProxyChangesDuringBatch(t *testing.T) {
	m, h := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	m.netMode = netcheck.ProxyAuto
	var changed atomic.Bool
	m.autoProxyResolver = func() (string, string, string, string, error) {
		if changed.Load() {
			return "http://u:New@proxy.test:8080", "env", "", "", nil
		}
		return "http://u:Old@proxy.test:8080", "env", "", "", nil
	}
	m.ipAuditBatchRunner = func(_ context.Context, in []netcheck.IPAuditInput, o netcheck.IPAuditOptions, emit func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		if o.AutoProxy == nil || o.AutoProxy.Display() != "http://proxy.test:8080" {
			t.Error("batch missing pinned proxy")
		}
		out := make([]netcheck.IPAuditResult, len(in))
		for i, input := range in {
			out[i] = netcheck.IPAuditResult{Input: input, Status: netcheck.CNSendClean, ResolvedIP: "1.1.1.1", ConsensusCountry: "US", LatencyMs: 10}
		}
		emit(netcheck.IPAuditProgress{Done: 2, Total: 2, Latest: out[1]})
		emit(netcheck.IPAuditProgress{Done: 1, Total: 2, Latest: out[0]})
		changed.Store(true)
		return out
	}
	st := m.ensureIPAuditUI()
	st.RawInput = "a.test\nb.test"
	m.StartBatchIPAuditAsync()
	applyMapUpdate(t, h)
	applyMapUpdate(t, h)
	if st.Done != 2 || st.CurrentTarget != "b.test" {
		t.Fatal("out of order completion rolled back progress")
	}
	applyMapUpdate(t, h)
	if st.Running || st.hasActiveSingles() || m.NeedsUITick(time.Now(), 0) {
		t.Fatal("stale batch kept UI busy")
	}
	for _, row := range st.Results {
		if row.Status != netcheck.CNSendUnverified || row.ResolvedIP != "" || row.ReasonCode != "canceled" {
			t.Fatalf("completed row from old context: %+v", row)
		}
	}
}

func TestIPAuditExitCardRejectsStaleCompletionAndImport(t *testing.T) {
	m, h := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	m.netMode = netcheck.ProxyAuto
	var route atomic.Int32
	m.autoProxyResolver = func() (string, string, string, string, error) {
		if route.Load() == 0 {
			return "http://proxy.test:8080", "env", "", "", nil
		}
		return "http://proxy.test:8080", "env", "google.com", "", nil
	}
	m.refreshAutoProxySnapshot()
	ms := m.ensureRouteMapUI()
	ms.ExitAuditProxyKey = m.currentProxyContextKey()
	ms.ExitAuditLoaded = true
	ms.ExitAudit.GlobalExit.IP = "8.8.8.8"
	st := m.ensureIPAuditUI()
	st.ImportedInput, st.RawInput = "8.8.8.8", "8.8.8.8"
	m.ipAuditBatchRunner = func(context.Context, []netcheck.IPAuditInput, netcheck.IPAuditOptions, func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		t.Error("stale exit was imported")
		return nil
	}
	route.Store(1)
	m.openExitIPAudit()
	if st.RawInput != "" || len(st.Results) != 0 || st.Running {
		t.Fatal("stale exit remained visible")
	}
	m.exitAuditRunner = func(_ context.Context, o netcheck.ExitAuditOptions, _ *netcheck.GeoResolver) netcheck.ExitAuditReport {
		if o.AutoProxy == nil {
			t.Error("exit audit missing pinned proxy")
		}
		route.Store(0)
		return netcheck.ExitAuditReport{ProxyMode: netcheck.ProxyAuto, GlobalExit: netcheck.GeoPoint{IP: "9.9.9.9"}}
	}
	m.RefreshExitAuditAsync()
	applyMapUpdate(t, h)
	if ms.ExitAuditLoaded || ms.ExitAuditRunning || ms.ExitAudit.GlobalExit.IP != "" || m.NeedsUITick(time.Now(), 0) {
		t.Fatal("stale exit card committed or stuck running")
	}
}

func TestIPAuditPrivacyChangeAndManualDraft(t *testing.T) {
	m, h := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	h.cfg.PrivacyMask = false
	m.ipAuditBatchRunner = func(_ context.Context, in []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, _ func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		return []netcheck.IPAuditResult{{Input: in[0], Status: netcheck.CNSendClean, ResolvedIP: in[0].Target}}
	}
	m.JumpToIPAudit("1.1.1.1")
	applyMapUpdate(t, h)
	st := m.ensureIPAuditUI()
	if st.RawInput != "1.1.1.1" {
		t.Fatal("expected automated input")
	}
	h.cfg.PrivacyMask = true
	uistore.Publish(h.Events(), host.ConfigChangedEvent{})
	if st.RawInput != "" || st.ImportedInput != "" {
		t.Fatal("privacy change left the imported input visible")
	}
	h.cfg.PrivacyMask = false
	m.JumpToIPAudit("9.9.9.9")
	applyMapUpdate(t, h)
	st.RawInput = "my.test"
	h.cfg.PrivacyMask = true
	uistore.Publish(h.Events(), host.ConfigChangedEvent{})
	if st.RawInput != "my.test" || st.ImportedInput != "" {
		t.Fatal("manual draft modified by privacy toggle")
	}
}

func TestIPAuditCompletedImportsDoNotSurviveProxyChange(t *testing.T) {
	m, h := newMapContextModule(t)
	h.cfg.PrivacyMask = false
	m.netMode = netcheck.ProxyAuto
	proxy := "http://localhost:8080"
	m.autoProxyResolver = func() (string, string, string, string, error) { return proxy, "env", "", "", nil }
	m.setActiveTab(netTabIPAudit)
	ms := m.ensureRouteMapUI()
	ms.ExitAuditProxyKey = m.currentProxyContextKey()
	ms.ExitAuditLoaded = true
	ms.ExitAudit.GlobalExit.IP = "8.8.8.8"
	m.ipAuditBatchRunner = func(_ context.Context, in []netcheck.IPAuditInput, _ netcheck.IPAuditOptions, _ func(netcheck.IPAuditProgress)) []netcheck.IPAuditResult {
		return []netcheck.IPAuditResult{{Input: in[0], Status: netcheck.CNSendClean, ResolvedIP: in[0].Target}}
	}
	m.ImportDetectedExitsToIPAudit()
	applyMapUpdate(t, h)
	st := m.ensureIPAuditUI()
	if len(st.Results) != 1 || st.Results[0].ResolvedIP != "8.8.8.8" {
		t.Fatal("expected one cached exit")
	}
	proxy = "http://localhost:8081"
	m.ipAuditSingleRunner = func(context.Context, netcheck.IPAuditInput, netcheck.IPAuditOptions) netcheck.IPAuditResult {
		t.Error("expired IP row must not switch to live probes")
		return netcheck.IPAuditResult{}
	}
	m.RetestSingleIPAuditAsync(st.Results[0].Input.ID)
	if len(st.Results) != 0 || st.hasActiveSingles() {
		t.Fatal("expired row started an unrelated probe")
	}
	ms.ExitAuditLoaded = true
	ms.ExitAuditProxyKey = m.currentProxyContextKey()
	ms.ExitAudit.GlobalExit.IP = "1.0.0.1"
	m.ImportDetectedExitsToIPAudit()
	applyMapUpdate(t, h)
	proxy = "http://localhost:8083"
	m.OnNavigate("ip_audit")
	if len(st.Results) != 0 || st.RawInput != "" || ms.ExitAuditLoaded {
		t.Fatal("stale imported exit survived navigation")
	}
	st.RawInput = "1.1.1.1"
	m.StartBatchIPAuditAsync()
	applyMapUpdate(t, h)
	proxy = "http://localhost:8082"
	m.OnNavigate("ip_audit")
	if len(st.Results) != 1 || st.Results[0].ResolvedIP != "1.1.1.1" || st.RawInput != "1.1.1.1" {
		t.Fatal("manual input lost on proxy change")
	}
}

func TestIPAuditDiagnosticCompletionUsesCapturedRoute(t *testing.T) {
	m, h := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	m.netMode = netcheck.ProxyAuto
	var changed atomic.Bool
	m.autoProxyResolver = func() (string, string, string, string, error) {
		if changed.Load() {
			return "http://proxy.test:8081", "env", "", "", nil
		}
		return "http://proxy.test:8080", "env", "", "", nil
	}
	m.refreshAutoProxySnapshot()
	m.netCheckRunner = func(_ context.Context, _ []netcheck.ProbeTarget, opts netcheck.Options, _ func(netcheck.ProgressEvent)) netcheck.CheckReport {
		if opts.AutoProxy == nil || opts.AutoProxy.Display() != "http://proxy.test:8080" {
			t.Error("diagnostic was not bound to initial route")
		}
		changed.Store(true)
		return netcheck.CheckReport{Mode: netcheck.ProxyAuto, ExitIP: netcheck.ExitIPInfo{GlobalIP: "1.1.1.1"}}
	}
	m.RunNetworkCheckAsync(false, false)
	applyMapUpdate(t, h)
	if m.netRunning || m.netExitKey != "" || m.netReport.ExitIP.GlobalIP != "" || m.currentExitDisplayTarget() != "http://proxy.test:8081" {
		t.Fatal("late diagnostic relabeled old IP with new proxy identity")
	}
}

func TestIPAuditCustomProxyInputClearsDiagnosticExit(t *testing.T) {
	m, _ := newMapContextModule(t)
	m.setActiveTab(netTabIPAudit)
	m.SetNetworkProxyMode(netcheck.ProxyCustom)
	m.SetCustomProxyAddress("http://127.0.0.1:789")
	m.netReport.Mode = netcheck.ProxyCustom
	m.netReport.ExitIP.GlobalIP = "8.8.8.8"
	m.netExitKey = m.currentProxyContextKey()
	st := m.ensureIPAuditUI()
	st.Results = []netcheck.IPAuditResult{{Input: netcheck.IPAuditInput{Kind: netcheck.IPAuditKindCurrentExit}, ResolvedIP: "8.8.8.8"}}
	ms := m.ensureRouteMapUI()
	ms.ExitAuditLoaded = true
	ms.ExitAuditProxyKey = m.netExitKey
	ms.ExitAudit.GlobalExit.IP = "8.8.8.8"
	pal := uikit.PaletteFor(true)
	tt := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { m.Render(pal) })
	}, 1280, 820, ui.TesterOptions{Dark: true})
	tt.Frame()
	if err := tt.Focus(i18n.T("t_network_proxy_custom_a11y")); err != nil {
		t.Fatal(err)
	}
	tt.Type("0")
	tt.Frame()
	if m.netCustomProxy == "http://127.0.0.1:789" || m.netReport.ExitIP.GlobalIP != "" || m.netExitKey != "" || ms.ExitAuditLoaded || len(st.Results) != 0 {
		t.Fatalf("typed proxy change did not invalidate old exit, mode=%s key=%s", m.netMode, m.netExitKey)
	}
	if reads := tt.Untracked(); len(reads) != 0 {
		t.Fatalf("untracked reads %v", reads)
	}
}
