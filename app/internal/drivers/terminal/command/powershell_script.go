package shellcmd

import (
	"encoding/base64"
	"encoding/json"
)

// The script inherits the caller's functions and aliases; all injected values
// remain JSON data and native applications receive a real argv array.
func powerShellEntry(executable, input string) string {
	script := "[CmdletBinding()] param()\n" + powerShellSetup(executable, input) + powerShellRunner
	return "& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(script)) + "'))))"
}

func powerShellSetup(executable, input string) string {
	setup, _ := json.Marshal([]string{executable, input})
	return "$ProgressPreference='SilentlyContinue'\n$adSetup = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString(setup) + "')) | ConvertFrom-Json\n$adRunner=$adSetup[0]; $adInputPath=$adSetup[1]\n"
}

const powerShellRunner = `
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$OutputEncoding = [Text.UTF8Encoding]::new($false)
$adInput = [IO.File]::ReadAllText($adInputPath, [Text.Encoding]::UTF8) | ConvertFrom-Json
$adBindings = $adInput.bindings
$adStatus = [pscustomobject]@{ NativeCalled=$false; Code=0 }
$adParameterPlans = [Collections.Generic.List[object]]::new()
function InvokeADCommand {
    [CmdletBinding(PositionalBinding=$false)]
    param([Parameter(ValueFromRemainingArguments=$true)][object[]]$Arguments, [Parameter(ValueFromPipeline=$true)][object]$PipelineObject)
    $plan = $adParameterPlans[[int]$Arguments[0]]
    $original = @($Arguments | Select-Object -Skip 1)
    if ($original.Count -eq 0) { throw 'Empty command' }
    $bound = @($original | ForEach-Object {
        $v = [string]$_
        foreach ($p in $adBindings.PSObject.Properties) { $v = $v.Replace($p.Name, [string]$p.Value) }
        $v
    })
    $ci = Get-Command -Name $bound[0] -ErrorAction Stop
    while ($ci.CommandType -eq 'Alias') { $ci = $ci.ResolvedCommand }
    if ($ci.CommandType -eq 'Application') {
        $nativeInput = [IO.Path]::GetTempFileName()
        try {
            $bound[0] = $ci.Path
            [IO.File]::WriteAllText($nativeInput, (ConvertTo-Json -InputObject $bound -Compress), [Text.UTF8Encoding]::new($false))
            if ($MyInvocation.ExpectingInput) { $input | & $adRunner --internal-command-native $nativeInput }
            else { & $adRunner --internal-command-native $nativeInput }
            $global:LASTEXITCODE = $LASTEXITCODE
            $adStatus.NativeCalled=$true; $adStatus.Code=$LASTEXITCODE
            if ($LASTEXITCODE -ne 0) {
                $ErrorActionPreference = 'Continue'
                $PSCmdlet.WriteError([Management.Automation.ErrorRecord]::new([Exception]::new('Command failed'), 'NativeCommandFailed', [Management.Automation.ErrorCategory]::NotSpecified, $ci.Path))
            }
        } finally { if ([IO.File]::Exists($nativeInput)) { [IO.File]::Delete($nativeInput) } }
    } else {
        $named = @{}
        $positional = [Collections.Generic.List[object]]::new()
        for ($i=1; $i -lt $original.Count; $i++) {
            $token = [string]$original[$i]
            $name = ($token.TrimStart('-') -split ':',2)[0]
            if ($token.StartsWith('-') -and $plan -contains $name) {
                $matches = @($ci.Parameters.Keys | Where-Object { $_ -eq $name -or $ci.Parameters[$_].Aliases -contains $name })
                if ($matches.Count -eq 0) { $matches = @($ci.Parameters.Keys | Where-Object { $_.StartsWith($name,[StringComparison]::OrdinalIgnoreCase) }) }
                if ($matches.Count -ne 1) { throw ('Unknown or ambiguous parameter: '+$name) }
                $canonical = $matches[0]
                if ($token.Contains(':')) {
                    $v = ([string]$bound[$i] -split ':',2)[1]
                    if ($ci.Parameters[$canonical].ParameterType -eq [Management.Automation.SwitchParameter]) { $v = [bool]::Parse($v) }
                    $named[$canonical] = $v
                } elseif ($ci.Parameters[$canonical].ParameterType -eq [Management.Automation.SwitchParameter]) {
                    $named[$canonical] = $true
                } else {
                    $i++
                    if ($i -ge $bound.Count) { throw ('Missing parameter value: '+$name) }
                    $named[$canonical] = $bound[$i]
                }
            } else { $positional.Add($bound[$i]) }
        }
        $tail = $positional.ToArray()
        if ($MyInvocation.ExpectingInput) { $input | & $ci @named @tail } else { & $ci @named @tail }
    }
}
$tokens = $null; $parseErrors = $null
$ast = [Management.Automation.Language.Parser]::ParseInput($adInput.script, [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -gt 0) { throw $parseErrors[0] }
$commands = @($ast.FindAll({ param($n) $n -is [Management.Automation.Language.CommandAst] }, $true))
$script = [string]$adInput.script
foreach ($c in ($commands | Sort-Object { $_.Extent.StartOffset } -Descending)) {
    $start = $c.Extent.StartOffset
    $end = $c.CommandElements[0].Extent.StartOffset
    $plan = @($c.CommandElements | Where-Object { $_ -is [Management.Automation.Language.CommandParameterAst] } | ForEach-Object { $_.ParameterName })
    $planID = $adParameterPlans.Count
    $adParameterPlans.Add($plan)
    $script = $script.Substring(0,$start) + ('InvokeADCommand -- '+$planID+' ') + $script.Substring($end)
}
& ([scriptblock]::Create($script))
if ($adStatus.NativeCalled -and $adStatus.Code -ne 0) {
    $ErrorActionPreference='Continue'
    $PSCmdlet.WriteError([Management.Automation.ErrorRecord]::new([Exception]::new('Command failed'), 'NativeCommandFailed', [Management.Automation.ErrorCategory]::NotSpecified, $null))
}
`
