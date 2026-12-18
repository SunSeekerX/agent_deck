package registry

import (
	"errors"
	"os"
	"strings"

	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
)

func readOptionalConfig(path, fallback string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return fallback, nil
	}
	if err != nil {
		return "", err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return fallback, nil
	}
	return string(b), nil
}

func invalidProviderConfig() error {
	return i18n.NewError("t_err_provider_config_shape", "The active provider cannot be determined safely. Check the configuration file.", nil, nil)
}

// A scalar at an intermediate path must not be replaced by a synthetic object.
func checkedChild(parent map[string]any, key string) (map[string]any, error) {
	if v, found := parent[key]; found {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, invalidProviderConfig()
		}
		return m, nil
	}
	m := map[string]any{}
	parent[key] = m
	return m, nil
}

type providerPatch struct {
	path  []string
	value any
}

func patchProviderFields(raw string, fields []providerPatch) (string, error) {
	obj, err := formats.ParseJSONObject(raw)
	if err != nil {
		return "", err
	}
	for _, f := range fields {
		current := obj
		for _, segment := range f.path[:len(f.path)-1] {
			current, err = checkedChild(current, segment)
			if err != nil {
				return "", err
			}
		}
		k := f.path[len(f.path)-1]
		if _, ok := f.value.(string); ok && current[k] != nil {
			if _, ok := current[k].(string); !ok {
				return "", invalidProviderConfig()
			}
		}
		raw, err = patchJSONCPath(raw, f.path, f.value)
		if err != nil {
			return "", err
		}
		current[k] = f.value
	}
	return raw, nil
}

func patchOpenCodeFamily(raw, provider, model, small, baseURL, key, npm, name string, kilo, updateConnection bool) (string, error) {
	obj, err := formats.ParseJSONObject(raw)
	if err != nil {
		return "", err
	}
	cur := mapField(mapField(obj, "provider"), provider)
	var patches []providerPatch
	set := func(value any, path ...string) { patches = append(patches, providerPatch{path, value}) }
	if kilo && obj["$schema"] == nil {
		set("https://app.kilo.ai/config.json", "$schema")
	}
	if updateConnection {
		set(npm, "provider", provider, "npm")
		set(name, "provider", provider, "name")
		set(baseURL, "provider", provider, "options", "baseURL")
		set(key, "provider", provider, "options", "apiKey")
	}
	models := mapField(cur, "models")
	for i, id := range []string{model, small} {
		if id == "" || i > 0 && id == model {
			continue
		}
		if _, ok := models[id]; ok {
			continue
		}
		m := map[string]any{"name": id}
		if kilo {
			limit := 64000
			if i > 0 {
				limit = 32000
			}
			m["attachment"] = true
			m["limit"] = map[string]any{"context": 200000, "output": limit}
		}
		set(m, "provider", provider, "models", id)
	}
	set(provider+"/"+model, "model")
	if small != "" {
		set(provider+"/"+small, "small_model")
	}
	return patchProviderFields(raw, patches)
}
