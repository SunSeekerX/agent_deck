package vt

import (
	"strings"
	"testing"
)

func TestConPTYCursorWrapAcrossEveryChunkBoundary(t *testing.T) {
	loadLib(t)
	for _, suffix := range []string{"\x1b[1;20HZ", "\x1b[1;20fZ", "\x1b[0m\x1b[1;20HZ"} {
		for split := 0; split <= len(suffix); split++ {
			term, err := NewTerminal(20, 4, Effects{})
			if err != nil {
				t.Fatal(err)
			}
			term.SetConPTYCompatibility(true)
			term.Write([]byte(strings.Repeat("你", 10)))
			term.Write([]byte(suffix[:split]))
			term.Resize(20, 8, 8, 16)
			term.Write([]byte(suffix[split:]))
			got := term.Text()
			term.Free()
			if strings.Count(got, "你") != 10 || !strings.Contains(got, strings.Repeat("你", 10)+"Z") {
				t.Fatalf("suffix=%q split=%d: %q", suffix, split, got)
			}
		}
	}
}

func TestConPTYCursorCompatibilityIsScoped(t *testing.T) {
	loadLib(t)
	for _, tc := range []struct {
		name, suffix, want string
		enabled            bool
	}{
		{"standard_CUP", "\x1b[1;10HZ", "123456789Z", false},
		{"same_position", "\x1b[1;10HZ", "1234567890Z", true},
		{"different_position", "\x1b[1;9HZ", "12345678Z0", true},
		{"origin_mode", "\x1b[?6h\x1b[1;10HZ", "123456789Z", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term, err := NewTerminal(10, 4, Effects{})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Free()
			if tc.enabled {
				term.SetConPTYCompatibility(true)
			}
			term.Write([]byte("1234567890"))
			for i := range len(tc.suffix) {
				term.Write([]byte(tc.suffix[i : i+1]))
			}
			if got := term.Text(); !strings.Contains(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestConPTYParserKeepsStringsAndSplitUTF8(t *testing.T) {
	loadLib(t)
	for _, introducer := range []string{"\x1b]0;", "\x1bP", "\x1b_", "\x1b^", "\x1bX"} {
		term, err := NewTerminal(20, 4, Effects{})
		if err != nil {
			t.Fatal(err)
		}
		term.SetConPTYCompatibility(true)
		term.Write([]byte(strings.Repeat("a", 20)))
		stream := introducer + strings.Repeat("payload", 25) + "\x1b\\X你!"
		for i := range len(stream) {
			term.Write([]byte(stream[i : i+1]))
			if i%7 == 0 {
				term.Resize(20, 8, 8, 16)
			}
		}
		got := term.Text()
		term.Free()
		if !strings.Contains(got, "X你!") || strings.Contains(got, "�") {
			t.Fatalf("%q corrupted stream: %q", introducer, got)
		}
	}
}
