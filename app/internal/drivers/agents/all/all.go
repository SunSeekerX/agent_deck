package all

import (
	"agent_deck/internal/drivers/agents/antigravity"
	antigravitycli "agent_deck/internal/drivers/agents/antigravity_cli"
	"agent_deck/internal/drivers/agents/claude"
	"agent_deck/internal/drivers/agents/codex"
	"agent_deck/internal/drivers/agents/contract"
	"agent_deck/internal/drivers/agents/cursor"
	cursorcli "agent_deck/internal/drivers/agents/cursor_cli"
	"agent_deck/internal/drivers/agents/declarative"
	"agent_deck/internal/drivers/agents/gemini"
	grokbuild "agent_deck/internal/drivers/agents/grok_build"
	"agent_deck/internal/drivers/agents/kiro"
	kirocli "agent_deck/internal/drivers/agents/kiro_cli"
	"agent_deck/internal/drivers/agents/opencode"
)

// RegisterAll registers all 11 tier-1 core drivers, all tier-2 declarative drivers,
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
	reg.Register(kirocli.New())
	reg.Register(cursor.New())
	reg.Register(cursorcli.New())
	reg.Register(opencode.New())
	reg.Register(antigravity.New())
	reg.Register(antigravitycli.New())
	declarative.RegisterAll(reg)
}

func init() {
	RegisterAll(contract.DefaultRegistry)
}
