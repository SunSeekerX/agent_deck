package registry

import (
	_ "agent_deck/internal/drivers/agents/all"
	"agent_deck/internal/drivers/agents/contract"
)

func toAgentDescriptor(agent DiscoveredAgent) contract.AgentDescriptor {
	files := make([]contract.FileRef, len(agent.Files))
	for i, f := range agent.Files {
		files[i] = contract.FileRef{
			Role:     f.Spec.Role,
			RelPath:  f.Spec.RelPath,
			AbsPath:  f.AbsPath,
			Format:   string(f.Format),
			Exists:   f.Exists,
			Primary:  f.Spec.Primary,
			Editable: f.Spec.Editable,
		}
	}
	return contract.AgentDescriptor{
		ID:                agent.Spec.ID,
		Name:              agent.Spec.Name,
		Vendor:            agent.Spec.Vendor,
		Category:          agent.Spec.Category,
		Tier:              int(agent.Spec.Tier),
		Protocol:          string(agent.Spec.Protocol),
		EnvID:             agent.Env.ID,
		EnvKind:           string(agent.Env.Kind),
		HomeDir:           agent.Env.HomeDir,
		AppDataDir:        agent.Env.AppDataDir,
		XDGConfigDir:      agent.Env.XDGConfigDir,
		XDGDataDir:        agent.Env.XDGDataDir,
		PrimaryConfigPath: agent.PrimaryConfigPath,
		Files:             files,
	}
}

func toVisualConfigData(v VisualConfig) contract.VisualConfigData {
	return contract.VisualConfigData{
		ReplaceProviderAuth:  v.ReplaceProviderAuth,
		AutoCompactEdited:    v.AutoCompactEdited,
		ContextWindowEdited:  v.ContextWindowEdited,
		BaseURL:              v.BaseURL,
		APIKey:               v.APIKey,
		Model:                v.Model,
		FastModel:            v.FastModel,
		SonnetModel:          v.SonnetModel,
		OpusModel:            v.OpusModel,
		HaikuModel:           v.HaikuModel,
		SubagentModel:        v.SubagentModel,
		ReasoningModel:       v.ReasoningModel,
		ModelContextWindow:   v.ModelContextWindow,
		AutoCompactThreshold: v.AutoCompactThreshold,
		WireAPI:              v.WireAPI,
		AuthMode:             v.AuthMode,
		ExtraEnv:             cloneStringMap(v.ExtraEnv),
		GatewayActive:        v.GatewayActive,
	}
}

func fromVisualConfigData(v contract.VisualConfigData) VisualConfig {
	return VisualConfig{
		ReplaceProviderAuth:  v.ReplaceProviderAuth,
		AutoCompactEdited:    v.AutoCompactEdited,
		ContextWindowEdited:  v.ContextWindowEdited,
		BaseURL:              v.BaseURL,
		APIKey:               v.APIKey,
		Model:                v.Model,
		FastModel:            v.FastModel,
		SonnetModel:          v.SonnetModel,
		OpusModel:            v.OpusModel,
		HaikuModel:           v.HaikuModel,
		SubagentModel:        v.SubagentModel,
		ReasoningModel:       v.ReasoningModel,
		ModelContextWindow:   v.ModelContextWindow,
		AutoCompactThreshold: v.AutoCompactThreshold,
		WireAPI:              v.WireAPI,
		AuthMode:             v.AuthMode,
		ExtraEnv:             cloneStringMap(v.ExtraEnv),
		GatewayActive:        v.GatewayActive,
	}
}
