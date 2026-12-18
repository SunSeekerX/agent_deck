package syncmgr

import (
	"path/filepath"
	"runtime"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	registry "agent_deck/internal/drivers/agents"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"gopkg.in/yaml.v3"
)

const dshMCPPluginID = "@deepseek-ai/dsh-mcp-manager"

func resolveFirstExistingHome(env envscan.Environment, rels ...[]string) string {
	var fallback string
	for i, parts := range rels {
		p := env.JoinHome(parts...)
		if p == "" {
			continue
		}
		if i == 0 {
			fallback = p
		}
		if fileExists(p) {
			return p
		}
	}
	return fallback
}

func resolveXDGJSONCPreferred(env envscan.Environment, dir, base string) (string, formats.Format, bool) {
	jsoncPath := env.JoinXDGConfig(dir, base+".jsonc")
	jsonPath := env.JoinXDGConfig(dir, base+".json")
	if jsoncPath == "" && jsonPath == "" {
		return "", "", false
	}
	if jsoncPath != "" && fileExists(jsoncPath) {
		return jsoncPath, formats.FormatJSONC, true
	}
	if jsonPath != "" && fileExists(jsonPath) {
		return jsonPath, formats.FormatJSON, true
	}
	if jsoncPath != "" {
		return jsoncPath, formats.FormatJSONC, true
	}
	return jsonPath, formats.FormatJSON, jsonPath != ""
}

func resolveXDGJSONPreferred(env envscan.Environment, dir, base string) (string, formats.Format, bool) {
	jsonPath := env.JoinXDGConfig(dir, base+".json")
	jsoncPath := env.JoinXDGConfig(dir, base+".jsonc")
	if jsonPath == "" && jsoncPath == "" {
		return "", "", false
	}
	if jsonPath != "" && fileExists(jsonPath) {
		return jsonPath, formats.FormatJSON, true
	}
	if jsoncPath != "" && fileExists(jsoncPath) {
		return jsoncPath, formats.FormatJSONC, true
	}
	if jsonPath != "" {
		return jsonPath, formats.FormatJSON, true
	}
	return jsoncPath, formats.FormatJSONC, jsoncPath != ""
}

func ecosystemMCPTargetPath(normAgent string, env envscan.Environment) (string, formats.Format, bool) {
	switch normAgent {
	// 3 existing catalog agents whose MCP targets were previously missing
	case "mcode", "warp_cli", "nanocoder":
		p := registry.AgentFilePath(env, normAgent, "mcp")
		return p, formats.FormatJSON, p != ""
	case "dsh":
		p := resolveFirstExistingHome(env,
			[]string{".dsh", "profiles", "web", "cordis.patch.yml"},
			[]string{".dsh", "profiles", "desktop", "cordis.patch.yml"},
		)
		return p, formats.FormatYAML, p != ""
	case "amazon_q":
		p := env.JoinHome(".aws", "amazonq", "mcp.json")
		return p, formats.FormatJSON, p != ""

	// Standard JSON mcpServers targets
	case "droid":
		p := env.JoinHome(".factory", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "qwen_code":
		p := env.JoinHome(".qwen", "settings.json")
		return p, formats.FormatJSON, p != ""
	case "forge":
		p := env.JoinHome(".forge", ".mcp.json")
		return p, formats.FormatJSON, p != ""
	case "kode":
		p := env.JoinHome(".kode.json")
		return p, formats.FormatJSON, p != ""
	case "trae":
		p := env.JoinHome(".trae", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "qoder":
		p := env.JoinHome(".qoder", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "jetbrains":
		p := env.JoinHome(".jetbrains", "mcp", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "warp":
		p := resolveFirstExistingHome(env,
			[]string{".warp", ".mcp.json"},
			[]string{".warp-oss", ".mcp.json"},
		)
		return p, formats.FormatJSON, p != ""
	case "auggie":
		p := env.JoinHome(".augment", "settings.json")
		return p, formats.FormatJSON, p != ""
	case "junie":
		p := resolveFirstExistingHome(env,
			[]string{".junie", "mcp", "mcp.json"},
			[]string{".junie", "mcp.json"},
		)
		return p, formats.FormatJSON, p != ""
	case "comate":
		p := env.JoinHome(".comate", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "codebuff":
		p := env.JoinHome(".agents", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "void":
		p := env.JoinHome(".void-editor", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "jcode":
		p := env.JoinHome(".jcode", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "claw_code":
		p := env.JoinHome(".claw", "settings.json")
		return p, formats.FormatJSON, p != ""
	case "codewhale":
		p := env.JoinHome(".codewhale", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "ante":
		p := env.JoinHome(".ante", "mcp.json")
		return p, formats.FormatJSON, p != ""
	case "fx":
		p := env.JoinHome(".fx", "mcp.json")
		return p, formats.FormatJSON, p != ""

	// Special JSON/JSONC container key / schema targets
	case "crush":
		p := env.JoinXDGConfig("crush", "crush.json")
		return p, formats.FormatJSON, p != ""
	case "kilo_cli":
		return resolveXDGJSONCPreferred(env, "kilo", "kilo")
	case "mimo_code":
		return resolveXDGJSONCPreferred(env, "mimocode", "mimocode")
	case "amp":
		return resolveXDGJSONPreferred(env, "amp", "settings")
	case "openharness":
		p := env.JoinHome(".openharness", "settings.json")
		return p, formats.FormatJSON, p != ""
	case "nanobot":
		p := env.JoinHome(".nanobot", "config.json")
		return p, formats.FormatJSON, p != ""

	// TOML targets
	case "openinterpreter":
		p := env.JoinHome(".openinterpreter", "config.toml")
		return p, formats.FormatTOML, p != ""
	case "every_code":
		p := env.JoinHome(".code", "config.toml")
		return p, formats.FormatTOML, p != ""
	case "zeroclaw":
		p := env.JoinHome(".zeroclaw", "config.toml")
		return p, formats.FormatTOML, p != ""
	case "mistral_vibe":
		p := env.JoinHome(".vibe", "config.toml")
		return p, formats.FormatTOML, p != ""
	case "gptme":
		p := env.JoinXDGConfig("gptme", "config.toml")
		return p, formats.FormatTOML, p != ""

	// YAML targets
	case "trae_cli":
		p := env.JoinHome(".trae", "trae_config.yaml")
		return p, formats.FormatYAML, p != ""
	default:
		return "", "", false
	}
}

func ecosystemAgentDisplayName(normAgent string) string {
	switch normAgent {
	case "mcode":
		return "MCode"
	case "dsh":
		return "DeepSeek Harness"
	case "amazon_q":
		return "Amazon Q Developer"
	case "droid":
		return "Factory Droid"
	case "qwen_code":
		return "Qwen Code"
	case "forge":
		return "Forge Code"
	case "kode":
		return "Kode"
	case "trae":
		return "Trae"
	case "trae_cli":
		return "Trae CLI"
	case "qoder":
		return "Qoder"
	case "jetbrains":
		return "JetBrains AI"
	case "warp_cli":
		return "Warp CLI"
	case "warp":
		return "Warp"
	case "auggie":
		return "Auggie"
	case "junie":
		return "JetBrains Junie"
	case "comate":
		return "Baidu Comate"
	case "codebuff":
		return "Codebuff"
	case "void":
		return "Void Editor"
	case "nanocoder":
		return "Nanocoder"
	case "jcode":
		return "JCode"
	case "claw_code":
		return "Claw Code"
	case "codewhale":
		return "CodeWhale"
	case "ante":
		return "Ante"
	case "fx":
		return "FX"
	case "crush":
		return "Crush"
	case "kilo_cli":
		return "Kilo CLI"
	case "mimo_code":
		return "MiMo Code"
	case "amp":
		return "Amp"
	case "openharness":
		return "OpenHarness"
	case "nanobot":
		return "Nanobot"
	case "openinterpreter":
		return "Open Interpreter"
	case "every_code":
		return "Every Code"
	case "zeroclaw":
		return "ZeroClaw"
	case "mistral_vibe":
		return "Mistral Vibe"
	case "gptme":
		return "gptme"
	default:
		return ""
	}
}

// --- Nested JSON MCP Container Helpers (e.g. nanobot tools.mcpServers) ---

func jsonMCPContainerPath(agentID string, root map[string]any) []string {
	if agentID == "nanobot" {
		return []string{"tools", "mcpServers"}
	}
	if agentID == "jcode" || agentID == "codewhale" {
		if _, ok := root["servers"]; ok {
			if _, dup := root["mcpServers"]; dup {
				return nil
			}
			return []string{"servers"}
		}
	}
	return []string{jsonMCPContainerKey(agentID)}
}

func jsonMCPContainerPathKey(path []string) string {
	return strings.Join(path, "\x00")
}

func lookupJSONMCPContainer(root map[string]any, path []string, errKey string) (map[string]any, bool, error) {
	if len(path) == 0 {
		return nil, false, i18n.NewError("t_err_mcp_duplicate_alias", "Both servers and mcpServers exist. Merge them into one key before syncing.", nil, nil)
	}
	if root == nil {
		return nil, false, nil
	}
	cur := root
	for i, seg := range path {
		val, exists := cur[seg]
		if !exists || val == nil {
			return nil, false, nil
		}
		casted, ok := val.(map[string]any)
		if !ok {
			field := strings.Join(path[:i+1], ".")
			if errKey == "t_err_sync_mcp_field_not_object" {
				return nil, false, i18n.NewError("t_err_sync_mcp_field_not_object", "Field {field} is not a JSON object", i18n.Args{"field": field}, nil)
			}
			return nil, false, i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": field}, nil)
		}
		if i == len(path)-1 {
			return casted, true, nil
		}
		cur = casted
	}
	return nil, false, nil
}

// --- DeepSeek Harness (dsh) Cordis YAML Sequence MCP Parser & Writer ---

func parseDSHYAMLMCP(raw string) ([]parsedMCPEntry, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, nil
	}
	rootSeq := doc.Content[0]
	if rootSeq.Kind == yaml.ScalarNode && (rootSeq.Tag == "!!null" || strings.TrimSpace(rootSeq.Value) == "") {
		return nil, nil
	}
	if rootSeq.Kind != yaml.SequenceNode {
		return nil, i18n.NewError("t_err_formats_yaml_syntax", "YAML root must be a sequence", nil, nil)
	}

	pluginNode := findDSHMCPPluginNode(rootSeq)
	if pluginNode == nil {
		return nil, nil
	}
	cfgNode := yamlMapLookup(pluginNode, "config")
	if cfgNode == nil || cfgNode.Kind != yaml.MappingNode {
		return nil, nil
	}
	serversNode := yamlMapLookup(cfgNode, "servers")
	if serversNode == nil || serversNode.Kind != yaml.MappingNode {
		return nil, nil
	}

	var serversMap map[string]any
	if err := serversNode.Decode(&serversMap); err != nil {
		return nil, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
	}
	keys := sortedMapKeys(serversMap)
	out := make([]parsedMCPEntry, 0, len(keys))
	for _, id := range keys {
		m, ok := serversMap[id].(map[string]any)
		if !ok || m == nil {
			continue
		}
		if parsed, ok := parseDSHMCPEntry(id, m); ok {
			out = append(out, parsed)
		}
	}
	return out, nil
}

func parseDSHMCPEntry(id string, m map[string]any) (parsedMCPEntry, bool) {
	enabled := true
	if dis, ok := m["disabled"].(bool); ok && dis {
		enabled = false
	}
	if en, ok := m["enabled"].(bool); ok {
		enabled = en
	}
	cmd := strings.TrimSpace(asString(m["command"]))
	rawURL := strings.TrimSpace(asString(m["url"]))
	transport := normalizeTransportName(asString(m["transport"]))
	if transport == "" {
		transport = normalizeTransportName(asString(m["type"]))
	}
	if transport == "" {
		if cmd != "" {
			transport = "stdio"
		} else if rawURL != "" {
			transport = "http"
		}
	}

	srv := appcfg.MCPServerConfig{
		ID:   id,
		Name: id,
	}
	switch transport {
	case "stdio":
		if cmd == "" {
			return parsedMCPEntry{}, false
		}
		srv.Transport = "stdio"
		srv.Command = cmd
		srv.Args = asStringSlice(m["args"])
		srv.Env = asStringMap(m["env"])
	case "http", "sse":
		if rawURL == "" {
			return parsedMCPEntry{}, false
		}
		srv.Transport = transport
		srv.URL = rawURL
		srv.Headers = asStringMap(m["headers"])
	default:
		return parsedMCPEntry{}, false
	}
	return parsedMCPEntry{server: srv, enabled: enabled}, true
}

func dshYAMLMCPServerExists(raw, serverID string) (bool, error) {
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return false, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return false, nil
	}
	rootSeq := doc.Content[0]
	if rootSeq.Kind == yaml.ScalarNode && (rootSeq.Tag == "!!null" || strings.TrimSpace(rootSeq.Value) == "") {
		return false, nil
	}
	if rootSeq.Kind != yaml.SequenceNode {
		return false, i18n.NewError("t_err_formats_yaml_syntax", "YAML root must be a sequence", nil, nil)
	}
	pluginNode := findDSHMCPPluginNode(rootSeq)
	if pluginNode == nil {
		return false, nil
	}
	cfgNode := yamlMapLookup(pluginNode, "config")
	if cfgNode == nil || cfgNode.Kind != yaml.MappingNode {
		return false, nil
	}
	serversNode := yamlMapLookup(cfgNode, "servers")
	if serversNode == nil || serversNode.Kind != yaml.MappingNode {
		return false, nil
	}
	return yamlMapLookup(serversNode, serverID) != nil, nil
}

func applyDSHYAMLMCPChange(raw, serverID string, server appcfg.MCPServerConfig, enabled bool) (string, bool, error) {
	var doc yaml.Node
	if strings.TrimSpace(raw) == "" {
		if !enabled {
			return raw, false, nil
		}
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.SequenceNode, Tag: "!!seq"},
			},
		}
	} else {
		if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
			return "", false, i18n.NewError("t_err_formats_yaml_syntax", "YAML syntax error", nil, err)
		}
		if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
			if !enabled {
				return raw, false, nil
			}
			doc = yaml.Node{
				Kind: yaml.DocumentNode,
				Content: []*yaml.Node{
					{Kind: yaml.SequenceNode, Tag: "!!seq"},
				},
			}
		}
	}

	rootSeq := doc.Content[0]
	if rootSeq.Kind == yaml.ScalarNode && (rootSeq.Tag == "!!null" || strings.TrimSpace(rootSeq.Value) == "") {
		if !enabled {
			return raw, false, nil
		}
		rootSeq.Kind = yaml.SequenceNode
		rootSeq.Tag = "!!seq"
		rootSeq.Value = ""
		rootSeq.Content = nil
	}
	if rootSeq.Kind != yaml.SequenceNode {
		return "", false, i18n.NewError("t_err_formats_yaml_syntax", "YAML root must be a sequence", nil, nil)
	}

	pluginNode := findDSHMCPPluginNode(rootSeq)
	if !enabled {
		if pluginNode == nil {
			return raw, false, nil
		}
		cfgNode := yamlMapLookup(pluginNode, "config")
		if cfgNode == nil || cfgNode.Kind != yaml.MappingNode {
			return raw, false, nil
		}
		serversNode := yamlMapLookup(cfgNode, "servers")
		if serversNode == nil || serversNode.Kind != yaml.MappingNode {
			return raw, false, nil
		}
		if !yamlMapDeleteKey(serversNode, serverID) {
			return raw, false, nil
		}
		out, err := encodeYAMLNode(&doc)
		return out, true, err
	}

	if pluginNode == nil {
		pluginNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlMapSetNode(pluginNode, "id", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: dshMCPPluginID})
		rootSeq.Content = append(rootSeq.Content, pluginNode)
	}

	cfgNode := yamlMapLookup(pluginNode, "config")
	if cfgNode == nil || isYAMLNullScalar(cfgNode) {
		cfgNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlMapSetNode(pluginNode, "config", cfgNode)
	} else if cfgNode.Kind != yaml.MappingNode {
		return "", false, i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": "config"}, nil)
	}

	serversNode := yamlMapLookup(cfgNode, "servers")
	if serversNode == nil || isYAMLNullScalar(serversNode) {
		serversNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		yamlMapSetNode(cfgNode, "servers", serversNode)
	} else if serversNode.Kind != yaml.MappingNode {
		return "", false, i18n.NewError("t_err_sync_mcp_container_not_object", "Field {field} in config file is not an object; overwrite refused", i18n.Args{"field": "config.servers"}, nil)
	}

	var existingMap map[string]any
	if prev := yamlMapLookup(serversNode, serverID); prev != nil {
		_ = prev.Decode(&existingMap)
	}
	entry, err := buildDSHYAMLMCPEntry(server, existingMap)
	if err != nil {
		return "", false, err
	}
	entryNode, err := toYAMLNode(entry)
	if err != nil {
		return "", false, err
	}
	yamlMapSetNode(serversNode, serverID, entryNode)
	out, err := encodeYAMLNode(&doc)
	return out, true, err
}

func buildDSHYAMLMCPEntry(server appcfg.MCPServerConfig, existing map[string]any) (map[string]any, error) {
	transport := effectiveTransport(server)
	entry := make(map[string]any)
	for k, v := range existing {
		if isManagedMCPTransportField(k) {
			continue
		}
		entry[k] = v
	}
	entry["enabled"] = true
	switch transport {
	case "stdio":
		entry["transport"] = "stdio"
		entry["command"] = server.Command
		if len(server.Args) > 0 {
			entry["args"] = append([]string{}, server.Args...)
		}
		if len(server.Env) > 0 {
			entry["env"] = cloneStringMap(server.Env)
		}
	case "http":
		entry["transport"] = "streamable-http"
		entry["url"] = server.URL
		if len(server.Headers) > 0 {
			entry["headers"] = cloneStringMap(server.Headers)
		}
	case "sse":
		entry["transport"] = "sse"
		entry["url"] = server.URL
		if len(server.Headers) > 0 {
			entry["headers"] = cloneStringMap(server.Headers)
		}
	default:
		return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
	}
	return entry, nil
}

func findDSHMCPPluginNode(seq *yaml.Node) *yaml.Node {
	if seq == nil || seq.Kind != yaml.SequenceNode {
		return nil
	}
	for _, item := range seq.Content {
		if item == nil || item.Kind != yaml.MappingNode {
			continue
		}
		if idNode := yamlMapLookup(item, "id"); idNode != nil && strings.TrimSpace(idNode.Value) == dshMCPPluginID {
			return item
		}
	}
	return nil
}

func isYAMLNullScalar(n *yaml.Node) bool {
	return n != nil && n.Kind == yaml.ScalarNode && (n.Tag == "!!null" || strings.TrimSpace(n.Value) == "")
}

// --- Trae CLI YAML MCP Parser (http_url for HTTP, url for SSE, command/args/env for stdio) ---

func parseTraeCLIMCPYAML(serversMap map[string]any) []parsedMCPEntry {
	keys := sortedMapKeys(serversMap)
	out := make([]parsedMCPEntry, 0, len(keys))
	for _, id := range keys {
		m, ok := serversMap[id].(map[string]any)
		if !ok || m == nil {
			continue
		}
		enabled := true
		if dis, ok := m["disabled"].(bool); ok && dis {
			enabled = false
		}
		if en, ok := m["enabled"].(bool); ok {
			enabled = en
		}
		cmd := strings.TrimSpace(asString(m["command"]))
		httpURL := strings.TrimSpace(asString(m["http_url"]))
		if httpURL == "" {
			httpURL = strings.TrimSpace(asString(m["httpUrl"]))
		}
		rawURL := strings.TrimSpace(asString(m["url"]))
		rawType := normalizeTransportName(asString(m["type"]))
		if rawType == "" {
			rawType = normalizeTransportName(asString(m["transport"]))
		}

		srv := appcfg.MCPServerConfig{
			ID:   id,
			Name: id,
		}
		switch {
		case httpURL != "":
			srv.Transport = "http"
			srv.URL = httpURL
			srv.Headers = asStringMap(m["headers"])
		case cmd != "":
			srv.Transport = "stdio"
			srv.Command = cmd
			srv.Args = asStringSlice(m["args"])
			srv.Env = asStringMap(m["env"])
		case rawURL != "":
			if rawType == "http" {
				srv.Transport = "http"
			} else {
				srv.Transport = "sse"
			}
			srv.URL = rawURL
			srv.Headers = asStringMap(m["headers"])
		default:
			continue
		}
		out = append(out, parsedMCPEntry{server: srv, enabled: enabled})
	}
	return out
}

// --- TOML Array-of-Tables MCP Support (mistral_vibe [[mcp_servers]], gptme [[mcp.servers]]) ---

func isTOMLArrayMCPAgent(agentID string) bool {
	return agentID == "mistral_vibe" || agentID == "gptme" || agentID == "zeroclaw"
}

func tomlArrayMCPPath(agentID string) ([]string, string) {
	switch agentID {
	case "gptme", "zeroclaw":
		return []string{"mcp", "servers"}, "mcp.servers"
	default:
		return []string{"mcp_servers"}, "mcp_servers"
	}
}

func extractTOMLTableSlice(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if m, ok := item.(map[string]any); ok && m != nil {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func lookupTOMLArrayTables(agentID string, root map[string]any) []map[string]any {
	if root == nil {
		return nil
	}
	switch agentID {
	case "gptme", "zeroclaw":
		mcpMap, ok := root["mcp"].(map[string]any)
		if !ok {
			return nil
		}
		return extractTOMLTableSlice(mcpMap["servers"])
	case "mistral_vibe":
		return extractTOMLTableSlice(root["mcp_servers"])
	default:
		return nil
	}
}

func parseTOMLArrayAgentMCP(agentID string, root map[string]any) []parsedMCPEntry {
	items := lookupTOMLArrayTables(agentID, root)
	if len(items) == 0 {
		return nil
	}
	out := make([]parsedMCPEntry, 0, len(items))
	for _, m := range items {
		id := strings.TrimSpace(asString(m["name"]))
		if id == "" {
			id = strings.TrimSpace(asString(m["id"]))
		}
		if id == "" {
			continue
		}
		enabled := true
		if dis, ok := m["disabled"].(bool); ok && dis {
			enabled = false
		}
		if en, ok := m["enabled"].(bool); ok {
			enabled = en
		}
		cmd := strings.TrimSpace(asString(m["command"]))
		args := asStringSlice(m["args"])
		if agentID == "mistral_vibe" && cmd == "" {
			if argv := asStringSlice(m["command"]); len(argv) > 0 {
				cmd = argv[0]
				args = append(argv[1:], args...)
			}
		}
		rawURL := strings.TrimSpace(asString(m["url"]))
		transport := normalizeTransportName(asString(m["transport"]))
		if transport == "" {
			transport = normalizeTransportName(asString(m["type"]))
		}
		if transport == "" {
			if rawURL != "" {
				transport = "http"
			} else if cmd != "" {
				transport = "stdio"
			}
		}

		srv := appcfg.MCPServerConfig{
			ID:   id,
			Name: id,
		}
		switch transport {
		case "stdio":
			if cmd == "" {
				continue
			}
			srv.Transport = "stdio"
			srv.Command = cmd
			srv.Args = args
			srv.Env = asStringMap(m["env"])
		case "http", "sse":
			if rawURL == "" {
				continue
			}
			srv.Transport = transport
			srv.URL = rawURL
			headers := asStringMap(m["headers"])
			if len(headers) == 0 {
				headers = asStringMap(m["http_headers"])
			}
			if auth, ok := m["auth"].(map[string]any); ok && agentID == "mistral_vibe" {
				headers = asStringMap(auth["headers"])
			}
			srv.Headers = headers
		default:
			continue
		}
		out = append(out, parsedMCPEntry{server: srv, enabled: enabled})
	}
	return out
}

func tomlArrayMCPEntryExists(agentID string, root map[string]any, serverID string) bool {
	for _, m := range lookupTOMLArrayTables(agentID, root) {
		name := strings.TrimSpace(asString(m["name"]))
		if name == "" {
			name = strings.TrimSpace(asString(m["id"]))
		}
		if name == serverID {
			return true
		}
	}
	return false
}

type tomlArrayBlock struct {
	start      int
	contentEnd int
	rawEnd     int
	name       string
	entry      map[string]any
}

func parseTOMLHeaderWithKind(line string) (segs []string, isArray bool, ok bool) {
	trimmed := strings.TrimSpace(stripTOMLLineComment(line))
	if len(trimmed) < 3 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return nil, false, false
	}
	if strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]]") && len(trimmed) >= 5 {
		parts := splitTOMLHeaderSegments(strings.TrimSpace(trimmed[2 : len(trimmed)-2]))
		return parts, true, len(parts) > 0
	}
	parts := splitTOMLHeaderSegments(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
	return parts, false, len(parts) > 0
}

func tomlSegmentsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func findTOMLArrayBlocks(agentID string, lines []string, targetPath []string) []tomlArrayBlock {
	var blocks []tomlArrayBlock
	for i := 0; i < len(lines); {
		segs, isArr, ok := parseTOMLHeaderWithKind(lines[i])
		if !ok || !isArr || !tomlSegmentsEqual(segs, targetPath) {
			i++
			continue
		}
		start := i
		j := i + 1
		for j < len(lines) {
			nextSegs, nextArr, nextOK := parseTOMLHeaderWithKind(lines[j])
			if nextOK {
				// Only single-bracket subtables strictly nested under targetPath belong to this array element.
				if !nextArr && len(nextSegs) > len(targetPath) && hasTOMLPathPrefix(nextSegs, targetPath) {
					j++
					continue
				}
				break
			}
			j++
		}
		contentEnd := j
		for contentEnd > start && strings.TrimSpace(lines[contentEnd-1]) == "" {
			contentEnd--
		}
		block := tomlArrayBlock{
			start:      start,
			contentEnd: contentEnd,
			rawEnd:     j,
		}
		if parsed, err := formats.ParseTOML(strings.Join(lines[start:contentEnd], "\n")); err == nil {
			if items := lookupTOMLArrayTables(agentID, parsed); len(items) > 0 {
				block.entry = items[0]
				name := strings.TrimSpace(asString(items[0]["name"]))
				if name == "" {
					name = strings.TrimSpace(asString(items[0]["id"]))
				}
				block.name = name
			}
		}
		blocks = append(blocks, block)
		i = j
	}
	return blocks
}

func applyTOMLArrayMCPChange(agentID, raw, serverID string, server appcfg.MCPServerConfig, enabled bool) (string, bool, error) {
	if strings.TrimSpace(raw) != "" {
		if _, err := formats.ParseTOML(raw); err != nil {
			return "", false, err
		}
	}

	lineEnding := "\n"
	if strings.Contains(raw, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	var lines []string
	if strings.TrimSpace(normalized) != "" {
		lines = strings.Split(normalized, "\n")
	}

	targetPath, headerPath := tomlArrayMCPPath(agentID)
	blocks := findTOMLArrayBlocks(agentID, lines, targetPath)

	var matchedIndices []int
	for idx, b := range blocks {
		if b.name == serverID {
			matchedIndices = append(matchedIndices, idx)
		}
	}

	if !enabled {
		if len(matchedIndices) == 0 {
			return raw, false, nil
		}
		// Remove matching blocks from end to start so earlier indices remain valid.
		out := append([]string(nil), lines...)
		for i := len(matchedIndices) - 1; i >= 0; i-- {
			b := blocks[matchedIndices[i]]
			start := b.start
			end := b.rawEnd
			// Drop one leading blank line if removing the trailing block at EOF.
			if end >= len(out) && start > 0 && strings.TrimSpace(out[start-1]) == "" {
				start--
			}
			out = append(out[:start], out[end:]...)
		}
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		result := strings.Join(out, lineEnding)
		if result != "" {
			result += lineEnding
		}
		if err := formats.Validate(formats.FormatTOML, result); err != nil {
			return "", false, err
		}
		return result, true, nil
	}

	var existing map[string]any
	if len(matchedIndices) > 0 {
		existing = blocks[matchedIndices[0]].entry
	}
	renderedBlock, err := renderTOMLArrayMCPBlock(agentID, headerPath, serverID, server, existing)
	if err != nil {
		return "", false, err
	}

	var out []string
	if len(matchedIndices) > 0 {
		first := blocks[matchedIndices[0]]
		out = make([]string, 0, len(lines)+len(renderedBlock))
		out = append(out, lines[:first.start]...)
		out = append(out, renderedBlock...)
		out = append(out, lines[first.contentEnd:]...)
	} else {
		out = append([]string(nil), lines...)
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(out, renderedBlock...)
	}

	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	result := strings.Join(out, lineEnding)
	if result != "" {
		result += lineEnding
	}
	if err := formats.Validate(formats.FormatTOML, result); err != nil {
		return "", false, err
	}
	return result, true, nil
}

func renderTOMLArrayMCPBlock(agentID, headerPath, serverID string, server appcfg.MCPServerConfig, existing map[string]any) ([]string, error) {
	transport := effectiveTransport(server)
	kv := make(map[string]any)
	if agentID == "mistral_vibe" {
		previous := asStringMap(existing["headers"])
		if auth, ok := existing["auth"].(map[string]any); ok {
			previous = asStringMap(auth["headers"])
		}
		server.Headers = HeadersForEndpoint(asString(existing["url"]), server.URL, previous, server.Headers)
	}

	for k, v := range existing {
		if agentID == "mistral_vibe" && (k == "auth" || k == "api_key_env" || k == "api_key_header" || k == "api_key_format") &&
			(transport != "http" || asString(existing["url"]) != server.URL || len(server.Headers) > 0) {
			continue
		}
		if isManagedMCPTransportField(k) || k == "name" || k == "id" {
			continue
		}
		if sanitized, ok := sanitizeTOMLExtraValue(v); ok {
			kv[k] = sanitized
		}
	}
	if en, ok := existing["enabled"].(bool); ok && !en {
		kv["enabled"] = true
	}

	kv["name"] = serverID
	switch transport {
	case "stdio":
		kv["transport"] = "stdio"
		if agentID == "mistral_vibe" {
			kv["command"] = []string{server.Command}
		} else {
			kv["command"] = server.Command
		}
		if len(server.Args) > 0 {
			kv["args"] = append([]string{}, server.Args...)
		}
		if len(server.Env) > 0 {
			kv["env"] = cloneStringMap(server.Env)
		}
	case "http":
		if agentID == "mistral_vibe" {
			kv["transport"] = "streamable-http"
		} else {
			kv["transport"] = "http"
		}
		kv["url"] = server.URL
		if len(server.Headers) > 0 {
			if agentID == "mistral_vibe" {
				kv["auth"] = map[string]any{"type": "static", "headers": cloneStringMap(server.Headers)}
			} else {
				kv["headers"] = cloneStringMap(server.Headers)
			}
		}
	case "sse":
		if agentID == "mistral_vibe" {
			return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport: {transport}", i18n.Args{"transport": transport}, nil)
		}
		kv["transport"] = "sse"
		kv["url"] = server.URL
		if len(server.Headers) > 0 {
			kv["headers"] = cloneStringMap(server.Headers)
		}
	default:
		return nil, i18n.NewError("t_err_sync_mcp_unsupported_transport", "Unsupported transport type: {transport}", i18n.Args{"transport": transport}, nil)
	}

	rendered, err := formats.UpsertTOMLTable("", headerPath, kv)
	if err != nil {
		return nil, err
	}
	rawLines := strings.Split(strings.TrimRight(strings.ReplaceAll(rendered, "\r\n", "\n"), "\n"), "\n")
	if len(rawLines) > 0 && rawLines[0] == "["+headerPath+"]" {
		rawLines[0] = "[[" + headerPath + "]]"
	}
	return rawLines, nil
}

func sanitizeTOMLExtraValue(v any) (any, bool) {
	switch x := v.(type) {
	case string, bool, int, int32, int64, uint, uint64, float32, float64,
		[]string, []bool, []int, []int64, []float64, map[string]string:
		return x, true
	case time.Time:
		return x.Format(time.RFC3339), true
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			s, ok := sanitizeTOMLExtraValue(item)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			s, ok := sanitizeTOMLExtraValue(item)
			if !ok {
				return nil, false
			}
			out[k] = s
		}
		return out, true
	default:
		return nil, false
	}
}

// --- Shared Catalog Relative Path & Deduplication Helpers ---

func resolveCatalogRelPath(env envscan.Environment, relPath string) string {
	trimmed := strings.TrimSpace(relPath)
	if trimmed == "" {
		return ""
	}
	norm := strings.ReplaceAll(trimmed, `\`, "/")
	norm = strings.TrimPrefix(norm, "~/")
	norm = strings.TrimPrefix(norm, "./")
	norm = strings.TrimPrefix(norm, "/")
	rawSegs := strings.Split(norm, "/")
	segs := make([]string, 0, len(rawSegs))
	for _, s := range rawSegs {
		if s != "" && s != "." {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return ""
	}

	switch {
	case segs[0] == ".config" && len(segs) > 1:
		return env.JoinXDGConfig(segs[1:]...)
	case segs[0] == ".local" && len(segs) >= 3 && segs[1] == "share":
		return env.JoinXDGData(segs[2:]...)
	case strings.EqualFold(segs[0], "AppData") && len(segs) >= 3 && strings.EqualFold(segs[1], "Roaming"):
		return env.JoinAppData(segs[2:]...)
	case strings.EqualFold(segs[0], "AppData") && len(segs) >= 3 && strings.EqualFold(segs[1], "Local"):
		return env.JoinLocalAppData(segs[2:]...)
	case (segs[0] == "Code" || segs[0] == "Code - Insiders") && len(segs) >= 2 && segs[1] == "User":
		return env.JoinAppData(segs...)
	default:
		return env.JoinHome(segs...)
	}
}

func normalizedPathKey(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if clean == "" || clean == "." {
		return ""
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func isEnvRootDir(env envscan.Environment, dir string) bool {
	key := normalizedPathKey(dir)
	if key == "" {
		return true
	}
	roots := []string{
		env.HomeDir,
		env.AppDataDir,
		env.LocalAppDataDir,
		env.XDGConfigDir,
		env.XDGDataDir,
		env.JoinHome(".config"),
		env.JoinHome(".local", "share"),
	}
	for _, r := range roots {
		if r != "" && normalizedPathKey(r) == key {
			return true
		}
	}
	return false
}
