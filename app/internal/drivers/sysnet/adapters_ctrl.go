package sysnet

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"agent_deck/internal/kit/i18n"
)

// WindowsNetAdapterRecord 对应 PowerShell Get-NetAdapter 返回的单条网卡状态记录
type WindowsNetAdapterRecord struct {
	Name                 string          `json:"Name"`
	InterfaceDescription string          `json:"InterfaceDescription"`
	Status               string          `json:"Status"`
	MacAddress           string          `json:"MacAddress"`
	IfIndex              int             `json:"ifIndex"`
	AdminStatus          json.RawMessage `json:"AdminStatus"`
}

func (r WindowsNetAdapterRecord) isDisabled() bool {
	if strings.EqualFold(strings.TrimSpace(r.Status), "Disabled") {
		return true
	}
	raw := strings.TrimSpace(string(r.AdminStatus))
	return strings.EqualFold(strings.Trim(raw, `"`), "Down") || raw == "2"
}

// ParseWindowsNetAdapterJSON 解析 Get-NetAdapter | ConvertTo-Json 输出（兼容单对象与数组）
func ParseWindowsNetAdapterJSON(raw []byte) ([]WindowsNetAdapterRecord, error) {
	s := strings.TrimSpace(strings.TrimPrefix(string(raw), "\xef\xbb\xbf"))
	if s == "" || s == "null" {
		return nil, nil
	}
	if strings.HasPrefix(s, "[") {
		var list []WindowsNetAdapterRecord
		if err := json.Unmarshal([]byte(s), &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var single WindowsNetAdapterRecord
	if err := json.Unmarshal([]byte(s), &single); err != nil {
		return nil, err
	}
	if strings.TrimSpace(single.Name) == "" {
		return nil, nil
	}
	return []WindowsNetAdapterRecord{single}, nil
}

// MergeWindowsNetAdapters 将 net.Interfaces() 结果与 Windows Get-NetAdapter 记录融合：
// 保留完整 IP/MTU 信息的同时补齐已被管理员禁用的网卡，并标注 CanToggle 与 InterfaceDesc。
func MergeWindowsNetAdapters(base []LocalAdapterInfo, win []WindowsNetAdapterRecord) []LocalAdapterInfo {
	out := append([]LocalAdapterInfo(nil), base...)
	idxByName := make(map[string]int, len(out))
	for i := range out {
		idxByName[strings.ToLower(strings.TrimSpace(out[i].Name))] = i
		if out[i].Kind == AdapterLoopback {
			out[i].CanToggle = false
		}
	}

	for _, w := range win {
		name := strings.TrimSpace(w.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		disabled := w.isDisabled()
		mac := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(w.MacAddress), "-", ":"))
		desc := strings.TrimSpace(w.InterfaceDescription)

		if idx, exists := idxByName[key]; exists {
			out[idx].InterfaceDesc = desc
			out[idx].AdminDisabled = disabled
			if disabled {
				out[idx].Up = false
				out[idx].Running = false
			}
			if out[idx].MAC == "" && mac != "" {
				out[idx].MAC = mac
			}
			if out[idx].Kind != AdapterLoopback {
				out[idx].CanToggle = true
			}
			continue
		}

		// net.Interfaces() 会省略已管理员禁用的网卡，此处自动补回以便在界面中一键重新启用
		kind, tag := ClassifyAdapter(name+" "+desc, net.Flags(0), nil)
		canToggle := kind != AdapterLoopback
		out = append(out, LocalAdapterInfo{
			Index:         w.IfIndex,
			Name:          name,
			InterfaceDesc: desc,
			Kind:          kind,
			KindTag:       tag,
			MAC:           mac,
			Up:            !disabled && strings.EqualFold(strings.TrimSpace(w.Status), "Up"),
			Running:       !disabled && strings.EqualFold(strings.TrimSpace(w.Status), "Up"),
			AdminDisabled: disabled,
			CanToggle:     canToggle,
		})
		idxByName[key] = len(out) - 1
	}
	return out
}

// ValidateAdapterNames 校验并去重待启用/禁用的网卡名称，拦截空名称、控制字符与环回伪接口
func ValidateAdapterNames(names []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, raw := range names {
		n := strings.TrimSpace(raw)
		if n == "" {
			continue
		}
		if strings.ContainsAny(n, "\r\n\x00") || len(n) > 256 {
			return nil, i18n.NewError("t_sysnet_err_adapter_invalid_name", "Invalid network adapter name: {name}", i18n.Args{"name": n}, nil)
		}
		lo := strings.ToLower(n)
		if lo == "lo" || strings.Contains(lo, "loopback") {
			return nil, i18n.NewError("t_sysnet_err_adapter_loopback", "Loopback interface cannot be disabled", nil, nil)
		}
		if !seen[lo] {
			seen[lo] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, i18n.NewError("t_sysnet_err_adapter_empty", "No network adapters selected", nil, nil)
	}
	return out, nil
}

// BuildAdapterTogglePSScript 构造单次执行的 PowerShell 网卡启停脚本（全单引号字面量转义，
// 通过 Where-Object 精确等值匹配名称而非通配符 -Name，杜绝 "Ethernet [2]" 误匹配 "Ethernet 2"）
func BuildAdapterTogglePSScript(names []string, enable bool, resultPath string) string {
	esc := func(s string) string { return strings.ReplaceAll(s, `'`, `''`) }
	quoted := make([]string, 0, len(names))
	for _, n := range names {
		quoted = append(quoted, "'"+esc(n)+"'")
	}
	actionVerb := "Disable-NetAdapter -Confirm:$false -ErrorAction Stop"
	if enable {
		actionVerb = "Enable-NetAdapter -Confirm:$false -ErrorAction Stop"
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$names = @(%s)
$resultFile = '%s'
$succeeded = @()
$failed = @()
$errs = @()
$allAdapters = @(Get-NetAdapter -ErrorAction Stop)
foreach ($n in $names) {
  try {
    $matched = @($allAdapters | Where-Object { $_.Name -eq $n })
    if ($matched.Count -eq 0) {
      throw ('Adapter not found: ' + $n)
    }
    $matched | %s
    $succeeded += $n
  } catch {
    $failed += $n
    $errs += ($n + ': ' + $_.Exception.Message)
  }
}
$ok = ($failed.Count -eq 0)
@{ ok = $ok; succeeded = $succeeded; failed = $failed; error = ($errs -join '; ') } | ConvertTo-Json -Compress | Set-Content -LiteralPath $resultFile -Encoding UTF8
if (-not $ok) { exit 1 }
`, strings.Join(quoted, ", "), esc(resultPath), actionVerb)
}
