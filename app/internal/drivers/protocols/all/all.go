package all

import (
	"agent_deck/internal/drivers/protocols/anthropic"
	"agent_deck/internal/drivers/protocols/gemini"
	grokresponses "agent_deck/internal/drivers/protocols/grok_responses"
	"agent_deck/internal/drivers/protocols/ir"
	"agent_deck/internal/drivers/protocols/kiro"
	openaichat "agent_deck/internal/drivers/protocols/openai_chat"
	openairesponses "agent_deck/internal/drivers/protocols/openai_responses"
)

func init() {
	RegisterAll()
}

// RegisterAll 向全局默认协议注册表注册全部 6 个官方协议驱动。
func RegisterAll() {
	RegisterInto(ir.DefaultRegistry)
}

// RegisterInto 按确定顺序向指定注册表注册全部 6 个官方协议驱动。
func RegisterInto(reg *ir.Registry) {
	if reg == nil {
		return
	}
	reg.Register(anthropic.New())
	reg.Register(openairesponses.New())
	reg.Register(openaichat.New())
	reg.Register(grokresponses.New())
	reg.Register(gemini.New())
	reg.Register(kiro.New())
}
