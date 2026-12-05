$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)

$specB64 = $env:AGENTDECK_JOB_SPEC_B64
if ([string]::IsNullOrWhiteSpace($specB64)) {
    throw 'Missing AGENTDECK_JOB_SPEC_B64 environment variable'
}
$specJson = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($specB64))
$spec = $specJson | ConvertFrom-Json

$FilePath = [string]$spec.filePath
$WorkingDirectory = if ($null -ne $spec.workingDirectory) { [string]$spec.workingDirectory } else { '' }
$TimeoutSec = if ($null -ne $spec.timeoutSec) { [int]$spec.timeoutSec } else { 900 }
[string[]]$ArgumentList = @()
if ($null -ne $spec.args) {
    $ArgumentList = @($spec.args | ForEach-Object { [string]$_ })
}

Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;

public static class AgentDeckJobRunner {
    private const uint CREATE_SUSPENDED = 0x00000004;
    private const uint JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE = 0x00002000;
    private const int JobObjectExtendedLimitInformation = 9;
    private const uint WAIT_OBJECT_0 = 0x00000000;
    private const uint WAIT_TIMEOUT = 0x00000102;

    [StructLayout(LayoutKind.Sequential)]
    private struct IO_COUNTERS {
        public ulong ReadOperationCount;
        public ulong WriteOperationCount;
        public ulong OtherOperationCount;
        public ulong ReadTransferCount;
        public ulong WriteTransferCount;
        public ulong OtherTransferCount;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct JOBOBJECT_BASIC_LIMIT_INFORMATION {
        public long PerProcessUserTimeLimit;
        public long PerJobUserTimeLimit;
        public uint LimitFlags;
        public UIntPtr MinimumWorkingSetSize;
        public UIntPtr MaximumWorkingSetSize;
        public uint ActiveProcessLimit;
        public UIntPtr Affinity;
        public uint PriorityClass;
        public uint SchedulingClass;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION {
        public JOBOBJECT_BASIC_LIMIT_INFORMATION BasicLimitInformation;
        public IO_COUNTERS IoInfo;
        public UIntPtr ProcessMemoryLimit;
        public UIntPtr JobMemoryLimit;
        public UIntPtr PeakProcessMemoryUsed;
        public UIntPtr PeakJobMemoryUsed;
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct STARTUPINFOW {
        public int cb;
        public string lpReserved;
        public string lpDesktop;
        public string lpTitle;
        public int dwX;
        public int dwY;
        public int dwXSize;
        public int dwYSize;
        public int dwXCountChars;
        public int dwYCountChars;
        public int dwFillAttribute;
        public int dwFlags;
        public short wShowWindow;
        public short cbReserved2;
        public IntPtr lpReserved2;
        public IntPtr hStdInput;
        public IntPtr hStdOutput;
        public IntPtr hStdError;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct PROCESS_INFORMATION {
        public IntPtr hProcess;
        public IntPtr hThread;
        public uint dwProcessId;
        public uint dwThreadId;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern IntPtr CreateJobObjectW(IntPtr lpJobAttributes, string lpName);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool SetInformationJobObject(IntPtr hJob, int infoClass, IntPtr lpInfo, uint cbInfo);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool AssignProcessToJobObject(IntPtr hJob, IntPtr hProcess);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool TerminateJobObject(IntPtr hJob, uint uExitCode);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern bool CreateProcessW(
        string lpApplicationName,
        StringBuilder lpCommandLine,
        IntPtr lpProcessAttributes,
        IntPtr lpThreadAttributes,
        bool bInheritHandles,
        uint dwCreationFlags,
        IntPtr lpEnvironment,
        string lpCurrentDirectory,
        ref STARTUPINFOW lpStartupInfo,
        out PROCESS_INFORMATION lpProcessInformation
    );

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern uint ResumeThread(IntPtr hThread);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern uint WaitForSingleObject(IntPtr hHandle, uint dwMilliseconds);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool GetExitCodeProcess(IntPtr hProcess, out uint lpExitCode);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool TerminateProcess(IntPtr hProcess, uint uExitCode);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool CloseHandle(IntPtr hObject);

    public static string QuoteArg(string arg) {
        if (arg == null) return "\"\"";
        if (arg.Length > 0 && arg.IndexOfAny(new[] { ' ', '\t', '\n', '\v', '"' }) == -1) {
            return arg;
        }
        var sb = new StringBuilder();
        sb.Append('"');
        int backslashes = 0;
        foreach (char c in arg) {
            if (c == '\\') {
                backslashes++;
            } else if (c == '"') {
                sb.Append('\\', backslashes * 2 + 1);
                sb.Append('"');
                backslashes = 0;
            } else {
                if (backslashes > 0) {
                    sb.Append('\\', backslashes);
                    backslashes = 0;
                }
                sb.Append(c);
            }
        }
        if (backslashes > 0) sb.Append('\\', backslashes * 2);
        sb.Append('"');
        return sb.ToString();
    }

    public static int Run(string filePath, string[] args, string workingDir, int timeoutMs) {
        IntPtr job = CreateJobObjectW(IntPtr.Zero, null);
        if (job == IntPtr.Zero) {
            throw new Win32Exception(Marshal.GetLastWin32Error(), "CreateJobObjectW failed");
        }
        IntPtr procHandle = IntPtr.Zero;
        IntPtr threadHandle = IntPtr.Zero;
        IntPtr infoPtr = IntPtr.Zero;
        try {
            var info = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
            info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
            int infoSize = Marshal.SizeOf(typeof(JOBOBJECT_EXTENDED_LIMIT_INFORMATION));
            infoPtr = Marshal.AllocHGlobal(infoSize);
            Marshal.StructureToPtr(info, infoPtr, false);
            if (!SetInformationJobObject(job, JobObjectExtendedLimitInformation, infoPtr, (uint)infoSize)) {
                throw new Win32Exception(Marshal.GetLastWin32Error(), "SetInformationJobObject failed");
            }

            var cmdLine = new StringBuilder(QuoteArg(filePath));
            if (args != null) {
                foreach (var a in args) {
                    cmdLine.Append(' ').Append(QuoteArg(a));
                }
            }

            var si = new STARTUPINFOW();
            si.cb = Marshal.SizeOf(typeof(STARTUPINFOW));
            PROCESS_INFORMATION pi;
            string cwd = string.IsNullOrWhiteSpace(workingDir) ? null : workingDir;
            if (!CreateProcessW(null, cmdLine, IntPtr.Zero, IntPtr.Zero, true, CREATE_SUSPENDED, IntPtr.Zero, cwd, ref si, out pi)) {
                throw new Win32Exception(Marshal.GetLastWin32Error(), "CreateProcessW failed: " + filePath);
            }
            procHandle = pi.hProcess;
            threadHandle = pi.hThread;

            if (!AssignProcessToJobObject(job, procHandle)) {
                int err = Marshal.GetLastWin32Error();
                TerminateProcess(procHandle, 1);
                throw new Win32Exception(err, "AssignProcessToJobObject failed");
            }

            if (ResumeThread(threadHandle) == uint.MaxValue) {
                int err = Marshal.GetLastWin32Error();
                TerminateJobObject(job, 1);
                throw new Win32Exception(err, "ResumeThread failed");
            }

            var sw = Stopwatch.StartNew();
            while (true) {
                uint remaining = timeoutMs > 0 ? (uint)Math.Max(0, timeoutMs - (int)sw.ElapsedMilliseconds) : 200u;
                uint slice = Math.Min(200u, remaining == 0 && timeoutMs > 0 ? 0u : Math.Max(1u, remaining));
                uint wait = WaitForSingleObject(procHandle, slice);
                if (wait == WAIT_OBJECT_0) {
                    uint exitCode;
                    if (!GetExitCodeProcess(procHandle, out exitCode)) {
                        throw new Win32Exception(Marshal.GetLastWin32Error(), "GetExitCodeProcess failed");
                    }
                    // 确保子进程退出后一并回收其遗留的任何后台孙进程
                    TerminateJobObject(job, exitCode);
                    return unchecked((int)exitCode);
                }
                if (wait != WAIT_TIMEOUT) {
                    TerminateJobObject(job, 1);
                    throw new Win32Exception(Marshal.GetLastWin32Error(), "WaitForSingleObject failed");
                }
                if (timeoutMs > 0 && sw.ElapsedMilliseconds >= timeoutMs) {
                    TerminateJobObject(job, 124);
                    return 124;
                }
            }
        } finally {
            if (infoPtr != IntPtr.Zero) Marshal.FreeHGlobal(infoPtr);
            if (threadHandle != IntPtr.Zero) CloseHandle(threadHandle);
            if (procHandle != IntPtr.Zero) CloseHandle(procHandle);
            if (job != IntPtr.Zero) {
                TerminateJobObject(job, 1);
                CloseHandle(job);
            }
        }
    }
}
'@

$resolvedExe = $FilePath
if (-not (Test-Path -LiteralPath $resolvedExe)) {
    $cmd = Get-Command $FilePath -ErrorAction Stop | Select-Object -First 1
    $resolvedExe = $cmd.Source
}
$timeoutMs = if ($TimeoutSec -gt 0) { $TimeoutSec * 1000 } else { 0 }
$code = [AgentDeckJobRunner]::Run($resolvedExe, $ArgumentList, $WorkingDirectory, $timeoutMs)
exit $code
