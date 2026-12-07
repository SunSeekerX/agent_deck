package termkit

import (
	"sort"
	"strings"
)

// sensitiveEnvExact lists exact host credential/secret environment variable names stripped in sanitized mode.
var sensitiveEnvExact = map[string]bool{
	"AWS_ACCESS_KEY_ID":              true,
	"AWS_SECRET_ACCESS_KEY":          true,
	"AWS_SESSION_TOKEN":              true,
	"AWS_SECURITY_TOKEN":             true,
	"AWS_PROFILE":                    true,
	"AWS_SHARED_CREDENTIALS_FILE":    true,
	"AZURE_CLIENT_SECRET":            true,
	"AZURE_CLIENT_ID":                true,
	"AZURE_TENANT_ID":                true,
	"AZURE_SUBSCRIPTION_ID":          true,
	"ARM_CLIENT_SECRET":              true,
	"ARM_CLIENT_ID":                  true,
	"ARM_TENANT_ID":                  true,
	"ARM_SUBSCRIPTION_ID":            true,
	"GCP_SERVICE_ACCOUNT_KEY":        true,
	"GOOGLE_APPLICATION_CREDENTIALS": true,
	"GITHUB_TOKEN":                   true,
	"GH_TOKEN":                       true,
	"GH_ENTERPRISE_TOKEN":            true,
	"GITLAB_TOKEN":                   true,
	"GITLAB_PRIVATE_TOKEN":           true,
	"NPM_TOKEN":                      true,
	"NODE_AUTH_TOKEN":                true,
	"PYPI_TOKEN":                     true,
	"TWINE_PASSWORD":                 true,
	"CARGO_REGISTRY_TOKEN":           true,
	"NUGET_API_KEY":                  true,
	"DOCKER_PASSWORD":                true,
	"KUBECONFIG":                     true,
	"DATABASE_URL":                   true,
	"POSTGRES_PASSWORD":              true,
	"PGPASSWORD":                     true,
	"MYSQL_PWD":                      true,
	"REDIS_PASSWORD":                 true,
	"SLACK_TOKEN":                    true,
	"SLACK_BOT_TOKEN":                true,
	"STRIPE_API_KEY":                 true,
	"STRIPE_SECRET_KEY":              true,
	"CLOUDFLARE_API_TOKEN":           true,
	"VERCEL_TOKEN":                   true,
	"NETLIFY_AUTH_TOKEN":             true,
	"FLY_API_TOKEN":                  true,
	"RAILWAY_TOKEN":                  true,
	"HUGGING_FACE_HUB_TOKEN":         true,
	"HF_TOKEN":                       true,
	"OPENAI_ADMIN_KEY":               true,
	"ANTHROPIC_API_KEY":              true,
	"ANTHROPIC_AUTH_TOKEN":           true,
	"OPENAI_API_KEY":                 true,
	"GEMINI_API_KEY":                 true,
	"GOOGLE_API_KEY":                 true,
	"XAI_API_KEY":                    true,
	"GROK_API_KEY":                   true,
	"DEEPSEEK_API_KEY":               true,
	"OPENROUTER_API_KEY":             true,
	"CURSOR_API_KEY":                 true,
	"COHERE_API_KEY":                 true,
	"MISTRAL_API_KEY":                true,
	"GROQ_API_KEY":                   true,
	"TOGETHER_API_KEY":               true,
	"PERPLEXITY_API_KEY":             true,
}

var sensitiveEnvPrefixes = []string{
	"AWS_",
	"AZURE_",
	"ARM_",
	"GCP_",
	"CLOUDSDK_",
	"ALIBABA_CLOUD_",
	"TENCENTCLOUD_",
	"DIGITALOCEAN_",
	"SUPABASE_",
}

// allowedAgentEnvKeys returns the exact AI provider env keys that must remain visible for targetAgentID.
func allowedAgentEnvKeys(agentID string) map[string]bool {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude", "claude_code":
		return map[string]bool{
			"ANTHROPIC_API_KEY":    true,
			"ANTHROPIC_AUTH_TOKEN": true,
		}
	case "codex", "openai":
		return map[string]bool{
			"OPENAI_API_KEY": true,
		}
	case "gemini", "antigravity", "agy":
		return map[string]bool{
			"GEMINI_API_KEY": true,
			"GOOGLE_API_KEY": true,
		}
	case "grokbuild", "grok":
		return map[string]bool{
			"XAI_API_KEY":  true,
			"GROK_API_KEY": true,
		}
	case "cursor":
		return map[string]bool{
			"CURSOR_API_KEY": true,
		}
	case "copilot":
		return map[string]bool{
			"GITHUB_TOKEN": true,
			"GH_TOKEN":     true,
		}
	case "opencode":
		return map[string]bool{
			"ANTHROPIC_API_KEY":  true,
			"OPENAI_API_KEY":     true,
			"GEMINI_API_KEY":     true,
			"OPENROUTER_API_KEY": true,
		}
	default:
		return nil
	}
}

func shouldStripEnvKey(upperKey string, agentAllowed map[string]bool) bool {
	if upperKey == "" {
		return false
	}
	if agentAllowed != nil && agentAllowed[upperKey] {
		return false
	}
	if sensitiveEnvExact[upperKey] {
		return true
	}
	for _, pref := range sensitiveEnvPrefixes {
		if strings.HasPrefix(upperKey, pref) {
			return true
		}
	}
	return false
}

// SanitizeLaunchEnv strips personal cloud, VCS, package-registry, database, and cross-agent API keys
// from baseEnv while preserving system essentials and the target Agent's own required API key variables.
func SanitizeLaunchEnv(baseEnv []string, agentID string) (sanitized []string, strippedKeys []string) {
	allowed := allowedAgentEnvKeys(agentID)
	sanitized = make([]string, 0, len(baseEnv)+1)
	strippedSet := make(map[string]bool)

	for _, kv := range baseEnv {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			sanitized = append(sanitized, kv)
			continue
		}
		k := kv[:eq]
		v := kv[eq+1:]
		up := strings.ToUpper(strings.TrimSpace(k))
		if up == "WSLENV" {
			filteredWSL := filterSanitizedWSLENV(v, allowed)
			if filteredWSL != "" {
				sanitized = append(sanitized, k+"="+filteredWSL)
			}
			continue
		}
		if shouldStripEnvKey(up, allowed) {
			if !strippedSet[up] {
				strippedSet[up] = true
				strippedKeys = append(strippedKeys, k)
			}
			continue
		}
		sanitized = append(sanitized, kv)
	}
	sanitized = append(sanitized, "AGENT_DECK_SANITIZED_ENV=1")
	sort.Strings(strippedKeys)
	return sanitized, strippedKeys
}

func filterSanitizedWSLENV(raw string, allowed map[string]bool) string {
	parts := strings.Split(raw, ":")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		tr := strings.TrimSpace(part)
		if tr == "" {
			continue
		}
		name := tr
		if slash := strings.IndexByte(name, '/'); slash >= 0 {
			name = name[:slash]
		}
		if shouldStripEnvKey(strings.ToUpper(strings.TrimSpace(name)), allowed) {
			continue
		}
		kept = append(kept, tr)
	}
	return strings.Join(kept, ":")
}

// WSLUnsetEnvPrefix builds a POSIX shell scrub snippet that unsets BOTH exact sensitive keys
// AND any live environment variable matching sensitiveEnvPrefixes (e.g. AZURE_*, ARM_*, GCP_*, AWS_*),
// while preserving target agent allowlisted keys and marking AGENT_DECK_SANITIZED_ENV=1.
func WSLUnsetEnvPrefix(agentID string) string {
	allowed := allowedAgentEnvKeys(agentID)
	keys := make([]string, 0, len(sensitiveEnvExact))
	for k := range sensitiveEnvExact {
		if allowed != nil && allowed[k] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	if len(keys) > 0 {
		b.WriteString("unset ")
		b.WriteString(strings.Join(keys, " "))
		b.WriteString("; ")
	}
	if len(sensitiveEnvPrefixes) > 0 {
		var allowedSkip []string
		for k := range allowed {
			for _, p := range sensitiveEnvPrefixes {
				if strings.HasPrefix(k, p) {
					allowedSkip = append(allowedSkip, k)
					break
				}
			}
		}
		sort.Strings(allowedSkip)

		prefPatterns := make([]string, 0, len(sensitiveEnvPrefixes))
		for _, p := range sensitiveEnvPrefixes {
			prefPatterns = append(prefPatterns, p+"*")
		}
		// Avoid '!' (triggers interactive bash histexpand in `bash -lic`) and double quotes (fragile across shims).
		// sed strictly emits valid POSIX identifiers [A-Za-z_][A-Za-z0-9_]*.
		b.WriteString("for _ad_v in $(command env | command sed -n 's/^\\([A-Za-z_][A-Za-z0-9_]*\\)=.*/\\1/p'); do case $_ad_v in ")
		if len(allowedSkip) > 0 {
			b.WriteString(strings.Join(allowedSkip, "|"))
			b.WriteString(") ;; ")
		}
		b.WriteString(strings.Join(prefPatterns, "|"))
		b.WriteString(") unset $_ad_v ;; esac; done; unset _ad_v; ")
	}
	b.WriteString("export AGENT_DECK_SANITIZED_ENV=1; ")
	return b.String()
}

// PowerShellSanitizeEnvPrefix builds a PowerShell (5.1 & 7+) inline environment scrub prefix
// with ZERO semicolons (using newline separation and -imatch regex) so Windows Terminal (wt.exe)
// never splits the argument on ';' command delimiters, while still stripping all cloud/VCS/DB/cross-agent
// secrets even inside a reused WindowsTerminal.exe host or after $PROFILE loads.
func PowerShellSanitizeEnvPrefix(agentID string) string {
	allowed := allowedAgentEnvKeys(agentID)
	exact := make([]string, 0, len(sensitiveEnvExact))
	for k := range sensitiveEnvExact {
		if allowed != nil && allowed[k] {
			continue
		}
		exact = append(exact, k)
	}
	sort.Strings(exact)

	prefs := make([]string, 0, len(sensitiveEnvPrefixes))
	prefs = append(prefs, sensitiveEnvPrefixes...)

	okKeys := make([]string, 0, len(allowed))
	for k := range allowed {
		okKeys = append(okKeys, k)
	}
	sort.Strings(okKeys)

	var matchParts []string
	if len(prefs) > 0 {
		matchParts = append(matchParts, "(?:"+strings.Join(prefs, "|")+")")
	}
	if len(exact) > 0 {
		matchParts = append(matchParts, "(?:"+strings.Join(exact, "|")+")$")
	}
	matchPattern := "^(?:" + strings.Join(matchParts, "|") + ")"

	var cond strings.Builder
	cond.WriteString("$_.Name -imatch '")
	cond.WriteString(matchPattern)
	cond.WriteString("'")
	if len(okKeys) > 0 {
		cond.WriteString(" -and $_.Name -inotmatch '^(?:")
		cond.WriteString(strings.Join(okKeys, "|"))
		cond.WriteString(")$'")
	}

	var b strings.Builder
	b.WriteString("& { Get-ChildItem Env: | Where-Object { ")
	b.WriteString(cond.String())
	b.WriteString(" } | ForEach-Object { Remove-Item ('Env:' + $_.Name) -ErrorAction SilentlyContinue }\nSet-Item Env:AGENT_DECK_SANITIZED_ENV '1' }\n")
	return b.String()
}

// CmdSanitizeEnvPrefix builds a cmd.exe inline environment scrub prefix for exact keys and cloud prefixes.
func CmdSanitizeEnvPrefix(agentID string) string {
	allowed := allowedAgentEnvKeys(agentID)
	parts := make([]string, 0, len(sensitiveEnvExact)+len(sensitiveEnvPrefixes)+1)
	keys := make([]string, 0, len(sensitiveEnvExact))
	for k := range sensitiveEnvExact {
		if allowed != nil && allowed[k] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		parts = append(parts, `set "`+k+`="`)
	}
	for _, pref := range sensitiveEnvPrefixes {
		parts = append(parts, `for /f "delims==" %K in ('set `+pref+` 2^>nul') do @set "%K="`)
	}
	parts = append(parts, `set "AGENT_DECK_SANITIZED_ENV=1"`)
	return strings.Join(parts, " & ") + " & "
}

// ShellSanitizeEnvPrefix returns the inline environment-sanitizing command prefix for shellFamily.
func ShellSanitizeEnvPrefix(shellFamily, agentID string) string {
	switch strings.ToLower(strings.TrimSpace(shellFamily)) {
	case "pwsh", "powershell":
		return PowerShellSanitizeEnvPrefix(agentID)
	case "cmd":
		return CmdSanitizeEnvPrefix(agentID)
	default:
		return WSLUnsetEnvPrefix(agentID)
	}
}
