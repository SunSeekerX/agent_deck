package sysnet

import (
	"strings"
	"testing"
)

func TestParseAndMergeWindowsNetAdaptersPreservesDisabled(t *testing.T) {
	// 同时兼容单对象与数组，及字符串/整数 AdminStatus
	singleJSON := `{"Name":"Wi-Fi","InterfaceDescription":"Intel Wi-Fi 6E","Status":"Disabled","MacAddress":"D4-3B-04-91-22-7C","ifIndex":9,"AdminStatus":2}`
	one, err := ParseWindowsNetAdapterJSON([]byte(singleJSON))
	if err != nil || len(one) != 1 || !one[0].isDisabled() {
		t.Fatalf("single JSON parse failed: %+v err=%v", one, err)
	}

	arrJSON := `[
		{"Name":"Ethernet","InterfaceDescription":"Intel I225-V","Status":"Up","MacAddress":"AA-BB-CC-DD-EE-01","ifIndex":1,"AdminStatus":"Up"},
		{"Name":"Wi-Fi","InterfaceDescription":"Intel Wi-Fi 6E","Status":"Disabled","MacAddress":"AA-BB-CC-DD-EE-02","ifIndex":2,"AdminStatus":"Down"}
	]`
	recs, err := ParseWindowsNetAdapterJSON([]byte(arrJSON))
	if err != nil || len(recs) != 2 {
		t.Fatalf("array JSON parse failed: %+v err=%v", recs, err)
	}

	// net.Interfaces() 只返回启用的 Ethernet 与 Loopback，省略已禁用的 Wi-Fi
	base := []LocalAdapterInfo{
		{Index: 1, Name: "Ethernet", Kind: AdapterPhysical, Up: true, Running: true, IPv4Addrs: []string{"192.168.1.10/24"}},
		{Index: 99, Name: "Loopback Pseudo-Interface 1", Kind: AdapterLoopback, Up: true, Running: true},
	}

	merged := MergeWindowsNetAdapters(base, recs)
	if len(merged) != 3 {
		t.Fatalf("expected 3 merged adapters (including disabled Wi-Fi), got %d: %+v", len(merged), merged)
	}
	var eth, wifi, lo *LocalAdapterInfo
	for i := range merged {
		switch merged[i].Name {
		case "Ethernet":
			eth = &merged[i]
		case "Wi-Fi":
			wifi = &merged[i]
		case "Loopback Pseudo-Interface 1":
			lo = &merged[i]
		}
	}
	if eth == nil || !eth.CanToggle || eth.AdminDisabled || eth.InterfaceDesc != "Intel I225-V" {
		t.Fatalf("unexpected Ethernet state: %+v", eth)
	}
	if wifi == nil || !wifi.CanToggle || !wifi.AdminDisabled || wifi.Up || wifi.MAC != "AA:BB:CC:DD:EE:02" {
		t.Fatalf("unexpected disabled Wi-Fi state: %+v", wifi)
	}
	if lo == nil || lo.CanToggle {
		t.Fatalf("loopback adapter must NEVER be toggleable: %+v", lo)
	}
}

func TestValidateAdapterNamesAndBuildToggleScript(t *testing.T) {
	names, err := ValidateAdapterNames([]string{"Ethernet", " Wi-Fi ", "ethernet"})
	if err != nil || len(names) != 2 {
		t.Fatalf("ValidateAdapterNames valid got (%v, %v)", names, err)
	}
	for _, bad := range [][]string{
		{},
		{"Loopback Pseudo-Interface 1"},
		{"lo"},
		{"Eth\nwhoami"},
	} {
		if _, err := ValidateAdapterNames(bad); err == nil {
			t.Fatalf("expected ValidateAdapterNames to reject %v", bad)
		}
	}

	disScript := BuildAdapterTogglePSScript([]string{"Ethernet [2]", "Bob's Wi-Fi"}, false, `C:\tmp\res.json`)
	if strings.Contains(disScript, "Disable-NetAdapter -Name") {
		t.Fatalf("disable script must not pass -Name wildcard to Disable-NetAdapter: %s", disScript)
	}
	if !strings.Contains(disScript, "$_.Name -eq $n") ||
		!strings.Contains(disScript, "$matched | Disable-NetAdapter -Confirm:$false") ||
		!strings.Contains(disScript, "'Ethernet [2]'") ||
		!strings.Contains(disScript, "'Bob''s Wi-Fi'") {
		t.Fatalf("unexpected disable script: %s", disScript)
	}
	enScript := BuildAdapterTogglePSScript([]string{"Wi-Fi"}, true, `C:\tmp\res.json`)
	if strings.Contains(enScript, "Enable-NetAdapter -Name") || !strings.Contains(enScript, "$matched | Enable-NetAdapter -Confirm:$false") {
		t.Fatalf("unexpected enable script: %s", enScript)
	}
}
