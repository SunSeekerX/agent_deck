package registry

import (
	"bytes"
	"fmt"
	"strings"

	appcfg "agent_deck/internal/core/config"
	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
	"agent_deck/internal/kit/i18n"
	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

var ecosystemQuickstartAppliers = map[string]quickstartTargetApplier{
	"mimo_code":        applyQuickstartOpenCodeFamily,
	"mimo_desktop":     applyQuickstartOpenCodeFamily,
	"mistral_vibe":     applyQuickstartMistralVibe,
	"trae_cli":         applyQuickstartTraeCLI,
	"gptme":            applyQuickstartGptme,
	"nanocoder":        applyQuickstartNanocoder,
	"jcode":            applyQuickstartJCode,
	"claurst":          applyQuickstartClaurst,
	"claw_code":        applyQuickstartClawCode,
	"every_code":       applyQuickstartEveryCode,
	"codewhale":        applyQuickstartCodeWhale,
	"ante":             applyQuickstartAnte,
	"openharness":      applyQuickstartOpenHarness,
	"zeroclaw":         applyQuickstartZeroClaw,
	"zeroclaw_desktop": applyQuickstartZeroClaw,
	"picoclaw":         applyQuickstartPicoClaw,
	"nanobot":          applyQuickstartNanobot,
	"letta_code":       applyQuickstartLettaCode,
}

func resolveNanocoderPath(env envscan.Environment) string {
	return AgentFilePath(env, "nanocoder", "config")
}

func resolveClaurstPath(env envscan.Environment) string {
	if isExistingDir(env.JoinHome(".claurst")) {
		return env.JoinHome(".claurst", "settings.json")
	}
	return env.JoinXDGConfig("claurst", "settings.json")
}

func useAnthropicNoV1(model, rawURL string) bool {
	return looksAnthropicModel(model) && !strings.HasSuffix(strings.TrimRight(strings.TrimSpace(rawURL), "/"), "/v1")
}

func previewOpenCodeFamily(req QuickstartApplyRequest, add func(string)) {
	add(openCodeFamilyPath(req))
}

func openCodeFamilyPath(req QuickstartApplyRequest) string {
	target := normalizeQuickstartTarget(req.TargetID)
	if target == "kilocode" {
		target = "kilo_cli"
	}
	return AgentFilePath(req.Env, target, "config")
}

func applyQuickstartOpenCodeFamily(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := normalizeQuickstartTarget(req.TargetID)
	res := QuickstartApplyResult{TargetID: target}
	path := openCodeFamilyPath(req)
	if req.PreviewPath != "" && path != req.PreviewPath {
		return res, i18n.NewError("t_agents_drawer_external_modified", "Config file changed externally. Reload from disk before saving.", nil, nil)
	}
	raw, err := readOptionalConfig(path, "{}")
	if err != nil {
		return res, err
	}
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	small := firstNonEmpty(strings.TrimSpace(req.FastModel), model)
	provider := sanitizeCodexProviderID(req.ProviderID)
	if provider == "custom" {
		provider = "relay"
	}
	npm, baseURL := "@ai-sdk/openai-compatible", ensureOpenAIV1BaseURL(req.BaseURL)
	isKilo := target == "kilo_cli" || target == "kilocode"
	if QuickstartProtocol(req) == appcfg.ProtocolAnthropicMessages {
		npm = "@ai-sdk/anthropic"
		if !isKilo {
			baseURL = stripTrailingV1(req.BaseURL)
		}
	}
	raw, err = patchOpenCodeFamily(raw, provider, model, small, baseURL, strings.TrimSpace(req.APIKey), npm, firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay"), isKilo, true)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, target, path, formats.Detect(path), raw, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartMistralVibe(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "mistral_vibe"}
	tomlPath := req.Env.JoinHome(".vibe", "config.toml")
	envPath := req.Env.JoinHome(".vibe", ".env")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "devstral-small-2505")

	apiStyle := "openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		apiStyle = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	existingRaw := readFileOrDefault(tomlPath, "")
	doc, err := formats.ParseTOML(existingRaw)
	if err != nil {
		return res, err
	}

	nextProviders := filterTOMLMapSlice(doc["providers"], "name", "relay")
	nextProviders = append(nextProviders, map[string]any{
		"name":            "relay",
		"api_base":        baseURL,
		"api_key_env_var": "VIBE_RELAY_API_KEY",
		"api_style":       apiStyle,
	})
	doc["providers"] = nextProviders

	nextModels := filterTOMLMapSlice(doc["models"], "alias", "relay")
	nextModels = append(nextModels, map[string]any{
		"name":     model,
		"provider": "relay",
		"alias":    "relay",
	})
	doc["models"] = nextModels
	doc["active_model"] = "relay"

	var tomlBuf bytes.Buffer
	if err := toml.NewEncoder(&tomlBuf).Encode(doc); err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "mistral_vibe", tomlPath, formats.FormatTOML, tomlBuf.String(), snapDir, maxSnaps); err != nil {
		return res, err
	}

	if k := strings.TrimSpace(req.APIKey); k != "" {
		envSrc := readFileOrDefault(envPath, "")
		patchedEnv := formats.PatchEnv(envSrc, map[string]string{"VIBE_RELAY_API_KEY": k}, nil)
		if err := writeQuickstartFile(&res, "mistral_vibe", envPath, formats.FormatEnv, patchedEnv, snapDir, maxSnaps); err != nil {
			return res, err
		}
	}
	if sp, ok := FindSpec("mistral_vibe"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func filterTOMLMapSlice(raw any, keyField, dropVal string) []map[string]any {
	var out []map[string]any
	switch list := raw.(type) {
	case []map[string]any:
		for _, item := range list {
			if strings.EqualFold(fmt.Sprint(item[keyField]), dropVal) {
				continue
			}
			out = append(out, item)
		}
	case []any:
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				if strings.EqualFold(fmt.Sprint(m[keyField]), dropVal) {
					continue
				}
				out = append(out, m)
			}
		}
	}
	return out
}

func applyQuickstartTraeCLI(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "trae_cli"}
	path := req.Env.JoinHome(".trae", "trae_config.yaml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	provType := "openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		provType = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	doc, err := parseExistingYAMLMapOrEmpty(path)
	if err != nil {
		return res, err
	}
	providers, _ := doc["model_providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
		doc["model_providers"] = providers
	}
	providers["relay"] = map[string]any{
		"api_key":  strings.TrimSpace(req.APIKey),
		"provider": provType,
		"base_url": baseURL,
	}

	models, _ := doc["models"].(map[string]any)
	if models == nil {
		models = map[string]any{}
		doc["models"] = models
	}
	models["relay_model"] = map[string]any{
		"model_provider": "relay",
		"model":          model,
		"max_tokens":     16384,
		"temperature":    0.5, "top_p": 1.0, "top_k": 0, "max_retries": 10, "parallel_tool_calls": true,
	}

	agents, _ := doc["agents"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
		doc["agents"] = agents
	}
	traeAgent, _ := agents["trae_agent"].(map[string]any)
	if traeAgent == nil {
		traeAgent = map[string]any{}
		agents["trae_agent"] = traeAgent
	}
	traeAgent["model"] = "relay_model"
	if _, ok := traeAgent["max_steps"]; !ok {
		traeAgent["max_steps"] = 200
	}
	if _, ok := traeAgent["tools"]; !ok {
		traeAgent["tools"] = []string{"bash", "str_replace_based_edit_tool", "sequentialthinking", "task_done"}
	}
	if doc["lakeview"] == nil {
		traeAgent["enable_lakeview"] = false
	}

	out, err := marshalYAMLDoc(doc)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "trae_cli", path, formats.FormatYAML, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("trae_cli"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartGptme(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "gptme"}
	path := req.Env.JoinXDGConfig("gptme", "config.toml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	tomlSrc := readFileOrDefault(path, "")
	if _, err := formats.ParseTOML(tomlSrc); err != nil {
		return res, err
	}

	useAnthropic := useAnthropicNoV1(model, req.BaseURL)
	var patches []struct {
		tbl, key string
		val      any
	}
	if useAnthropic {
		modelVal := model
		if !strings.Contains(modelVal, "/") {
			modelVal = "anthropic/" + modelVal
		}
		patches = append(patches,
			struct {
				tbl, key string
				val      any
			}{"env", "MODEL", modelVal},
			struct {
				tbl, key string
				val      any
			}{"env", "ANTHROPIC_BASE_URL", stripTrailingV1(req.BaseURL)},
		)
		if k := strings.TrimSpace(req.APIKey); k != "" {
			patches = append(patches, struct {
				tbl, key string
				val      any
			}{"env", "ANTHROPIC_API_KEY", k})
		}
	} else {
		modelVal := model
		if !strings.Contains(modelVal, "/") {
			modelVal = "openai/" + modelVal
		}
		patches = append(patches,
			struct {
				tbl, key string
				val      any
			}{"env", "MODEL", modelVal},
			struct {
				tbl, key string
				val      any
			}{"env", "OPENAI_BASE_URL", ensureOpenAIV1BaseURL(req.BaseURL)},
		)
		if k := strings.TrimSpace(req.APIKey); k != "" {
			patches = append(patches, struct {
				tbl, key string
				val      any
			}{"env", "OPENAI_API_KEY", k})
		}
	}

	var err error
	for _, p := range patches {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, p.tbl, p.key, p.val)
		if err != nil {
			return res, err
		}
	}
	if err := writeQuickstartFile(&res, "gptme", path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("gptme"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartNanocoder(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "nanocoder"}
	path := resolveNanocoderPath(req.Env)
	model := firstNonEmpty(strings.TrimSpace(req.Model), "gpt-5.4")
	provName := firstNonEmpty(strings.TrimSpace(req.ProviderName), "Relay")

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	nc := mapField(obj, "nanocoder")
	if nc == nil {
		nc = map[string]any{}
		obj["nanocoder"] = nc
	}
	existing, _ := nc["providers"].([]any)
	next := make([]any, 0, len(existing)+1)
	for _, it := range existing {
		if m, ok := it.(map[string]any); ok && strings.EqualFold(stringField(m, "name"), provName) {
			continue
		}
		next = append(next, it)
	}
	next = append(next, map[string]any{
		"name":    provName,
		"baseUrl": ensureOpenAIV1BaseURL(req.BaseURL),
		"apiKey":  strings.TrimSpace(req.APIKey),
		"models":  []string{model},
	})
	nc["providers"] = next

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "nanocoder", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("nanocoder"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartJCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "jcode"}
	path := req.Env.JoinHome(".jcode", "config.toml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	prov := "openai-compatible"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		prov = "anthropic-compatible"
		baseURL = stripTrailingV1(req.BaseURL)
	}
	tomlSrc, err := readOptionalConfig(path, "")
	if err != nil {
		return res, err
	}
	doc, err := formats.ParseTOML(tomlSrc)
	if err != nil {
		return res, err
	}
	name := "agentdeck"
	providers := mapField(doc, "providers")
	active := stringField(mapField(doc, "provider"), "default_provider")
	for n := 2; providers[name] != nil && active != name; n++ {
		name = fmt.Sprintf("agentdeck_%d", n)
	}
	table := "providers." + name
	for _, field := range []struct {
		table, key string
		value      any
	}{
		{"provider", "default_provider", name},
		{"provider", "default_model", model},
		{table, "type", prov},
		{table, "base_url", baseURL},
		{table, "api_key", strings.TrimSpace(req.APIKey)},
		{table, "default_model", model},
		{table, "models", []any{map[string]any{"id": model}}},
	} {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, field.table, field.key, field.value)
		if err != nil {
			return res, err
		}
	}
	if err := writeQuickstartFile(&res, "jcode", path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("jcode"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartClaurst(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "claurst"}
	path := resolveClaurstPath(req.Env)
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	envMap := mapField(obj, "env")
	if envMap == nil {
		envMap = map[string]any{}
		obj["env"] = envMap
	}
	if baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); baseURL != "" {
		envMap["ANTHROPIC_BASE_URL"] = baseURL
	}
	if k := strings.TrimSpace(req.APIKey); k != "" {
		envMap["ANTHROPIC_API_KEY"] = k
	}
	obj["model"] = model

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "claurst", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("claurst"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartClawCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "claw_code"}
	path := req.Env.JoinHome(".claw", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	envMap := mapField(obj, "env")
	if envMap == nil {
		envMap = map[string]any{}
		obj["env"] = envMap
	}
	if useAnthropicNoV1(model, req.BaseURL) {
		envMap["ANTHROPIC_BASE_URL"] = stripTrailingV1(req.BaseURL)
		if k := strings.TrimSpace(req.APIKey); k != "" {
			envMap["ANTHROPIC_API_KEY"] = k
		}
	} else {
		envMap["OPENAI_BASE_URL"] = ensureOpenAIV1BaseURL(req.BaseURL)
		if k := strings.TrimSpace(req.APIKey); k != "" {
			envMap["OPENAI_API_KEY"] = k
		}
	}
	obj["model"] = model

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "claw_code", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("claw_code"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartEveryCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "every_code"}
	configPath := req.Env.JoinHome(".code", "config.toml")
	authPath := req.Env.JoinHome(".code", "auth.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "gpt-5.4")

	tomlSrc := readFileOrDefault(configPath, "")
	if _, err := formats.ParseTOML(tomlSrc); err != nil {
		return res, err
	}

	apiKey := strings.TrimSpace(req.APIKey)
	var authOut string
	if apiKey != "" {
		authObj, aerr := parseExistingJSONObjectOrEmpty(authPath)
		if aerr != nil {
			return res, i18n.NewError("t_err_mapper_syntax_validation_failed", "Failed to parse Every Code auth.json", nil, aerr)
		}
		authObj["OPENAI_API_KEY"] = apiKey
		authObj["auth_mode"] = "apikey"
		var merr error
		authOut, merr = marshalPrettyJSON(authObj)
		if merr != nil {
			return res, merr
		}
	}

	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	provID := sanitizeCodexProviderID(req.ProviderID)
	if provID == "custom" {
		provID = "relay"
	}
	tablePath := "model_providers." + formatTOMLSegment(provID)
	wireAPI := strings.TrimSpace(req.WireAPI)
	if wireAPI == "" {
		wireAPI = "responses"
	}

	var err error
	for _, p := range []struct {
		tbl, key string
		val      any
	}{
		{"", "model", model},
		{"", "model_provider", provID},
		{tablePath, "name", firstNonEmpty(strings.TrimSpace(req.ProviderName), "OpenAI")},
		{tablePath, "base_url", baseURL},
		{tablePath, "wire_api", wireAPI},
		{tablePath, "requires_openai_auth", true},
	} {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, p.tbl, p.key, p.val)
		if err != nil {
			return res, err
		}
	}

	if err := writeQuickstartFile(&res, "every_code", configPath, formats.FormatTOML, tomlSrc, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if apiKey != "" {
		if err := writeQuickstartFile(&res, "every_code", authPath, formats.FormatJSON, authOut, snapDir, maxSnaps); err != nil {
			return res, err
		}
	}
	if sp, ok := FindSpec("every_code"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartCodeWhale(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "codewhale"}
	path := req.Env.JoinHome(".codewhale", "config.toml")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	provType := "openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		provType = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	tomlSrc, err := readOptionalConfig(path, "")
	if err != nil {
		return res, err
	}
	if _, err := formats.ParseTOML(tomlSrc); err != nil {
		return res, err
	}
	for _, p := range []struct {
		tbl, key string
		val      any
	}{
		{"", "provider", "relay"},
		{"", "model", model},
		{"providers.relay", "wire", provType},
		{"providers.relay", "base_url", baseURL},
		{"providers.relay", "api_key", strings.TrimSpace(req.APIKey)},
		{"providers.relay", "model", model},
	} {
		tomlSrc, err = formats.PatchTOMLKey(tomlSrc, p.tbl, p.key, p.val)
		if err != nil {
			return res, err
		}
	}
	if err := writeQuickstartFile(&res, "codewhale", path, formats.FormatTOML, tomlSrc, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("codewhale"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartAnte(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "ante"}
	path := req.Env.JoinHome(".ante", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	prov := "openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		prov = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	obj["provider"] = prov
	obj["model"] = model
	obj["baseUrl"] = baseURL
	if k := strings.TrimSpace(req.APIKey); k != "" {
		obj["apiKey"] = k
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "ante", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("ante"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartOpenHarness(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "openharness"}
	path := req.Env.JoinHome(".openharness", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	prov := "openai"
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		prov = "anthropic"
		baseURL = stripTrailingV1(req.BaseURL)
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	obj["provider"] = prov
	obj["model"] = model
	obj["base_url"] = baseURL
	if k := strings.TrimSpace(req.APIKey); k != "" {
		obj["api_key"] = k
	}
	envMap := mapField(obj, "env")
	if envMap == nil {
		envMap = map[string]any{}
		obj["env"] = envMap
	}
	if prov == "anthropic" {
		envMap["ANTHROPIC_BASE_URL"] = baseURL
		if k := strings.TrimSpace(req.APIKey); k != "" {
			envMap["ANTHROPIC_API_KEY"] = k
		}
	} else {
		envMap["OPENAI_BASE_URL"] = baseURL
		if k := strings.TrimSpace(req.APIKey); k != "" {
			envMap["OPENAI_API_KEY"] = k
		}
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "openharness", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("openharness"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartZeroClaw(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	target := normalizeQuickstartTarget(req.TargetID)
	res := QuickstartApplyResult{TargetID: target}
	path := req.Env.JoinHome(".zeroclaw", "config.toml")
	raw, doc, err := loadZeroClaw(path)
	if err != nil {
		return res, err
	}
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	out, err := patchZeroClaw(raw, doc, req.ZeroClawAgent, model, req.BaseURL, strings.TrimSpace(req.APIKey), useAnthropicNoV1(model, req.BaseURL))
	if err != nil {
		return res, err
	}
	if sp, ok := FindSpec(target); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	err = writeQuickstartFile(&res, target, path, formats.FormatTOML, out, snapDir, maxSnaps)
	return res, err
}

func applyQuickstartPicoClaw(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "picoclaw"}
	path := req.Env.JoinHome(".picoclaw", "config.json")
	secrets := req.Env.JoinHome(".picoclaw", ".security.yml")
	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	secretRaw, err := readOptionalConfig(secrets, "{}")
	if err != nil {
		return res, err
	}
	var security yaml.Node
	if err = yaml.Unmarshal([]byte(secretRaw), &security); err != nil {
		return res, err
	}
	if len(security.Content) != 1 || security.Content[0].Kind != yaml.MappingNode {
		return res, invalidProviderConfig()
	}
	root := security.Content[0]
	if existing := findYAMLMapValue(root, "model_list"); existing != nil && existing.Kind != yaml.MappingNode {
		return res, invalidProviderConfig()
	}
	credentials := ensureYAMLMapChild(root, "model_list")
	if len(obj) == 0 {
		obj["version"] = 3
	}
	agents, err := checkedChild(obj, "agents")
	if err != nil {
		return res, err
	}
	defaults, err := checkedChild(agents, "defaults")
	if err != nil {
		return res, err
	}
	models, ok := obj["model_list"].([]any)
	if !ok && obj["model_list"] != nil {
		return res, invalidProviderConfig()
	}
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")
	prov, base := "openai", ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropicNoV1(model, req.BaseURL) {
		prov, base = "anthropic", stripTrailingV1(req.BaseURL)
	}
	alias := "agentdeck"
	// Duplicate model names are a load-balancing group; never overwrite a group.
	var index int
	for n := 2; ; n++ {
		index = -1
		collision := false
		for i, v := range models {
			m, ok := v.(map[string]any)
			if !ok {
				return res, invalidProviderConfig()
			}
			if stringField(m, "model_name") != alias {
				continue
			}
			if index >= 0 || stringField(defaults, "model_name") != alias {
				collision = true
				break
			}
			index = i
		}
		if index < 0 && (findYAMLMapValue(credentials, alias+":0") != nil || findYAMLMapValue(credentials, alias) != nil) {
			collision = true
		}
		if !collision {
			break
		}
		alias = fmt.Sprintf("agentdeck_%d", n)
	}
	entry := map[string]any{"model_name": alias, "provider": prov, "model": model, "api_base": base}
	if index >= 0 {
		models[index] = entry
	} else {
		models = append(models, entry)
	}
	obj["model_list"] = models
	defaults["model_name"] = alias
	keyNode := &yaml.Node{}
	if err = keyNode.Encode(map[string][]string{"api_keys": {strings.TrimSpace(req.APIKey)}}); err != nil {
		return res, err
	}
	setYAMLMapNode(credentials, alias+":0", keyNode)
	secretOut, err := marshalYAMLDoc(&security)
	if err != nil {
		return res, err
	}
	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err = formats.Validate(formats.FormatJSON, out); err != nil {
		return res, err
	}
	if err = writeQuickstartFile(&res, "picoclaw", secrets, formats.FormatYAML, secretOut, snapDir, maxSnaps); err != nil {
		return res, err
	}
	err = writeQuickstartFile(&res, "picoclaw", path, formats.FormatJSON, out, snapDir, maxSnaps)
	if sp, ok := FindSpec("picoclaw"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, err
}

func applyQuickstartNanobot(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "nanobot"}
	path := req.Env.JoinHome(".nanobot", "config.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	agentsSec := mapField(obj, "agents")
	if agentsSec == nil {
		agentsSec = map[string]any{}
		obj["agents"] = agentsSec
	}
	defaults := mapField(agentsSec, "defaults")
	if defaults == nil {
		defaults = map[string]any{}
		agentsSec["defaults"] = defaults
	}
	defaults["model"] = model
	defaults["provider"] = "custom"

	providers := mapField(obj, "providers")
	if providers == nil {
		providers = map[string]any{}
		obj["providers"] = providers
	}
	providers["custom"] = map[string]any{
		"apiKey":  strings.TrimSpace(req.APIKey),
		"apiBase": ensureOpenAIV1BaseURL(req.BaseURL),
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "nanobot", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("nanobot"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}

func applyQuickstartLettaCode(req QuickstartApplyRequest, snapDir string, maxSnaps int) (QuickstartApplyResult, error) {
	res := QuickstartApplyResult{TargetID: "letta_code"}
	path := req.Env.JoinHome(".letta", "settings.json")
	model := firstNonEmpty(strings.TrimSpace(req.Model), "claude-sonnet-4-5")

	useAnthropic := useAnthropicNoV1(model, req.BaseURL)
	baseURL := ensureOpenAIV1BaseURL(req.BaseURL)
	if useAnthropic {
		baseURL = stripTrailingV1(req.BaseURL)
	}

	obj, err := parseExistingJSONObjectOrEmpty(path)
	if err != nil {
		return res, err
	}
	obj["model"] = model
	obj["baseUrl"] = baseURL
	if k := strings.TrimSpace(req.APIKey); k != "" {
		obj["apiKey"] = k
	}
	envMap := mapField(obj, "env")
	if envMap == nil {
		envMap = map[string]any{}
		obj["env"] = envMap
	}
	if useAnthropic {
		envMap["ANTHROPIC_BASE_URL"] = baseURL
		if k := strings.TrimSpace(req.APIKey); k != "" {
			envMap["ANTHROPIC_API_KEY"] = k
		}
	} else {
		envMap["OPENAI_BASE_URL"] = baseURL
		if k := strings.TrimSpace(req.APIKey); k != "" {
			envMap["OPENAI_API_KEY"] = k
		}
	}

	out, err := marshalPrettyJSON(obj)
	if err != nil {
		return res, err
	}
	if err := writeQuickstartFile(&res, "letta_code", path, formats.FormatJSON, out, snapDir, maxSnaps); err != nil {
		return res, err
	}
	if sp, ok := FindSpec("letta_code"); ok {
		res.ReloadHint = localizedReloadHint(sp)
	}
	return res, nil
}
