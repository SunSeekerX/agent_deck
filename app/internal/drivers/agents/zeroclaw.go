package registry

import (
	"fmt"
	"strings"

	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

func loadZeroClaw(path string) (string, map[string]any, error) {
	raw, err := readOptionalConfig(path, "")
	if err != nil {
		return "", nil, err
	}
	doc, err := formats.ParseTOML(raw)
	if err != nil {
		return "", nil, err
	}
	if _, ok := doc["agents"]; ok && mapField(doc, "agents") == nil {
		return "", nil, invalidProviderConfig()
	}
	return raw, doc, nil
}

func zeroClawAgentNames(doc map[string]any) ([]string, error) {
	agents := mapField(doc, "agents")
	for name, v := range agents {
		if _, ok := v.(map[string]any); !ok || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\r\n\x00") {
			return nil, invalidProviderConfig()
		}
	}
	if len(agents) == 0 || agents["default"] != nil {
		return []string{"default"}, nil
	}
	return sortedMapKeys(agents), nil
}

// Only the selected agent may change. An existing provider referenced by a sibling is never repurposed.
func zeroClawAlias(doc map[string]any, agent, family string) string {
	agents := mapField(doc, "agents")
	used := mapField(mapField(mapField(doc, "providers"), "models"), family)
	active := stringField(mapField(agents, agent), "model_provider")
	for i := 1; ; i++ {
		alias := "agentdeck"
		if i > 1 {
			alias = fmt.Sprintf("agentdeck_%d", i)
		}
		ref := family + "." + alias
		shared := false
		for name, v := range agents {
			m, _ := v.(map[string]any)
			if name != agent && stringField(m, "model_provider") == ref {
				shared = true
				break
			}
		}
		if shared {
			continue
		}
		if _, exists := used[alias]; !exists || active == ref {
			return alias
		}
	}
}

func patchZeroClaw(raw string, doc map[string]any, selected, model, base, key string, anthropic bool) (string, error) {
	names, err := zeroClawAgentNames(doc)
	if err != nil {
		return "", err
	}
	if selected == "" && len(names) == 1 {
		selected = names[0]
	}
	match := false
	for _, name := range names {
		if selected == name {
			match = true
			break
		}
	}
	if !match {
		return "", i18n.NewError("t_zero_choose_agent", "Choose the ZeroClaw agent to configure.", nil, nil)
	}
	version, versioned := doc["schema_version"].(int64)
	if doc["schema_version"] != nil && !versioned {
		return "", invalidProviderConfig()
	}
	legacy := !versioned && (doc["default_provider"] != nil || doc["default_model"] != nil || doc["api_url"] != nil || doc["api_key"] != nil)
	if legacy {
		version = 1
	}
	if !versioned && !legacy {
		version = 4
	}
	if version < 1 || version > 4 {
		return "", invalidProviderConfig()
	}
	family := "custom"
	uri := ensureOpenAIV1BaseURL(base)
	if anthropic {
		family = "anthropic"
		uri = stripTrailingV1(base)
	}
	set := func(table, k string, v any) {
		if err == nil {
			raw, err = formats.PatchTOMLKey(raw, table, k, v)
		}
	}
	if version == 1 {
		prov := "openai"
		if anthropic {
			prov = "anthropic"
		}
		set("", "default_provider", prov)
		set("", "default_model", model)
		set("", "api_url", uri)
		set("", "api_key", key)
		return raw, err
	}
	if version == 2 {
		// A V2 file has a single provider selector. It cannot target one of several V3 agents.
		if len(mapField(doc, "agents")) > 0 {
			return "", invalidProviderConfig()
		}
		set("providers", "fallback", family)
		table := "providers.models." + family
		set(table, "uri", uri)
		set(table, "api_key", key)
		set(table, "model", model)
		return raw, err
	}
	if !versioned {
		set("", "schema_version", 4)
	}
	alias := zeroClawAlias(doc, selected, family)
	path := formats.FormatTOMLTablePath([]string{"providers", "models", family, alias})
	set(path, "uri", uri)
	set(path, "model", model)
	set(path, "api_key", key)
	set(formats.FormatTOMLTablePath([]string{"agents", selected}), "model_provider", family+"."+alias)
	if err != nil {
		return "", err
	}
	next, err := formats.ParseTOML(raw)
	if err != nil {
		return "", err
	}
	if stringField(mapField(mapField(next, "agents"), selected), "model_provider") != family+"."+alias {
		return "", invalidProviderConfig()
	}
	return raw, nil
}
