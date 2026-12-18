//go:build windows

package wintweak

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/i18n"
)

const (
	psTradLangRegex = `^(zh-Hant($|-)|zh-TW($|-)|zh-HK($|-)|zh-MO($|-)|zh-CHT($|-))`
	psSimpLangRegex = `^(zh-Hans($|-)|zh-CN($|-)|zh-SG($|-)|zh-CHS($|-))`
)

func runUserContextPSJSON(ctx context.Context, scriptBody string, out any) error {
	tmpDir, err := appcfg.MkdirTemp("agentdeck_ime_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	scriptPath := filepath.Join(tmpDir, "language.ps1")
	resultPath := filepath.Join(tmpDir, "result.json")

	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\n")
	b.WriteString("[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n")
	b.WriteString("$payload = $null\n$errMsg = ''\ntry {\n")
	b.WriteString(scriptBody)
	b.WriteString("\n} catch {\n  $errMsg = $_.Exception.Message\n}\n")
	b.WriteString("$envelope = @{ ok = ([string]::IsNullOrEmpty($errMsg)); error = $errMsg; data = $payload } | ConvertTo-Json -Depth 6 -Compress\n")
	b.WriteString(fmt.Sprintf("Set-Content -LiteralPath %s -Value $envelope -Encoding UTF8\n", psQuote(resultPath)))

	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte(b.String())...)
	if err := os.WriteFile(scriptPath, bom, 0o600); err != nil {
		return err
	}
	if err := appcfg.RecordTemporaryFiles(scriptPath); err != nil {
		return err
	}

	rawOut, runErr := runHiddenCmd(ctx, 45*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	rawBytes, readErr := os.ReadFile(resultPath)
	if readErr != nil {
		if runErr != nil {
			return fmt.Errorf("%s: %w", strings.TrimSpace(rawOut), runErr)
		}
		return i18n.NewError("t_wintweak_err_parse_exec_result", "解析执行结果失败", nil, readErr)
	}
	var env struct {
		OK    bool            `json:"ok"`
		Error string          `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(trimUTF8BOM(rawBytes), &env); err != nil {
		return err
	}
	if !env.OK {
		return errors.New(firstNonEmpty(env.Error, strings.TrimSpace(rawOut), "PowerShell IME command failed"))
	}
	if runErr != nil {
		return runErr
	}
	if out != nil {
		if len(env.Data) == 0 || string(env.Data) == "null" {
			return imeChangedError()
		}
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

// Windows PowerShell 5.1 将整个 WinUserLanguage 列表作为一个管道对象返回。
// 直接按下标读取列表，跨 JSON 边界始终使用具名数组属性。
const psReadIMELanguages = `
function Read-AgentDeckLanguages($list) {
  $rows = @()
  for ($i = 0; $i -lt $list.Count; $i++) {
    $l = $list[$i]
    $rows += [ordered]@{
      languageTag = [string]$l.LanguageTag
      originalIndex = $i
      inputMethodTips = @($l.InputMethodTips | ForEach-Object { [string]$_ })
      handwriting = [bool]$l.Handwriting
      spellchecking = [bool]$l.Spellchecking
    }
  }
  return @{items = $rows}
}
`

type imeLanguageList struct {
	Items []IMERemovedLangEntry `json:"items"`
}

func queryIMELanguages(ctx context.Context, scope imeCleanupScope) ([]IMERemovedLangEntry, error) {
	var rows imeLanguageList
	err := scope.runLanguagePS(ctx, psReadIMELanguages+"\n$list = Get-WinUserLanguageList\n$payload = Read-AgentDeckLanguages $list\n", &rows)
	if err != nil {
		return nil, err
	}
	if len(rows.Items) == 0 {
		return nil, imeChangedError()
	}
	for i, l := range rows.Items {
		if l.OriginalIndex != i || !validIMETag(l.LanguageTag) {
			return nil, imeChangedError()
		}
	}
	return rows.Items, nil
}

func (scope imeCleanupScope) runLanguagePS(ctx context.Context, body string, out any) error {
	if scope.languagePS != nil {
		return scope.languagePS(ctx, body, out)
	}
	return runUserContextPSJSON(ctx, body, out)
}

type imeLanguageRequest struct {
	Profile         string                `json:"profile"`
	ExpectedDisplay *string               `json:"expectedDisplay"`
	ExpectedInput   *string               `json:"expectedInput"`
	Expected        []IMERemovedLangEntry `json:"expected"`
	Target          []IMERemovedLangEntry `json:"target"`
	Cleaning        bool                  `json:"cleaning"`
	SetDisplay      bool                  `json:"setDisplay"`
	SetInput        bool                  `json:"setInput"`
	Display         *string               `json:"display"`
	Input           *string               `json:"input"`
}

var errIMEPrecondition = imeChangedError()

// 只移除本次确认的条目。写入前再次核对含顺序和键盘的完整列表。
func applyIMELanguages(ctx context.Context, scope imeCleanupScope, req imeLanguageRequest) error {
	req.Profile = scope.UserProfilePath
	raw, err := json.Marshal(req)
	if err != nil {
		return err
	}
	body := psReadIMELanguages + fmt.Sprintf(`
  $request = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s')) | ConvertFrom-Json
  $list = Get-WinUserLanguageList
  $live = Read-AgentDeckLanguages $list
  if ($live.items.Count -ne $request.expected.Count) { throw 'IME_STATE_CHANGED' }
  for ($i = 0; $i -lt $live.items.Count; $i++) {
    $a = $live.items[$i]
    $b = $request.expected[$i]
    if ($a.languageTag -ine $b.languageTag -or ($a.inputMethodTips -join '|') -ine ($b.inputMethodTips -join '|') -or $a.handwriting -ne $b.handwriting -or $a.spellchecking -ne $b.spellchecking) { throw 'IME_STATE_CHANGED' }
  }
  $target = New-Object 'System.Collections.Generic.List[Microsoft.InternationalSettings.Commands.WinUserLanguage]'
  $hasSimplified = $false
  $seen = @{}
  foreach ($e in $request.target) {
    $tag = [string]$e.languageTag
    if ([string]::IsNullOrWhiteSpace($tag) -or $seen.ContainsKey($tag)) { throw 'IME_STATE_CHANGED' }
    $seen[$tag] = $true
    if ($tag -match %s) { $hasSimplified = $true }
    $item = $null
    foreach ($existing in $list) {
      if ($existing.LanguageTag -ieq $tag) { $item = $existing; break }
    }
    if ($null -eq $item) {
      if ($tag -notmatch %s) { throw 'IME_STATE_CHANGED' }
      $item = (New-WinUserLanguageList -Language $tag)[0]
      if ($null -eq $item -or $item.LanguageTag -ine $tag) { throw 'IME_STATE_CHANGED' }
      $item.InputMethodTips.Clear()
      foreach ($tip in $e.inputMethodTips) { $item.InputMethodTips.Add([string]$tip) }
      $item.Handwriting = [bool]$e.handwriting
      $item.Spellchecking = [bool]$e.spellchecking
    }
    $target.Add($item)
  }
  if ($target.Count -lt 1) { throw 'IME_STATE_CHANGED' }
  if ($request.cleaning -and (-not $hasSimplified -or (Get-UICulture).Name -match %s)) { throw 'IME_STATE_CHANGED' }
  if ($request.profile) {
    $reg = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($request.profile)
    if ($null -eq $reg) { throw 'IME_STATE_CHANGED' }
    try {
      if ($reg.GetValue('WindowsOverride') -ine $request.expectedDisplay -or $reg.GetValue('InputMethodOverride') -ine $request.expectedInput) { throw 'IME_STATE_CHANGED' }
    } finally { $reg.Close() }
  }
  if ($request.setDisplay) {
    if ($request.display) { Set-WinUILanguageOverride -Language $request.display }
    else { Set-WinUILanguageOverride }
  }
  if (($live.items.languageTag -join '|') -ine ($request.target.languageTag -join '|')) {
    Set-WinUserLanguageList -LanguageList $target -Force
  }
  if ($request.setInput) {
    if ($request.input) { Set-WinDefaultInputMethodOverride -InputTip $request.input }
    else { Set-WinDefaultInputMethodOverride }
  }
  $after = Get-WinUserLanguageList
  $payload = Read-AgentDeckLanguages $after
`, base64.StdEncoding.EncodeToString(raw), psQuote(psSimpLangRegex), psQuote(psTradLangRegex), psQuote(psTradLangRegex))
	var actual imeLanguageList
	if err := scope.runLanguagePS(ctx, body, &actual); err != nil {
		if strings.Contains(err.Error(), "IME_STATE_CHANGED") {
			return errIMEPrecondition
		}
		return err
	}
	if !slices.EqualFunc(actual.Items, req.Target, sameIMEEntry) {
		return imeChangedError()
	}
	return nil
}

func sameIMEEntry(a, b IMERemovedLangEntry) bool {
	return strings.EqualFold(a.LanguageTag, b.LanguageTag) && a.Handwriting == b.Handwriting && a.Spellchecking == b.Spellchecking && slices.EqualFunc(a.InputMethodTips, b.InputMethodTips, strings.EqualFold)
}
