package agentrpc

// ModelOption describes a selectable model ID, display name, and supported reasoning effort levels.
type ModelOption struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Efforts []string `json:"efforts,omitempty"`
}

// DefaultModelOptions returns the curated, live-verified default model options for a harness.
// Each call returns freshly allocated slices so callers can mutate them safely.
func DefaultModelOptions(harness HarnessKind) []ModelOption {
	switch harness {
	case HarnessAGY:
		efforts := []string{"low", "medium", "high", "xhigh"}
		return []ModelOption{
			{ID: "gemini-4-neon", Name: "Gemini 4 Neon", Efforts: cloneStringSlice(efforts)},
			{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon", Efforts: cloneStringSlice(efforts)},
			{ID: "gemini-helium", Name: "Gemini Helium", Efforts: cloneStringSlice(efforts)},
			{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen", Efforts: cloneStringSlice(efforts)},
			{ID: "gemini-pro-orchestrator-neon", Name: "Gemini Pro Orchestrator Neon", Efforts: cloneStringSlice(efforts)},
			{ID: "claude-opus-5-5", Name: "Claude Opus 5.5", Efforts: cloneStringSlice(efforts)},
			{ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5", Efforts: cloneStringSlice(efforts)},
		}
	case HarnessCodex:
		efforts := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
		return []ModelOption{
			{ID: "gpt-5.6-sol", Name: "GPT-5.6 Sol", Efforts: cloneStringSlice(efforts)},
			{ID: "gpt-6-sol", Name: "GPT-6 Sol", Efforts: cloneStringSlice(efforts)},
			{ID: "gpt-6.2-sol", Name: "GPT-6.2 Sol", Efforts: cloneStringSlice(efforts)},
			{ID: "gpt-5.5", Name: "GPT-5.5", Efforts: cloneStringSlice(efforts)},
		}
	default:
		return nil
	}
}

func cloneStringSlice(src []string) []string {
	out := make([]string, len(src))
	copy(out, src)
	return out
}
