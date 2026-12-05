package registry

import (
	"strings"

	"agent_deck/internal/kit/formats"
)

func normalizeCodexAuthMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "apikey", "api-key", "api_key":
		return "api_key"
	case "chatgpt", "chatgptauthtokens", "oauth":
		return "chatgpt"
	case "none", "no_auth":
		return "none"
	default:
		return strings.ToLower(strings.TrimSpace(mode))
	}
}

func codexRequiresOpenAIAuth(providerID string, provider map[string]any) bool {
	if required, ok := provider["requires_openai_auth"].(bool); ok {
		return required
	}
	return providerID == "" || providerID == "openai"
}

func clearCodexProviderCredentials(src, table string, values map[string]any) (string, error) {
	var err error
	for _, key := range []string{"env_key", "env_key_instructions", "experimental_bearer_token", "auth", "gateway_oauth", "aws", "http_headers", "env_http_headers", "query_params"} {
		src, err = deleteCodexProviderValue(src, table, key, values[key])
		if err != nil {
			return "", err
		}
	}
	return src, nil
}

func deleteCodexProviderValue(src, table, key string, value any) (string, error) {
	childTable := table + "." + formatTOMLSegment(key)
	var err error
	src, err = formats.DeleteTOMLTable(src, childTable)
	if err != nil {
		return "", err
	}
	if nested, ok := value.(map[string]any); ok {
		for child, v := range nested {
			if _, isTable := v.(map[string]any); !isTable {
				continue
			}
			src, err = deleteCodexProviderValue(src, childTable, child, v)
			if err != nil {
				return "", err
			}
		}
	}
	return formats.DeleteTOMLKey(src, table, key)
}
