//go:build windows

package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestHelperLocalTemplatePrintArgv 供真实 cmd.exe 端到端转义测试作为子进程桩使用。
func TestHelperLocalTemplatePrintArgv(t *testing.T) {
	if os.Getenv("AGENTDECK_LOCAL_TPL_PRINT_ARGV") != "1" {
		return
	}
	idx := -1
	for i, arg := range os.Args {
		if arg == "--" {
			idx = i + 1
			break
		}
	}
	var forwarded []string
	if idx >= 0 && idx <= len(os.Args) {
		forwarded = os.Args[idx:]
	}
	raw, _ := json.Marshal(forwarded)
	fmt.Printf("ARGV_JSON=%s\n", string(raw))
	os.Exit(0)
}

func TestLocalTemplatesWindowsCMDExecutionSecurity(t *testing.T) {
	exePath, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	stubPrefix := fmt.Sprintf(`"%s" "-test.run=^TestHelperLocalTemplatePrintArgv$" --`, exePath)

	cases := []struct {
		name  string
		value string
		host  string
	}{
		{name: "backslash", value: `probe\literal`, host: "http://127.0.0.1:8080/v1"},
		{name: "trailing_backslash", value: `trail\`, host: "http://127.0.0.1:8080/v1"},
		{name: "escaped_quote", value: `a\"b`, host: "http://127.0.0.1:8080/v1"},
		{name: "percent_env", value: "pre%LOCAL_REVIEW_EXPAND%post", host: "http://127.0.0.1:8080/v1"},
		{name: "bang_delayed", value: "pre!LOCAL_REVIEW_EXPAND!post", host: "http://127.0.0.1:8080/v1"},
		{name: "quote_cmd_injection", value: `a" & echo LOCAL_REVIEW_CMD_MARKER & rem "`, host: "http://127.0.0.1:8080/v1"},
		{name: "delims_and_meta", value: `k=1,2;3 & (a|b) <c> ^ "x" %LOCAL_REVIEW_EXPAND% !LOCAL_REVIEW_EXPAND!`, host: "http://127.0.0.1:8080/v1"},
		{name: "scoped_ipv6_zone", value: "scoped%1!LOCAL_REVIEW_EXPAND!key", host: "http://[fe80::1234%2512]:8080/v1"},
	}

	tmpDir := t.TempDir()
	baseEnv := append(os.Environ(),
		"AGENTDECK_LOCAL_TPL_PRINT_ARGV=1",
		"LOCAL_REVIEW_EXPAND=EXPANDED",
	)

	runCmdSnippet := func(t *testing.T, name, outerDelayed, snippet string) [][]string {
		t.Helper()
		cmdFile := filepath.Join(tmpDir, name+".cmd")
		full := "@echo off\r\n" + outerDelayed + "\r\n" + strings.ReplaceAll(snippet, "\n", "\r\n")
		if err := os.WriteFile(cmdFile, []byte(full), 0o600); err != nil {
			t.Fatalf("write %s: %v", cmdFile, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", cmdFile, "BATCH_ARG1_SHOULD_NOT_EXPAND")
		cmd.Env = baseEnv
		outBytes, err := cmd.CombinedOutput()
		out := string(outBytes)
		if err != nil {
			t.Fatalf("cmd execution failed (%s): %v\nscript:\n%s\noutput:\n%s", name, err, full, out)
		}
		var nonEmpty []string
		for _, ln := range strings.Split(strings.ReplaceAll(out, "\r\n", "\n"), "\n") {
			if tr := strings.TrimSpace(ln); tr != "" {
				nonEmpty = append(nonEmpty, tr)
			}
		}
		if len(nonEmpty) == 0 {
			t.Fatalf("unexpected extra/missing output (%s) — possible command injection or truncation:\nscript:\n%s\nlines=%q", name, full, nonEmpty)
		}
		got := make([][]string, 0, len(nonEmpty))
		for _, line := range nonEmpty {
			if !strings.HasPrefix(line, "ARGV_JSON=") {
				t.Fatalf("unexpected command output (%s): %s", name, line)
			}
			var args []string
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "ARGV_JSON=")), &args); err != nil {
				t.Fatalf("unmarshal argv json (%s): %v\nraw=%s", name, err, line)
			}
			got = append(got, args)
		}
		return got
	}

	for _, delayed := range []struct {
		tag  string
		stmt string
	}{
		{tag: "delayed_off", stmt: "setlocal DisableDelayedExpansion"},
		{tag: "delayed_on", stmt: "setlocal EnableDelayedExpansion"},
	} {
		for _, tc := range cases {
			wantHost := extractBindHostOrLocal(tc.host)

			// 1. 验证 llama.cpp 启动模板（含 ^ 多行续行、--alias、--host、--api-key 与后续参数完整性）
			llamaParams := DefaultLocalTemplateParams("llamacpp", "claude")
			llamaParams.BaseURL = tc.host
			llamaParams.Model = tc.value
			llamaParams.APIKey = tc.value
			llamaSrv := RenderLocalServerTemplate(llamaParams)
			llamaCmd := strings.Replace(llamaSrv.LaunchCommand, "llama-server.exe", stubPrefix, 1)
			gotLlama := runCmdSnippet(t, "llama_"+delayed.tag+"_"+tc.name, delayed.stmt, llamaCmd)
			wantLlama := []string{
				"-m", `D:\llm\models\your-model-Q4_K_M.gguf`,
				"--alias", tc.value,
				"--host", wantHost,
				"--port", "8080",
				"--api-key", tc.value,
				"-c", "65536",
				"-np", "1",
				"-ngl", "99",
				"-fa", "on",
				"-ctk", "q8_0",
				"-ctv", "q8_0",
				"--jinja",
				"--metrics",
			}
			if !reflect.DeepEqual(gotLlama, [][]string{wantLlama}) {
				t.Fatalf("llama.cpp (%s/%s) argv mismatch:\ngot:  %#v\nwant: %#v", delayed.tag, tc.name, gotLlama, wantLlama)
			}

			// 2. 验证 Strata 启动模板（含 setlocal + set + --host + --port + --api-key）
			strataParams := DefaultLocalTemplateParams("strata", "claude")
			strataParams.BaseURL = tc.host
			strataParams.APIKey = tc.value
			strataSrv := RenderLocalServerTemplate(strataParams)
			strataCmd := strings.Replace(strataSrv.LaunchCommand, `cd /d D:\llm\strata\terminal\current`+"\n", "", 1)
			strataCmd = strings.Replace(strataCmd, `"D:\llm\strata\terminal\current\python\python.exe"`, stubPrefix, 1)
			gotStrata := runCmdSnippet(t, "strata_"+delayed.tag+"_"+tc.name, delayed.stmt, strataCmd)
			wantStrata := []string{
				"-m", "serve.server",
				"--engine", "strata",
				"--config", `D:\llm\strata\model.json`,
				"--host", wantHost,
				"--port", "8080",
				"--api-key", tc.value,
			}
			if !reflect.DeepEqual(gotStrata, [][]string{wantStrata}) {
				t.Fatalf("strata (%s/%s) argv mismatch:\ngot:  %#v\nwant: %#v", delayed.tag, tc.name, gotStrata, wantStrata)
			}

			for _, engine := range []string{"ollama", "lmstudio"} {
				params := DefaultLocalTemplateParams(engine, "codex")
				params.Model = tc.value
				params.BaseURL = tc.host
				srv := RenderLocalServerTemplate(params)
				program := "ollama"
				want := [][]string{{"pull", tc.value}, {"serve"}}
				if engine == "lmstudio" {
					program = "lms"
					want = [][]string{{"load", tc.value, "--context-length", "32768"}, {"server", "start", "--port", "8080"}}
				}
				lines := strings.Split(srv.LaunchCommand, "\n")
				for i, line := range lines {
					if strings.HasPrefix(line, program+" ") {
						lines[i] = stubPrefix + strings.TrimPrefix(line, program)
					}
				}
				got := runCmdSnippet(t, engine+"_"+delayed.tag+"_"+tc.name, delayed.stmt, strings.Join(lines, "\n"))
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("%s (%s/%s) argv mismatch:\ngot: %#v\nwant: %#v", engine, delayed.tag, tc.name, got, want)
				}
			}
		}
	}
}
