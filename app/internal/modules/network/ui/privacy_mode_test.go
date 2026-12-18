package ui

import (
	"strings"
	"testing"

	"agent_deck/internal/core/uikit"
	"agent_deck/internal/drivers/sysnet"
	netcheck "agent_deck/internal/modules/network"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestNetworkPrivacyMasksHostsConflictsAndCustomProxyDomain(t *testing.T) {
	h := newMockNetworkHost(t, false)
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	// 1. Custom proxy status pill must mask private custom proxy domain (not just IP).
	m.netTab = netTabDiag
	m.netMode = netcheck.ProxyCustom
	m.netCustomProxy = "http://proxy.itssx.com:7890"
	m.tabRev.Bump()

	p := uikit.PaletteFor(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			m.Render(p)
		})
	}, 1440, 900)
	t.Cleanup(tt.Close)
	tt.Frame()

	diagText := strings.Join(tt.Texts(), "\n")
	if strings.Contains(diagText, "proxy.itssx.com") {
		t.Fatalf("#12 Network custom proxy status bar leaked private domain: %q", diagText)
	}
	if !strings.Contains(diagText, "p***.i***.com:7890") {
		t.Fatalf("#12 expected masked custom proxy domain in status bar, got: %q", diagText)
	}

	// 2. SysNet Hosts conflict banner must mask conflicting hostnames and non-loopback IPs.
	m.netTab = netTabHosts
	st := m.ensureSysNetUI()
	st.HostsLoaded = true
	st.HostsConflicts = []sysnet.HostsConflict{
		{
			Hostname: "internal.itssx.com",
			IPs:      []string{"10.20.30.40", "172.16.8.9"},
			Sources:  []string{"corp-hosts", "dev-override"},
		},
	}
	m.tabRev.Bump()
	m.sysnetRev.Bump()
	tt.Frame()

	hostsText := strings.Join(tt.Texts(), "\n")
	if strings.Contains(hostsText, "internal.itssx.com") || strings.Contains(hostsText, "10.20.30.40") || strings.Contains(hostsText, "172.16.8.9") {
		t.Fatalf("#12 Hosts conflict banner leaked private hostname or IP: %q", hostsText)
	}
	if !strings.Contains(hostsText, "10.20.*.*") {
		t.Fatalf("#12 expected masked IP in Hosts conflict banner, got: %q", hostsText)
	}
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("expected 0 untracked reads, got %v", got)
	}
}
