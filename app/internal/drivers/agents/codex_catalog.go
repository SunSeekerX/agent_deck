package registry

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

const CodexCatalogVersion = "0.178.0"

// Codex decodes the entire catalog before filtering its picker.
type CodexCatalogModel struct {
	Slug       string   `json:"slug"`
	Name       *string  `json:"display_name"`
	Visibility string   `json:"visibility"`
	API        *bool    `json:"supported_in_api"`
	Priority   *int32   `json:"priority"`
	Shell      string   `json:"shell_type"`
	Verbosity  *bool    `json:"support_verbosity"`
	Tools      []string `json:"experimental_supported_tools"`
	Truncation *struct {
		Mode  string  `json:"mode"`
		Limit *uint64 `json:"limit"`
	} `json:"truncation_policy"`
	Levels []struct {
		Effort      string  `json:"effort"`
		Description *string `json:"description"`
	} `json:"supported_reasoning_levels"`
	Instructions *string `json:"base_instructions"`
	Messages     *struct {
		Template *string `json:"instructions_template"`
	} `json:"model_messages"`
	ContextWindow int64 `json:"context_window"`
}

func ParseCodexCatalog(raw []byte) ([]CodexCatalogModel, bool) {
	var doc struct {
		Models []CodexCatalogModel `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Models == nil {
		return nil, false
	}
	visible := doc.Models[:0]
	for _, m := range doc.Models {
		if m.Slug == "" || m.Name == nil || m.API == nil || m.Priority == nil || m.Shell == "" || m.Verbosity == nil || m.Tools == nil || m.Levels == nil ||
			m.Truncation == nil || m.Truncation.Limit == nil || (m.Truncation.Mode != "tokens" && m.Truncation.Mode != "bytes") ||
			(m.Instructions == nil && (m.Messages == nil || m.Messages.Template == nil)) {
			return nil, false
		}
		switch m.Shell {
		case "default", "local", "shell_command", "unified_exec", "disabled":
		default:
			return nil, false
		}
		for _, level := range m.Levels {
			if level.Effort == "" || level.Description == nil {
				return nil, false
			}
		}
		switch m.Visibility {
		case "list":
			if *m.API {
				visible = append(visible, m)
			}
		case "hide", "none":
		default:
			return nil, false
		}
	}
	sort.SliceStable(visible, func(i, j int) bool { return *visible[i].Priority < *visible[j].Priority })
	return visible, true
}

func CodexCatalogProbeURL(raw, version string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_version", version)
	u.RawQuery = q.Encode()
	return u.String()
}

func SameModelEndpoint(a, b string) bool {
	normalize := func(raw string) string {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return raw
		}
		u.Host = strings.ToLower(u.Host)
		u.Path = strings.TrimRight(u.Path, "/")
		u.RawPath = strings.TrimRight(u.RawPath, "/")
		return u.String()
	}
	return normalize(a) == normalize(b)
}
