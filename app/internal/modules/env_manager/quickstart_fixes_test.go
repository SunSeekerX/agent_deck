package envmgr

import (
	"testing"
)

func TestQuickstartFixPwshFalseRegistryFallback(t *testing.T) {
	s := ResolvePSExecutionPolicy(PSExecutionPolicySources{CurrentUser: "RemoteSigned", PwshInstalled: true, PwshLocalMachine: "Restricted"})
	if s.PwshPolicy != "Restricted" || !s.BlocksScripts {
		t.Fatal(s)
	}
}
