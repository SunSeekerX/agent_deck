package codex

import "testing"

func TestSessionPromptText(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"<user_instructions>Project rules</user_instructions>", ""},
		{"<environment_context>Workspace</environment_context>", ""},
		{"# AGENTS.md instructions for /repo", ""},
		{"<turn_aborted>Cancelled</turn_aborted>", ""},
		{"# Context from my IDE setup:\n## Open tabs\nmain.go\n## My request for Codex:\nFix the parser", "Fix the parser"},
		{"  Explain why this was interrupted by user yesterday.  ", "Explain why this was interrupted by user yesterday."},
	} {
		if got := SessionPromptText(tc.text); got != tc.want {
			t.Errorf("SessionPromptText(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}
