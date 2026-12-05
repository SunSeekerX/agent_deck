package appcfg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// SectionFactory returns a default configuration value for a registered domain module section.
type SectionFactory func() any

var (
	sectionMu       sync.RWMutex
	sectionRegistry = map[string]SectionFactory{}
)

// RegisterSection registers a default factory for a domain configuration section under [modules.<name>].
func RegisterSection(name string, factory SectionFactory) {
	key := strings.TrimSpace(name)
	if key == "" || factory == nil {
		return
	}
	sectionMu.Lock()
	sectionRegistry[key] = factory
	sectionMu.Unlock()
}

// RegisteredSections returns the sorted names of all registered domain configuration sections.
func RegisteredSections() []string {
	sectionMu.RLock()
	out := make([]string, 0, len(sectionRegistry))
	for k := range sectionRegistry {
		out = append(out, k)
	}
	sectionMu.RUnlock()
	sort.Strings(out)
	return out
}

// DecodeSection decodes cfg.Modules[name] into T, seeded with defaults from the registered SectionFactory if present.
func DecodeSection[T any](cfg *Config, name string) (T, error) {
	var zero T
	key := strings.TrimSpace(name)
	if key == "" {
		return zero, fmt.Errorf("config section name cannot be empty")
	}

	sectionMu.RLock()
	factory := sectionRegistry[key]
	sectionMu.RUnlock()

	out := zero
	if factory != nil {
		if def := factory(); def != nil {
			if typed, ok := def.(T); ok {
				out = typed
			} else if ptr, ok := def.(*T); ok && ptr != nil {
				out = *ptr
			} else {
				raw, err := json.Marshal(def)
				if err != nil {
					return zero, fmt.Errorf("marshal default section %q: %w", key, err)
				}
				if err := json.Unmarshal(raw, &out); err != nil {
					return zero, fmt.Errorf("decode default section %q: %w", key, err)
				}
			}
		}
	}

	if cfg != nil && cfg.Modules != nil {
		if rawMap, ok := cfg.Modules[key]; ok && len(rawMap) > 0 {
			raw, err := json.Marshal(rawMap)
			if err != nil {
				return zero, fmt.Errorf("marshal config section %q: %w", key, err)
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				return zero, fmt.Errorf("decode config section %q: %w", key, err)
			}
		}
	}
	return out, nil
}

// EncodeSection encodes val into cfg.Modules[name] in a TOML-safe map[string]any form.
func EncodeSection(cfg *Config, name string, val any) error {
	if cfg == nil {
		return fmt.Errorf("config cannot be nil")
	}
	key := strings.TrimSpace(name)
	if key == "" {
		return fmt.Errorf("config section name cannot be empty")
	}
	if val == nil {
		if cfg.Modules != nil {
			delete(cfg.Modules, key)
		}
		return nil
	}

	raw, err := json.Marshal(val)
	if err != nil {
		return fmt.Errorf("marshal config section %q: %w", key, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var decoded map[string]any
	if err := dec.Decode(&decoded); err != nil {
		return fmt.Errorf("encode config section %q as object: %w", key, err)
	}

	norm := normalizeSectionMap(decoded)
	if cfg.Modules == nil {
		cfg.Modules = make(map[string]map[string]any)
	}
	cfg.Modules[key] = norm
	return nil
}

func normalizeSectionMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		if nv, ok := normalizeSectionValue(v); ok {
			out[k] = nv
		}
	}
	return out
}

func normalizeSectionValue(v any) (any, bool) {
	if v == nil {
		return nil, false
	}
	switch val := v.(type) {
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i, true
		}
		if f, err := val.Float64(); err == nil {
			return f, true
		}
		return val.String(), true
	case map[string]any:
		return normalizeSectionMap(val), true
	case []any:
		out := make([]any, 0, len(val))
		for _, item := range val {
			if nv, ok := normalizeSectionValue(item); ok {
				out = append(out, nv)
			}
		}
		return out, true
	default:
		return val, true
	}
}

func cloneModuleSections(src map[string]map[string]any) map[string]map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]map[string]any, len(src))
	for k, sec := range src {
		if sec == nil {
			out[k] = nil
			continue
		}
		out[k] = cloneSectionMap(sec)
	}
	return out
}

func cloneSectionMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneSectionAny(v)
	}
	return out
}

func cloneSectionAny(v any) any {
	switch val := v.(type) {
	case map[string]any:
		return cloneSectionMap(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = cloneSectionAny(item)
		}
		return cp
	case []string:
		return append([]string(nil), val...)
	default:
		return val
	}
}
