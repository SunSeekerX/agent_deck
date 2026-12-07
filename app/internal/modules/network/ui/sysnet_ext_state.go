package ui

import (
	"context"
	"strconv"
	"strings"
	"time"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
)

// --- 扩展网络诊断工具箱（ICMP Ping / Traceroute / Port Check / Wake-on-LAN / CIDR 计算器） ---

func (m *Module) startICMPPingAsync() {
	st := m.ensureSysNetUI()
	target := strings.TrimSpace(st.PingTarget)
	if target == "" {
		uikit.MarkScopedUpdate()
		return
	}
	count := st.PingCount
	if count <= 0 {
		count = 4
	}
	st.PingErr = ""
	if m.isDemo() {
		replies := []sysnet.PingReply{
			{Seq: 1, Host: "1.1.1.1", LatencyMs: 14.2, TTL: 57, Reachable: true},
			{Seq: 2, Host: "1.1.1.1", LatencyMs: 13.6, TTL: 57, Reachable: true},
			{Seq: 3, Host: "1.1.1.1", LatencyMs: 15.1, TTL: 57, Reachable: true},
			{Seq: 4, Host: "1.1.1.1", LatencyMs: 14.0, TTL: 57, Reachable: true},
		}
		st.PingReplies = replies
		st.PingSummary = sysnet.SummarizeICMPPing(target, replies)
		st.PingRunning = false
		st.PingVer++
		m.sysnetRev.Bump()
		return
	}

	st.PingReplies = nil
	st.PingSummary = sysnet.PingSummary{}
	st.PingRunning = true
	st.PingVer++
	m.syncTickNeedFlags()
	m.sysnetRev.Bump()
	ctx, seq := st.PingRunner.Begin(context.Background())

	go func() {
		var collected []sysnet.PingReply
		replies, summary, err := sysnet.RunICMPPing(ctx, target, count, func(rep sysnet.PingReply) {
			collected = append(collected, rep)
			snap := append([]sysnet.PingReply(nil), collected...)
			sumSnap := sysnet.SummarizeICMPPing(target, snap)
			m.updateUI(func() {
				cur := m.ensureSysNetUI()
				if !cur.PingRunner.IsCurrent(seq) {
					uikit.MarkScopedUpdate()
					return
				}
				cur.PingReplies = snap
				cur.PingSummary = sumSnap
				cur.PingVer++
				m.sysnetRev.Bump()
			})
		})
		m.updateUI(func() {
			cur := m.ensureSysNetUI()
			if !cur.PingRunner.Finish(seq) {
				uikit.MarkScopedUpdate()
				return
			}
			cur.PingRunning = false
			m.syncTickNeedFlags()
			if len(replies) > 0 {
				cur.PingReplies = replies
				cur.PingSummary = summary
			}
			if err != nil && err != context.Canceled {
				cur.PingErr = i18n.FormatError(err)
			}
			cur.PingVer++
			m.sysnetRev.Bump()
		})
	}()
}

func (m *Module) stopICMPPing() {
	st := m.ensureSysNetUI()
	st.PingRunner.Cancel()
	st.PingRunning = false
	st.PingVer++
	m.syncTickNeedFlags()
	m.sysnetRev.Bump()
}

func (m *Module) startTracerouteAsync() {
	st := m.ensureSysNetUI()
	target := strings.TrimSpace(st.TraceTarget)
	if target == "" {
		uikit.MarkScopedUpdate()
		return
	}
	maxHops := st.TraceMaxHops
	if maxHops <= 0 {
		maxHops = 20
	}
	st.TraceErr = ""
	if m.isDemo() {
		st.TraceHops = []sysnet.TracerouteHop{
			{Hop: 1, Address: "192.168.1.1", RTTs: []string{"1 ms", "1 ms", "1 ms"}},
			{Hop: 2, Address: "100.64.0.1", RTTs: []string{"4 ms", "5 ms", "4 ms"}},
			{Hop: 3, Address: "202.97.33.12", RTTs: []string{"11 ms", "12 ms", "11 ms"}},
			{Hop: 4, Address: "*", RTTs: []string{"*", "*", "*"}, Timeout: true},
			{Hop: 5, Address: "1.1.1.1", RTTs: []string{"14 ms", "13 ms", "14 ms"}},
		}
		st.TraceRunning = false
		st.TraceVer++
		m.sysnetRev.Bump()
		return
	}

	st.TraceHops = nil
	st.TraceRunning = true
	st.TraceVer++
	m.syncTickNeedFlags()
	m.sysnetRev.Bump()
	ctx, seq := st.TraceRunner.Begin(context.Background())

	go func() {
		var collected []sysnet.TracerouteHop
		hops, err := sysnet.RunTraceroute(ctx, target, maxHops, func(hop sysnet.TracerouteHop) {
			collected = append(collected, hop)
			snap := append([]sysnet.TracerouteHop(nil), collected...)
			m.updateUI(func() {
				cur := m.ensureSysNetUI()
				if !cur.TraceRunner.IsCurrent(seq) {
					uikit.MarkScopedUpdate()
					return
				}
				cur.TraceHops = snap
				cur.TraceVer++
				m.sysnetRev.Bump()
			})
		})
		m.updateUI(func() {
			cur := m.ensureSysNetUI()
			if !cur.TraceRunner.Finish(seq) {
				uikit.MarkScopedUpdate()
				return
			}
			cur.TraceRunning = false
			m.syncTickNeedFlags()
			if len(hops) > 0 {
				cur.TraceHops = hops
			}
			if err != nil && err != context.Canceled {
				cur.TraceErr = i18n.FormatError(err)
			}
			cur.TraceVer++
			m.sysnetRev.Bump()
		})
	}()
}

func (m *Module) stopTraceroute() {
	st := m.ensureSysNetUI()
	st.TraceRunner.Cancel()
	st.TraceRunning = false
	st.TraceVer++
	m.syncTickNeedFlags()
	m.sysnetRev.Bump()
}

type sysNetPortCheckOutcome struct {
	results []sysnet.PortCheckResult
	err     error
}

func (m *Module) runPortCheckAsync() {
	st := m.ensureSysNetUI()
	host := strings.TrimSpace(st.PortCheckHost)
	spec := strings.TrimSpace(st.PortCheckSpec)
	if host == "" || spec == "" {
		uikit.MarkScopedUpdate()
		return
	}
	ports, err := sysnet.ParsePortSpec(spec)
	if err != nil {
		st.PortCheckErr = i18n.FormatError(err)
		st.PortCheckVer++
		m.sysnetRev.Bump()
		return
	}
	st.PortCheckErr = ""
	if m.isDemo() {
		res := make([]sysnet.PortCheckResult, 0, len(ports))
		for _, port := range ports {
			status := "closed"
			ms := 1.2
			if port == 22 || port == 80 || port == 443 || port == 8080 {
				status = "open"
				ms = 2.4
			} else if port == 3306 {
				status = "filtered"
				ms = 2500
			}
			res = append(res, sysnet.PortCheckResult{Port: port, Status: status, LatencyMs: ms})
		}
		st.PortCheckResults = res
		st.PortCheckRunning = false
		st.PortCheckVer++
		m.sysnetRev.Bump()
		return
	}

	st.PortCheckRunning = true
	st.PortCheckResults = nil
	st.PortCheckVer++
	m.sysnetRev.Bump()
	uistore.RunLatest(
		&st.PortCheckRunner,
		context.Background(),
		m.updateUI,
		func(ctx context.Context) sysNetPortCheckOutcome {
			res, rerr := sysnet.CheckTCPPorts(ctx, host, ports, 2200*time.Millisecond)
			return sysNetPortCheckOutcome{results: res, err: rerr}
		},
		func(out sysNetPortCheckOutcome) {
			cur := m.ensureSysNetUI()
			cur.PortCheckRunning = false
			cur.PortCheckVer++
			if out.err != nil {
				cur.PortCheckErr = i18n.FormatError(out.err)
				m.sysnetRev.Bump()
				return
			}
			cur.PortCheckErr = ""
			cur.PortCheckResults = out.results
			m.sysnetRev.Bump()
		},
	)
}

type sysNetWoLOutcome struct {
	mac string
	err error
}

func (m *Module) sendWakeOnLANAsync() {
	st := m.ensureSysNetUI()
	mac := strings.TrimSpace(st.WoLMAC)
	bcast := strings.TrimSpace(st.WoLBroadcast)
	if bcast == "" {
		bcast = "255.255.255.255"
	}
	port, _ := strconv.Atoi(strings.TrimSpace(st.WoLPortTxt))
	if port <= 0 || port > 65535 {
		port = 9
	}
	st.WoLErr = ""
	st.WoLStatus = ""
	if m.isDemo() {
		parsed, err := sysnet.ParseMACAddress(mac)
		if err != nil {
			st.WoLErr = i18n.FormatError(err)
			st.WoLVer++
			m.sysnetRev.Bump()
			return
		}
		_ = sysnet.BuildWoLMagicPacket(parsed)
		msg := i18n.Tf("t_sysnet_wol_sent_msg", i18n.Args{"mac": strings.ToUpper(mac), "addr": bcast, "port": port})
		st.WoLStatus = msg
		st.WoLVer++
		m.sysnetRev.Bump()
		m.toast(i18n.T("t_sysnet_wol_toast_ok"), msg, "success")
		return
	}

	st.WoLSending = true
	st.WoLVer++
	m.sysnetRev.Bump()
	uistore.RunLatest(
		&st.WoLRunner,
		context.Background(),
		m.updateUI,
		func(_ context.Context) sysNetWoLOutcome {
			formatted, err := sysnet.SendWakeOnLAN(mac, bcast, port)
			return sysNetWoLOutcome{mac: formatted, err: err}
		},
		func(out sysNetWoLOutcome) {
			cur := m.ensureSysNetUI()
			cur.WoLSending = false
			cur.WoLVer++
			if out.err != nil {
				cur.WoLErr = i18n.FormatError(out.err)
				m.sysnetRev.Bump()
				return
			}
			msg := i18n.Tf("t_sysnet_wol_sent_msg", i18n.Args{"mac": out.mac, "addr": bcast, "port": port})
			cur.WoLStatus = msg
			m.sysnetRev.Bump()
			m.toast(i18n.T("t_sysnet_wol_toast_ok"), msg, "success")
		},
	)
}

func (m *Module) ensureSubnetCalculated(st *sysNetUIState) {
	if st.SubnetInput == st.SubnetLastInput && (st.SubnetResult != nil || st.SubnetErr != "") {
		return
	}
	st.SubnetLastInput = st.SubnetInput
	trimmed := strings.TrimSpace(st.SubnetInput)
	if trimmed == "" {
		st.SubnetResult = nil
		st.SubnetErr = ""
		return
	}
	info, err := sysnet.CalculateSubnet(trimmed)
	if err != nil {
		st.SubnetResult = nil
		st.SubnetErr = i18n.FormatError(err)
		return
	}
	st.SubnetErr = ""
	st.SubnetResult = &info
}
