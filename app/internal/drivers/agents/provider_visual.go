package registry

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

type providerEditor struct {
	read  func(DiscoveredAgent) VisualConfig
	apply func(DiscoveredAgent, VisualConfig, string, int) error
}

// The extended catalog never falls through to the generic root-level writer.
var providerEditors = func() map[string]providerEditor {
	out := make(map[string]providerEditor, len(ecosystemCatalog)+2)
	for _, spec := range ecosystemCatalog {
		out[spec.ID] = providerEditor{}
	}
	for _, id := range []string{"kimi", "codewhale", "jcode", "zeroclaw", "zeroclaw_desktop"} {
		out[id] = providerEditor{readProfileTOML, applyProfileTOML}
	}
	for _, id := range []string{"cline", "cline_cli", "qwen_code", "nanobot"} {
		out[id] = providerEditor{readNestedProvider, applyNestedProvider}
	}
	for _, id := range []string{"mimo_code", "mimo_desktop", "kilo_cli", "kilocode"} {
		out[id] = providerEditor{readFamilyProvider, applyFamilyProvider}
	}
	return out
}()

func SupportsVisualConnection(agentID string) bool {
	editor, restricted := providerEditors[QuickstartAgentID(agentID)]
	return !restricted || editor.apply != nil
}

func checkProviderAuthChange(prev, next VisualConfig) error {
	if strings.TrimRight(prev.BaseURL, "/") != strings.TrimRight(next.BaseURL, "/") &&
		(next.APIKey == "" || (!next.ReplaceProviderAuth && next.APIKey == prev.APIKey)) {
		return i18n.NewError("t_quickstart_err_missing_key", "Please enter an API Key first", nil, nil)
	}
	return nil
}

func readProviderJSON(agent DiscoveredAgent, path string) (string, map[string]any, error) {
	b, err := readAgentConfigFile(agent, path)
	if errors.Is(err, os.ErrNotExist) {
		return "{}", map[string]any{}, nil
	}
	if err != nil {
		return "", nil, err
	}
	raw := string(b)
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	obj, err := formats.ParseJSONObject(raw)
	return raw, obj, err
}

func familyFile(agent DiscoveredAgent) (DiscoveredFile, bool) {
	if agent.Spec.ID == "kilocode" {
		return agent.FileByRole("cli_config")
	}
	return agent.FileByRole("config")
}

func readFamilyProvider(agent DiscoveredAgent) VisualConfig {
	f, ok := familyFile(agent)
	if !ok {
		return VisualConfig{}
	}
	_, obj, err := readProviderJSON(agent, f.AbsPath)
	if err != nil {
		return VisualConfig{}
	}
	return familyProviderVisual(obj)
}

func familyProviderVisual(obj map[string]any) VisualConfig {
	prov, model, ok := strings.Cut(stringField(obj, "model"), "/")
	if !ok {
		return VisualConfig{}
	}
	opts := mapField(mapField(mapField(obj, "provider"), prov), "options")
	small := strings.TrimPrefix(stringField(obj, "small_model"), prov+"/")
	return VisualConfig{BaseURL: stringField(opts, "baseURL"), APIKey: stringField(opts, "apiKey"), Model: model, FastModel: small}
}

func applyFamilyProvider(agent DiscoveredAgent, v VisualConfig, snapDir string, keep int) error {
	f, ok := familyFile(agent)
	if !ok || f.AbsPath == "" || !f.Spec.Editable {
		return invalidProviderConfig()
	}
	raw, obj, err := readProviderJSON(agent, f.AbsPath)
	if err != nil {
		return err
	}
	prev := familyProviderVisual(obj)
	if err = checkProviderAuthChange(prev, v); err != nil {
		return err
	}
	prov, _, has := strings.Cut(stringField(obj, "model"), "/")
	if !has || prov == "" {
		prov = "relay"
	}
	entry := mapField(mapField(obj, "provider"), prov)
	if entry == nil && (v.BaseURL == "" || v.APIKey == "") {
		return invalidProviderConfig()
	}
	kilo := agent.Spec.ID == "kilocode" || agent.Spec.ID == "kilo_cli"
	model := firstNonEmpty(v.Model, prev.Model)
	if model == "" {
		return invalidProviderConfig()
	}
	small := firstNonEmpty(v.FastModel, prev.FastModel, model)
	if entry != nil && v.FastModel == prev.FastModel {
		small = ""
	}
	npm := firstNonEmpty(stringField(entry, "npm"), "@ai-sdk/openai-compatible")
	name := firstNonEmpty(stringField(entry, "name"), prov)
	out, err := patchOpenCodeFamily(raw, prov, model, small, v.BaseURL, v.APIKey, npm, name, kilo, entry == nil || v.ReplaceProviderAuth || v.BaseURL != prev.BaseURL || v.APIKey != prev.APIKey)
	if err != nil {
		return err
	}
	return saveAgentConfigFile(agent, f.AbsPath, f.Format, out, snapDir, keep)
}

type nestedProvider struct {
	visual                       VisualConfig
	modelPath, basePath, keyPath []string
	qwenModels                   []any
	qwenIndex                    int
}

func nestedProviderFor(id string, doc map[string]any) (nestedProvider, error) {
	var p nestedProvider
	switch id {
	case "qwen_code":
		active := stringField(mapField(mapField(doc, "security"), "auth"), "selectedType")
		if active != "" && active != "openai" {
			return p, invalidProviderConfig()
		}
		m := mapField(doc, "model")
		if doc["model"] != nil && m == nil {
			return p, invalidProviderConfig()
		}
		p.modelPath = []string{"model", "name"}
		p.visual.Model = stringField(m, "name")
		p.qwenIndex = -1
		models := mapField(doc, "modelProviders")["openai"]
		list, ok := models.([]any)
		if !ok && models != nil {
			return p, invalidProviderConfig()
		}
		p.qwenModels = list
		envKey := "OPENAI_API_KEY"
		for i, item := range list {
			entry, ok := item.(map[string]any)
			if !ok {
				return p, invalidProviderConfig()
			}
			if stringField(entry, "id") != p.visual.Model {
				continue
			}
			if url := stringField(m, "baseUrl"); url != "" && url != stringField(entry, "baseUrl") {
				continue
			}
			if p.qwenIndex >= 0 {
				return p, invalidProviderConfig()
			}
			p.qwenIndex = i
			p.visual.BaseURL = stringField(entry, "baseUrl")
			envKey = firstNonEmpty(stringField(entry, "envKey"), envKey)
		}
		if p.qwenIndex < 0 && len(list) > 0 {
			return p, invalidProviderConfig()
		}
		p.keyPath = []string{"env", envKey}
		p.visual.APIKey = stringField(mapField(doc, "env"), envKey)
	case "cline", "cline_cli":
		provider := firstNonEmpty(stringField(doc, "lastUsedProvider"), "openai-compatible")
		if provider != "openai-compatible" && provider != "anthropic" {
			return p, invalidProviderConfig()
		}
		settings := mapField(mapField(mapField(doc, "providers"), provider), "settings")
		p.visual = extractVisualFromMap(settings)
		p.modelPath = []string{"providers", provider, "settings", "model"}
		p.keyPath = []string{"providers", provider, "settings", "apiKey"}
		p.basePath = []string{"providers", provider, "settings", "baseUrl"}
	case "nanobot":
		defaults := mapField(mapField(doc, "agents"), "defaults")
		provider := firstNonEmpty(stringField(defaults, "provider"), "custom")
		if provider != "custom" {
			return p, invalidProviderConfig()
		}
		entry := mapField(mapField(doc, "providers"), provider)
		p.visual = VisualConfig{Model: stringField(defaults, "model"), BaseURL: stringField(entry, "apiBase"), APIKey: stringField(entry, "apiKey")}
		p.modelPath = []string{"agents", "defaults", "model"}
		p.keyPath = []string{"providers", provider, "apiKey"}
		p.basePath = []string{"providers", provider, "apiBase"}
	default:
		return p, invalidProviderConfig()
	}
	return p, nil
}

func readNestedProvider(agent DiscoveredAgent) VisualConfig {
	f, ok := agent.PrimaryFile()
	if !ok {
		return VisualConfig{}
	}
	_, obj, err := readProviderJSON(agent, f.AbsPath)
	if err != nil {
		return VisualConfig{}
	}
	p, err := nestedProviderFor(agent.Spec.ID, obj)
	if err != nil {
		return VisualConfig{}
	}
	return p.visual
}

func applyNestedProvider(agent DiscoveredAgent, v VisualConfig, snapDir string, keep int) error {
	f, ok := agent.PrimaryFile()
	if !ok || !f.Spec.Editable || f.AbsPath == "" {
		return invalidProviderConfig()
	}
	raw, obj, err := readProviderJSON(agent, f.AbsPath)
	if err != nil {
		return err
	}
	p, err := nestedProviderFor(agent.Spec.ID, obj)
	if err != nil {
		return err
	}
	if err = checkProviderAuthChange(p.visual, v); err != nil {
		return err
	}
	fields := []providerPatch{{p.modelPath, firstNonEmpty(v.Model, p.visual.Model)}}
	if agent.Spec.ID == "qwen_code" {
		if v.BaseURL != p.visual.BaseURL || v.APIKey != p.visual.APIKey {
			p.keyPath = []string{"env", qwenCredentialKey(obj, p.qwenIndex)}
		}
		fields, err = patchQwenSelection(p, obj, v)
		if err != nil {
			return err
		}
	} else {
		fields = append(fields, providerPatch{p.basePath, v.BaseURL})
		if agent.Spec.ID == "nanobot" {
			fields = append(fields, providerPatch{[]string{"agents", "defaults", "provider"}, "custom"})
		} else if stringField(obj, "lastUsedProvider") == "" {
			if len(mapField(obj, "providers")) > 0 {
				return invalidProviderConfig()
			}
			entry := newClineProvider(p.modelPath[1], v.Model, v.BaseURL, v.APIKey)
			fields = []providerPatch{{[]string{"version"}, 1}, {[]string{"lastUsedProvider"}, p.modelPath[1]}, {[]string{"providers", p.modelPath[1]}, entry}}
		}
	}
	if v.APIKey != "" || v.ReplaceProviderAuth {
		fields = append(fields, providerPatch{p.keyPath, v.APIKey})
	}
	out, err := patchProviderFields(raw, fields)
	if err != nil {
		return err
	}
	return saveAgentConfigFile(agent, f.AbsPath, f.Format, out, snapDir, keep)
}

func qwenCredentialKey(doc map[string]any, selected int) string {
	env := mapField(doc, "env")
	used := map[string]bool{}
	current := ""
	for kind, profiles := range mapField(doc, "modelProviders") {
		list, _ := profiles.([]any)
		for i, item := range list {
			entry, _ := item.(map[string]any)
			key := stringField(entry, "envKey")
			if kind == "openai" && i == selected {
				current = key
				continue
			}
			if kind == "openai" && key == "" {
				key = "OPENAI_API_KEY"
			}
			used[key] = true
		}
	}
	if current != "" && !used[current] {
		return current
	}
	name := "AGENTDECK_OPENAI_API_KEY"
	for i := 2; used[name] || env[name] != nil; i++ {
		name = fmt.Sprintf("AGENTDECK_OPENAI_API_KEY_%d", i)
	}
	return name
}

func patchQwenSelection(p nestedProvider, doc map[string]any, v VisualConfig) ([]providerPatch, error) {
	model := firstNonEmpty(v.Model, p.visual.Model)
	if model == "" {
		return nil, invalidProviderConfig()
	}
	list := p.qwenModels
	var entry map[string]any
	if p.qwenIndex >= 0 {
		entry, _ = list[p.qwenIndex].(map[string]any)
	} else {
		entry = map[string]any{"name": model + " relay", "generationConfig": map[string]any{"contextWindowSize": 200000}}
		list = append(list, entry)
	}
	entry["envKey"] = p.keyPath[1]
	entry["id"] = model
	entry["baseUrl"] = v.BaseURL
	fields := []providerPatch{
		{p.modelPath, model},
		{[]string{"modelProviders", "openai"}, list},
		{[]string{"security", "auth", "selectedType"}, "openai"},
	}
	if _, exists := mapField(doc, "model")["baseUrl"]; exists || len(list) > 1 {
		fields = append(fields, providerPatch{[]string{"model", "baseUrl"}, v.BaseURL})
	}
	return fields, nil
}
