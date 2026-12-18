package registry

import (
	"strings"

	"agent_deck/internal/kit/formats"
)

// Use only the provider referenced by the active model. Other tables can contain
// unrelated credentials, so an ambiguous selection must never fall back to them.
type providerBinding struct {
	profile []string
	model   []string
	urlKey  string
	agent   string
	visual  VisualConfig
}

func providerTable(doc map[string]any, path []string) map[string]any {
	for _, key := range path {
		doc = mapField(doc, key)
	}
	return doc
}

func activeProviderBinding(id string, doc map[string]any) (providerBinding, error) {
	b := providerBinding{urlKey: "base_url"}
	switch id {
	case "kimi":
		model := stringField(doc, "default_model")
		b.model = []string{"models", model}
		entry := providerTable(doc, b.model)
		b.profile = []string{"providers", stringField(entry, "provider")}
		b.visual.Model = stringField(entry, "model")
		if entry["base_url"] != nil || entry["api_key"] != nil {
			return b, invalidProviderConfig()
		}
	case "jcode":
		current := mapField(doc, "provider")
		b.profile = []string{"providers", stringField(current, "default_provider")}
		b.visual.Model = stringField(current, "default_model")
	case "codewhale":
		b.profile = []string{"providers", stringField(doc, "provider")}
		b.visual.Model = stringField(doc, "model")
	case "zeroclaw", "zeroclaw_desktop":
		names, err := zeroClawAgentNames(doc)
		if err != nil || len(names) != 1 {
			return b, invalidProviderConfig()
		}
		b.agent = names[0]
		current := mapField(mapField(doc, "agents"), b.agent)
		family, alias, ok := strings.Cut(stringField(current, "model_provider"), ".")
		if !ok || (family != "anthropic" && family != "custom") {
			return b, invalidProviderConfig()
		}
		b.profile = []string{"providers", "models", family, alias}
		b.urlKey = "uri"
	default:
		return b, invalidProviderConfig()
	}
	profile := providerTable(doc, b.profile)
	if profile == nil {
		return b, invalidProviderConfig()
	}
	b.visual.BaseURL = stringField(profile, b.urlKey)
	b.visual.APIKey = stringField(profile, "api_key")
	if b.visual.Model == "" {
		b.visual.Model = firstNonEmpty(stringField(profile, "default_model"), stringField(profile, "model"))
	}
	return b, nil
}

func loadProviderBinding(ag DiscoveredAgent) (DiscoveredFile, string, map[string]any, providerBinding, error) {
	f, ok := ag.PrimaryFile()
	if !ok || !f.Spec.Editable || f.AbsPath == "" || f.Format != formats.FormatTOML {
		return f, "", nil, providerBinding{}, invalidProviderConfig()
	}
	raw, err := readAgentConfigFile(ag, f.AbsPath)
	if err != nil {
		return f, "", nil, providerBinding{}, err
	}
	doc, err := formats.ParseTOML(string(raw))
	if err != nil {
		return f, "", nil, providerBinding{}, err
	}
	b, err := activeProviderBinding(ag.Spec.ID, doc)
	return f, string(raw), doc, b, err
}

func readProfileTOML(ag DiscoveredAgent) VisualConfig {
	_, _, _, b, err := loadProviderBinding(ag)
	if err != nil {
		return VisualConfig{}
	}
	return b.visual
}

func applyProfileTOML(ag DiscoveredAgent, v VisualConfig, snap string, keep int) error {
	f, raw, doc, b, err := loadProviderBinding(ag)
	if err != nil {
		return invalidProviderConfig()
	}
	if err := checkProviderAuthChange(b.visual, v); err != nil {
		return err
	}
	table := formats.FormatTOMLTablePath(b.profile)
	profile := providerTable(doc, b.profile)
	model := firstNonEmpty(v.Model, b.visual.Model)
	connectionChanged := v.BaseURL != b.visual.BaseURL || v.APIKey != b.visual.APIKey
	if connectionChanged && (profile["api_key_env"] != nil || profile["oauth"] != nil || profile["auth"] != nil || profile["headers"] != nil || profile["custom_headers"] != nil || profile["extra_headers"] != nil) {
		return invalidProviderConfig()
	}
	set := func(tab, k string, value any) {
		if err == nil {
			raw, err = formats.PatchTOMLKey(raw, tab, k, value)
		}
	}
	if b.agent != "" {
		raw, err = patchZeroClaw(raw, doc, b.agent, model, v.BaseURL, v.APIKey, b.profile[2] == "anthropic")
	} else {
		if v.BaseURL != b.visual.BaseURL {
			set(table, b.urlKey, v.BaseURL)
		}
		if v.APIKey != b.visual.APIKey && (v.APIKey != "" || v.ReplaceProviderAuth) {
			set(table, "api_key", v.APIKey)
		}
		if model != b.visual.Model {
			switch ag.Spec.ID {
			case "kimi":
				set(formats.FormatTOMLTablePath(b.model), "model", model)
			case "jcode":
				set("provider", "default_model", model)
				set(table, "default_model", model)
				if profiles, ok := profile["models"].([]any); ok {
					found := false
					for _, p := range profiles {
						m, _ := p.(map[string]any)
						if stringField(m, "id") == model {
							found = true
						}
					}
					if !found {
						set(table, "models", append(profiles, map[string]any{"id": model}))
					}
				}
			case "codewhale":
				set("", "model", model)
				set(table, "model", model)
			}
		}
	}
	if err != nil {
		return err
	}
	updated, err := formats.ParseTOML(raw)
	if err != nil {
		return err
	}
	next, err := activeProviderBinding(ag.Spec.ID, updated)
	if err != nil || next.visual.Model != model {
		return invalidProviderConfig()
	}
	return saveAgentConfigFile(ag, f.AbsPath, f.Format, raw, snap, keep)
}
