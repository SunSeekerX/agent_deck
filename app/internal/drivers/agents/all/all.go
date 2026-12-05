package all

import (
	"agent_deck/internal/drivers/agents/antigravity"
	"agent_deck/internal/drivers/agents/claude"
	"agent_deck/internal/drivers/agents/codex"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/drivers/agents/cursor"
	"agent_deck/internal/drivers/agents/declarative"
	"agent_deck/internal/drivers/agents/gemini"
	grokbuild "agent_deck/internal/drivers/agents/grok_build"
	"agent_deck/internal/drivers/agents/kiro"
	"agent_deck/internal/drivers/agents/opencode"
)

// RegisterAll registers all 8 tier-1 core drivers, all tier-2 declarative drivers,
// and standalone quickstart targets into reg.
func RegisterAll(reg *contract.Registry) {
	if reg == nil {
		return
	}
	reg.Register(claude.New())
	reg.Register(codex.New())
	reg.Register(grokbuild.New())
	reg.Register(gemini.New())
	reg.Register(kiro.New())
	reg.Register(cursor.New())
	reg.Register(opencode.New())
	reg.Register(antigravity.New())
	declarative.RegisterAll(reg)
}

func init() {
	RegisterAll(contract.DefaultRegistry)
}
