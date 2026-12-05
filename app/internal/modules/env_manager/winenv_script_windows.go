//go:build windows

package envmgr

import (
	"fmt"
	"strings"

	winreg "golang.org/x/sys/windows/registry"
)

func buildEnvRegistryApplyScript(payloadPath, resultPath string, root winreg.Key, subPath string) string {
	quote := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$payloadFile = '%s'
$resultFile = '%s'
try {
  Add-Type -TypeDefinition @'
%s
'@
  $items = ConvertFrom-Json -InputObject ([IO.File]::ReadAllText($payloadFile))
  $changes = New-Object 'System.Collections.Generic.List[EnvTxnChange]'
  foreach ($it in @($items)) {
    if ($null -eq $it.expected) { throw 'Missing expected registry state' }
    $ch = New-Object EnvTxnChange
    $ch.Name = [string]$it.name
    $ch.Delete = [bool]$it.delete
    $ch.Value = [string]$it.value
    $ch.RegType = [string]$it.regType
    $ch.ExpectedExists = [bool]$it.expected.existed
    $ch.ExpectedValue = [string]$it.expected.value
    $ch.ExpectedType = [string]$it.expected.regType
    $changes.Add($ch)
  }
  [EnvRegistryTxn]::Apply([UIntPtr]::new([UInt64]%d), '%s', $changes.ToArray())
  $result = @{ ok = $true; error = ''; conflict = $false; name = '' }
} catch {
  $cause = $_.Exception.GetBaseException()
  $isConflict = $cause.GetType().Name -eq 'EnvTxnConflict'
  $name = ''
  if ($isConflict) { $name = $cause.VariableName }
  $result = @{ ok = $false; error = $cause.Message; conflict = $isConflict; name = $name }
}
[IO.File]::WriteAllText($resultFile, ($result | ConvertTo-Json -Compress), [Text.UTF8Encoding]::new($false))
if (-not $result.ok) { exit 1 }
`, quote(payloadPath), quote(resultPath), envRegistryTxnSource, uint64(root), quote(subPath))
}

const envRegistryTxnSource = `using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32;
using Microsoft.Win32.SafeHandles;

public sealed class EnvTxnChange {
    public string Name, Value, RegType, ExpectedValue, ExpectedType;
    public bool Delete, ExpectedExists;
}
public sealed class EnvTxnConflict : Exception {
    public string VariableName;
    public EnvTxnConflict(string name) : base("Environment changed: " + name) { VariableName = name; }
}
public static class EnvRegistryTxn {
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)] [DllImport("ktmw32.dll", SetLastError=true)] static extern IntPtr CreateTransaction(IntPtr attrs, IntPtr uow, uint options, uint isolation, uint flags, uint timeout, IntPtr description);
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)] [DllImport("ktmw32.dll", SetLastError=true)] static extern bool CommitTransaction(IntPtr transaction);
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)] [DllImport("ktmw32.dll")] static extern bool RollbackTransaction(IntPtr transaction);
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)] [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr handle);
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)] [DllImport("advapi32.dll", CharSet=CharSet.Unicode)] static extern int RegCreateKeyTransacted(UIntPtr root, string path, uint reserved, IntPtr cls, uint options, uint access, IntPtr attrs, out IntPtr key, IntPtr disposition, IntPtr transaction, IntPtr extended);
    static void Fail(int error) {
        if (error == 6800) throw new EnvTxnConflict("Environment");
        throw new Win32Exception(error);
    }
    public static void Apply(UIntPtr root, string path, EnvTxnChange[] changes) {
        IntPtr tx = CreateTransaction(IntPtr.Zero, IntPtr.Zero, 0, 0, 0, 10000, IntPtr.Zero);
        if (tx == IntPtr.Zero || tx == new IntPtr(-1)) Fail(Marshal.GetLastWin32Error());
        try {
            IntPtr nativeKey;
            int error = RegCreateKeyTransacted(root, path, 0, IntPtr.Zero, 0, 3, IntPtr.Zero, out nativeKey, IntPtr.Zero, tx, IntPtr.Zero);
            if (error != 0) Fail(error);
            using (var handle = new SafeRegistryHandle(nativeKey, true))
            using (var key = RegistryKey.FromHandle(handle)) {
                foreach (var ch in changes) {
                    object value = key.GetValue(ch.Name, null, RegistryValueOptions.DoNotExpandEnvironmentNames);
                    bool exists = value != null;
                    if (exists != ch.ExpectedExists) throw new EnvTxnConflict(ch.Name);
                    if (exists) {
                        var expectedKind = ch.ExpectedType == "REG_EXPAND_SZ" ? RegistryValueKind.ExpandString : RegistryValueKind.String;
                        if (!(value is string) || key.GetValueKind(ch.Name) != expectedKind || !String.Equals((string)value, ch.ExpectedValue, StringComparison.Ordinal)) throw new EnvTxnConflict(ch.Name);
                    }
                }
                foreach (var ch in changes) {
                    if (ch.Delete) key.DeleteValue(ch.Name, false);
                    else {
                        if (ch.RegType != "REG_SZ" && ch.RegType != "REG_EXPAND_SZ") throw new ArgumentException("Unsupported registry type");
                        key.SetValue(ch.Name, ch.Value, ch.RegType == "REG_EXPAND_SZ" ? RegistryValueKind.ExpandString : RegistryValueKind.String);
                    }
                }
            }
            if (!CommitTransaction(tx)) Fail(Marshal.GetLastWin32Error());
        } finally { RollbackTransaction(tx); CloseHandle(tx); }
    }
}`
