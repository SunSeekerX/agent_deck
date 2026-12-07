//go:build windows

package sftpdrv

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRemoteHomeExpansionInNativeShell(t *testing.T) {
	shell := `C:\Program Files\Git\usr\bin\sh.exe`
	if _, err := os.Stat(shell); err != nil {
		t.Skip("native Git shell is unavailable")
	}
	expansion := regexp.MustCompile(`case "\$([PSD])" in .*?esac`)
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	var script strings.Builder
	count := 0
	for _, file := range []string{"integrity.go", "scp_fallback.go", "staged_transfer.go"} {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			for _, match := range expansion.FindAllStringSubmatch(value, -1) {
				count++
				for _, input := range []string{"~", "~/", "~/with spaces/file", "~/quote'and$chars", "/absolute/path", "relative path"} {
					variable := match[1]
					expected := quote(input)
					if input == "~" {
						expected = `"$HOME"`
					} else if strings.HasPrefix(input, "~/") {
						expected = `"$HOME/"` + quote(input[2:])
					}
					fmt.Fprintf(&script, "%s=%s\n%s\n[ \"$%s\" = %s ] || { printf 'home expansion failed\\n' >&2; exit 1; }\n", variable, quote(input), match[0], variable, expected)
				}
			}
			return true
		})
	}
	if count < 7 {
		t.Fatalf("expected all transfer home expansion scripts, found %d", count)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-s")
	cmd.Stdin = strings.NewReader(script.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native shell path checks failed: %v %s", err, out)
	}
}
