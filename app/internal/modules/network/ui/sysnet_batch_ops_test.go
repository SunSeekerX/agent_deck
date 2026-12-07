package ui

import (
	"testing"

	"agent_deck/internal/drivers/sysnet"
)

func TestPortSelectionKeyIncludesAddressAndSeparateBatchKillRunner(t *testing.T) {
	// Issue #22: 同端口同进程在不同监听地址上必须生成不同选择键，避免反选双翻转失效
	p1 := sysnet.ListeningPort{Env: "windows", Protocol: "tcp", Address: "127.0.0.1", Port: 8080, PID: 4242}
	p2 := sysnet.ListeningPort{Env: "windows", Protocol: "tcp", Address: "192.168.1.10", Port: 8080, PID: 4242}
	k1 := portSelectionKey(p1)
	k2 := portSelectionKey(p2)
	if k1 == k2 {
		t.Fatalf("expected distinct selection keys for multi-address bind, both got %q", k1)
	}

	// Issue #21: BatchKillRunner 与 KillRunner 独立，批量运行时单项终止必须被守卫阻止
	var st sysNetUIState
	if &st.KillRunner == &st.BatchKillRunner {
		t.Fatalf("KillRunner and BatchKillRunner must be distinct runners")
	}
	st.PortsBatchKilling = true
	m := &Module{sysNetUI: &st}
	m.requestKillListeningPort(p1)
	if m.sysNetUI.KillBusyPID != 0 {
		t.Fatalf("single port kill must be blocked while PortsBatchKilling is true")
	}
}
