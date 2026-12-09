package codex

import "strings"

// IsInjectedSessionPrompt identifies context records stored with the user role.
func IsInjectedSessionPrompt(text string) bool {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"# agents.md",
		"<environment_context>",
		"<user_instructions>",
		"<turn_aborted>",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">") && strings.Contains(trimmed, "</")
}

// SessionPromptText extracts the user request from plain or IDE-wrapped messages.
func SessionPromptText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || IsInjectedSessionPrompt(trimmed) {
		return ""
	}
	const idePrefix = "# Context from my IDE setup:"
	if strings.HasPrefix(trimmed, idePrefix) {
		const marker = "my request for codex"
		if idx := strings.Index(strings.ToLower(trimmed), marker); idx >= 0 {
			return strings.TrimSpace(strings.TrimLeft(trimmed[idx+len(marker):], ":\r\n "))
		}
		return ""
	}
	return trimmed
}
