package formats

import (
	"strings"
	"testing"
)

func TestDeleteJSONPathPreservesUnrelatedText(t *testing.T) {
	for _, src := range []string{
		`{"drop":1, /* keep */ "large":9007199254740993}`,
		`{"large":9007199254740993, /* keep */ "drop":1}`,
		`{"large":9007199254740993, "drop":1, /* keep */ "last":true,}`,
		`{/* keep */ "drop":{"nested":[1,{"x":2}]},}`,
		`{"drop":1, /* keep */ "drop":2, "large":9007199254740993}`,
	} {
		got, err := DeleteJSONPath(src, []string{"drop"})
		if err != nil {
			t.Fatalf("delete from %s: %v", src, err)
		}
		if strings.Contains(got, `"drop"`) || !strings.Contains(got, "/* keep */") {
			t.Fatalf("unexpected deletion: %s", got)
		}
		if strings.Contains(src, "9007199254740993") && !strings.Contains(got, "9007199254740993") {
			t.Fatalf("unrelated number changed: %s", got)
		}
		if err := ValidateJSONCObject(got); err != nil {
			t.Fatalf("invalid result %s: %v", got, err)
		}
	}
}

func TestDeleteJSONPathPreservesNestedCommentsAndMissingPaths(t *testing.T) {
	src := "\uFEFF{\n// top\n\"provider\":{\"openai\":{\"options\":{/* inside */\"baseURL\":\"http://127.0.0.1\",\"keep\":1}}},\n// last\n\"model\":\"openai/gpt-test\",\n}\n"
	got, err := DeleteJSONPath(src, []string{"provider", "openai", "options", "baseURL"})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"\uFEFF", "// top", "/* inside */", "// last", `"keep":1`, `"model":"openai/gpt-test"`} {
		if !strings.Contains(got, text) {
			t.Fatalf("lost %q: %s", text, got)
		}
	}
	unchanged, err := DeleteJSONPath(got, []string{"provider", "missing", "baseURL"})
	if err != nil || unchanged != got {
		t.Fatalf("missing path changed document: %v %s", err, unchanged)
	}
}

func TestValidateJSONCObjectRejectsMalformedDocuments(t *testing.T) {
	for _, src := range []string{``, `null`, `[]`, `{"x":1`, `{} /* unfinished`, `{"x":nu/*gap*/ll}`, `{"x":1/*gap*/2}`, `{"x":,"y":2}`} {
		if err := ValidateJSONCObject(src); err == nil {
			t.Errorf("accepted malformed object: %s", src)
		}
	}
	if err := ValidateJSONCObject("\uFEFF{ // note\n\"user\":\"alice\",\n}"); err != nil {
		t.Fatal(err)
	}
}
