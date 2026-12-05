param(
    [Parameter(Mandatory=$true)][string]$OutputDirectory,
    [ValidateSet('light','dark')][string]$Theme = 'light'
)
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class AgentDeckWinProbe {
    private delegate bool EnumCallback(IntPtr hwnd, IntPtr param);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumCallback cb, IntPtr param);
    [DllImport("user32.dll")] private static extern bool IsWindowVisible(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint pid);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] private static extern int GetWindowText(IntPtr hwnd, System.Text.StringBuilder text, int count);
    [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
    [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr hwnd, out Rect rect);
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hwnd);
    [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr hwnd, IntPtr after, int x, int y, int width, int height, uint flags);
    [DllImport("user32.dll")] public static extern bool MoveWindow(IntPtr hwnd, int x, int y, int width, int height, bool redraw);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern bool PostMessage(IntPtr hwnd, uint msg, IntPtr wparam, IntPtr lparam);
    [StructLayout(LayoutKind.Sequential)] public struct Rect { public int Left, Top, Right, Bottom; }
    public static IntPtr FindByPid(int pid) {
        IntPtr found = IntPtr.Zero;
        EnumWindows((hwnd, _) => {
            uint owner; GetWindowThreadProcessId(hwnd, out owner);
            if (owner == pid && IsWindowVisible(hwnd)) {
                var sb = new System.Text.StringBuilder(512);
                GetWindowText(hwnd, sb, 512);
                if (sb.ToString().StartsWith("AgentDeck")) { found = hwnd; return false; }
            }
            return true;
        }, IntPtr.Zero);
        return found;
    }
}
'@

[void][AgentDeckWinProbe]::SetProcessDPIAware()
$appDir = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $appDir 'agent_deck.exe'
if (-not (Test-Path -LiteralPath $exe)) { throw "程序不存在: $exe" }
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null

$start = [Diagnostics.ProcessStartInfo]::new()
$start.FileName = $exe
$start.Arguments = "--demo --theme $Theme"
$start.WorkingDirectory = $appDir
$start.UseShellExecute = $false
$start.RedirectStandardOutput = $true
$start.RedirectStandardError = $true

$sw = [Diagnostics.Stopwatch]::StartNew()
$proc = [Diagnostics.Process]::Start($start)
$stdout = $proc.StandardOutput.ReadToEndAsync()
$stderr = $proc.StandardError.ReadToEndAsync()

try {
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    $hwnd = [IntPtr]::Zero
    while ($true) {
        $proc.Refresh()
        if ($proc.HasExited) { throw "程序提前退出，退出码: $($proc.ExitCode)" }
        $hwnd = [AgentDeckWinProbe]::FindByPid($proc.Id)
        if ($hwnd -ne [IntPtr]::Zero) { break }
        if ([DateTime]::UtcNow -gt $deadline) { throw '等待原生窗口出现超时' }
        Start-Sleep -Milliseconds 100
    }
    $startupMs = $sw.ElapsedMilliseconds

    [void][AgentDeckWinProbe]::MoveWindow($hwnd, 50, 50, 1280, 800, $true)
    [void][AgentDeckWinProbe]::SetWindowPos($hwnd, [IntPtr](-1), 0, 0, 0, 0, 0x43)
    [void][AgentDeckWinProbe]::SetForegroundWindow($hwnd)
    Start-Sleep -Milliseconds 900

    $rect = [AgentDeckWinProbe+Rect]::new()
    if (-not [AgentDeckWinProbe]::GetWindowRect($hwnd, [ref]$rect)) { throw '读取窗口矩形失败' }
    $bmp = [Drawing.Bitmap]::new($rect.Right - $rect.Left, $rect.Bottom - $rect.Top)
    $g = [Drawing.Graphics]::FromImage($bmp)
    try {
        $g.CopyFromScreen($rect.Left, $rect.Top, 0, 0, $bmp.Size)
        $outPng = Join-Path $OutputDirectory "real_win_$Theme.png"
        $bmp.Save($outPng, [Drawing.Imaging.ImageFormat]::Png)
    } finally {
        $g.Dispose()
        $bmp.Dispose()
        [void][AgentDeckWinProbe]::SetWindowPos($hwnd, [IntPtr](-2), 0, 0, 0, 0, 0x3)
    }

    $proc.Refresh()
    $memMb = [Math]::Round($proc.WorkingSet64 / 1MB, 2)
    $element = [Windows.Automation.AutomationElement]::FromHandle($hwnd)
    $nodes = $element.FindAll([Windows.Automation.TreeScope]::Descendants, [Windows.Automation.Condition]::TrueCondition)

    $summary = @{
        theme              = $Theme
        pid                = $proc.Id
        startupMs          = $startupMs
        workingSetMb       = $memMb
        windowTitle        = $element.Current.Name
        accessibilityNodes = $nodes.Count
        screenshot         = $outPng
    }
    $summary | ConvertTo-Json -Depth 3 | Set-Content -LiteralPath (Join-Path $OutputDirectory "real_win_$Theme.json") -Encoding UTF8
    Write-Host "[verify] theme=$Theme pid=$($proc.Id) startup=${startupMs}ms mem=${memMb}MB uiaNodes=$($nodes.Count) -> $outPng"
} finally {
    if (-not $proc.HasExited) {
        if ($hwnd -ne [IntPtr]::Zero) {
            [void][AgentDeckWinProbe]::PostMessage($hwnd, 0x0010, [IntPtr]::Zero, [IntPtr]::Zero)
        }
        if (-not $proc.WaitForExit(4000)) {
            $proc.Kill()
            [void]$proc.WaitForExit(2000)
        }
    }
    $stdout.Result | Set-Content -LiteralPath (Join-Path $OutputDirectory "real_win_${Theme}_stdout.log") -Encoding UTF8
    $stderr.Result | Set-Content -LiteralPath (Join-Path $OutputDirectory "real_win_${Theme}_stderr.log") -Encoding UTF8
    $proc.Dispose()
}
