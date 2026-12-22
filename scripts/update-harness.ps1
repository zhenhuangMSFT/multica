#requires -Version 7.2
param(
    [Parameter(Mandatory)][ValidateSet('codex', 'copilot', 'claude', 'all')][string]$Provider,
    [string]$Root = "$env:LOCALAPPDATA\Multica\harnesses",
    [switch]$RegisterDaily
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$claudeBase = 'https://downloads.claude.ai/claude-code-releases'

function Get-ClaudeRelease {
    $stable = (Invoke-RestMethod -Uri "$claudeBase/stable" -TimeoutSec 30).Trim()
    if ($stable -cnotmatch '\A[0-9]+\.[0-9]+\.[0-9]+\z') { throw 'No stable Claude release' }
    $manifest = Invoke-RestMethod -Uri "$claudeBase/$stable/manifest.json" -TimeoutSec 30
    $asset = $manifest.platforms.'win32-x64'
    if ($manifest.version -cne $stable -or $asset.binary -cne 'claude.exe' -or
        $asset.checksum -notmatch '\A[0-9a-f]{64}\z') { throw 'Invalid Claude release manifest' }
    return @{ Version = [version]$stable; Hash = $asset.checksum.ToLowerInvariant() }
}

function Install-ClaudeRelease($Release) {
    $version = $Release.Version
    $destination = Join-Path $homeDir "$version-$($Release.Hash)"
    $staging = Join-Path $homeDir ([guid]::NewGuid().ToString('N'))
    try {
        $directory = $destination
        if (!(Test-Path -LiteralPath $destination)) {
            $directory = (New-Item -ItemType Directory -Path $staging).FullName
            Invoke-WebRequest -Uri "$claudeBase/$version/win32-x64/claude.exe" -OutFile "$directory\claude.exe" -TimeoutSec 300
        }
        $binary = "$directory\claude.exe"
        if ((Get-Item -LiteralPath $directory).LinkType -or (Get-Item -LiteralPath $binary).LinkType -or
            (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash -ne $Release.Hash) {
            throw 'Claude SHA-256 verification failed'
        }
        $signature = Get-AuthenticodeSignature -LiteralPath $binary
        if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch '^CN="Anthropic, PBC"(?:,|$)') {
            throw 'Invalid Claude signature or publisher'
        }
        if ((Get-HarnessVersion $directory) -ne $version) { throw "Unexpected Claude version, expected $version" }
        if ($directory -ne $destination) { [IO.Directory]::Move($directory, $destination) }
        return $destination
    } finally {
        if (Test-Path -LiteralPath $staging) { Remove-Item -LiteralPath $staging -Recurse -Force }
    }
}

function Get-StableRelease([string]$Package) {
    $versions = & npm.cmd view $Package versions --json --fetch-retries=1 --fetch-timeout=30000
    if ($LASTEXITCODE) { throw "Cannot query $Package" }
    $latest = ($versions | ConvertFrom-Json) | Where-Object { $_ -cmatch '^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$' } |
        ForEach-Object { [version]$_ } | Sort-Object -Descending | Select-Object -First 1
    if (!$latest) { throw "No stable version of $Package" }
    return $latest
}

function Install-NpmPackage([string]$Package, [version]$Version, [string]$Prefix) {
    & npm.cmd install --global --prefix $Prefix "$Package@$Version" --ignore-scripts --include=optional --no-audit --no-fund --fetch-retries=1 --fetch-timeout=60000 | Out-Host
    if ($LASTEXITCODE) { throw "Cannot install $Package@$Version" }
    $executables = @(Get-ChildItem -LiteralPath "$Prefix\node_modules" -Recurse -File -Filter "$Provider.exe")
    if ($executables.Count -ne 1) { throw "Expected one native $Provider executable" }
    return $executables[0].DirectoryName
}

function Read-HarnessVersion([string]$Text) {
    if ($Provider -eq 'claude') {
        if ($Text -cnotmatch '^(\d+\.\d+\.\d+) \(Claude Code\)$') { throw 'Cannot verify Claude version' }
        return [version]$Matches[1]
    }
    if ($Text -notmatch '^(?:codex-cli |GitHub Copilot (?:CLI )?(?:version )?|copilot )?v?(\d+\.\d+\.\d+)\.?(?=\s|$)') {
        throw "Cannot verify $Provider version"
    }
    return [version]$Matches[1]
}

function Get-HarnessVersion([string]$Directory) {
    $start = [Diagnostics.ProcessStartInfo]::new((Join-Path $Directory "$Provider.exe"), '--version')
    if ($Provider -eq 'copilot') { $start.Environment['COPILOT_AUTO_UPDATE'] = 'false' }
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $process = [Diagnostics.Process]::Start($start)
    try {
        $output = $process.StandardOutput.ReadToEndAsync()
        if (!$process.WaitForExit(15000)) {
            $process.Kill($true)
            throw "$Provider version probe timed out"
        }
        if ($process.ExitCode -ne 0 -or !$output.Wait(1000)) { throw "$Provider probe failed" }
        return Read-HarnessVersion $output.Result.Trim()
    } finally { $process.Dispose() }
}

function Set-LiveJunction([string]$Current, [string]$Staged) {
    if (!('Multica.HarnessJunction' -as [type])) {
        Add-Type -TypeDefinition @"
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

namespace Multica {
    public static class HarnessJunction {
        const uint OpenReparsePoint = 0x00200000, BackupSemantics = 0x02000000;
        const uint GetReparsePoint = 0x900A8, SetReparsePoint = 0x900A4;
        const uint GenericWrite = 0x40000000, MountPointTag = 0xA0000003;

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        static extern SafeFileHandle CreateFile(string path, uint access, uint share,
            IntPtr security, uint disposition, uint flags, IntPtr template);

        [DllImport("kernel32.dll", SetLastError = true)]
        static extern bool DeviceIoControl(SafeFileHandle handle, uint code,
            byte[] input, int inputLength, [Out] byte[] output, int outputLength,
            out int returned, IntPtr overlapped);

        static SafeFileHandle Open(string path, uint access) {
            var handle = CreateFile(path, access, 7, IntPtr.Zero, 3,
                OpenReparsePoint | BackupSemantics, IntPtr.Zero);
            if (handle.IsInvalid) throw new Win32Exception(Marshal.GetLastWin32Error());
            return handle;
        }

        public static void Replace(string current, string staged) {
            var data = new byte[16384];
            int length;
            using (var source = Open(staged, 0)) {
                if (!DeviceIoControl(source, GetReparsePoint, null, 0, data, data.Length, out length, IntPtr.Zero))
                    throw new Win32Exception(Marshal.GetLastWin32Error());
            }
            if (BitConverter.ToUInt32(data, 0) != MountPointTag)
                throw new ArgumentException("Expected a staged junction");
            using (var target = Open(current, GenericWrite)) {
                if (!DeviceIoControl(target, SetReparsePoint, data, length, null, 0, out _, IntPtr.Zero))
                    throw new Win32Exception(Marshal.GetLastWin32Error());
            }
        }
    }
}
"@
    }
    [Multica.HarnessJunction]::Replace($Current, $Staged)
}

function Complete-RollbackLink([string]$Current, [string]$Previous, [string]$Pending) {
    if ((Get-Item -LiteralPath $Current).Target -eq (Get-Item -LiteralPath $Pending).Target) {
        [IO.Directory]::Delete($Pending)
    } elseif (Test-Path -LiteralPath $Previous) {
        Set-LiveJunction $Previous $Pending
        [IO.Directory]::Delete($Pending)
    } else {
        [IO.Directory]::Move($Pending, $Previous)
    }
}

function Update-Harness {
    $current = Join-Path $homeDir 'current'
    $previous = Join-Path $homeDir 'previous'
    $pending = Join-Path $homeDir 'pending-rollback'
    foreach ($link in $current, $previous, $pending) {
        if ((Test-Path -LiteralPath $link) -and (Get-Item -LiteralPath $link).LinkType -ne 'Junction') {
            throw "Not a managed junction: $link"
        }
    }
    if (Test-Path -LiteralPath $pending) {
        if (Test-Path -LiteralPath $current) {
            Complete-RollbackLink $current $previous $pending
        } else {
            [IO.Directory]::Move($pending, $current)
        }
    }
    if (!(Test-Path -LiteralPath $current) -and (Test-Path -LiteralPath $previous)) {
        [IO.Directory]::Move($previous, $current)
    }
    if ($Provider -eq 'claude') {
        $release = Get-ClaudeRelease
        $latest = $release.Version
    } else {
        $package = if ($Provider -eq 'codex') { '@openai/codex' } else { '@github/copilot' }
        $latest = Get-StableRelease $package
    }
    if ((Test-Path -LiteralPath $current) -and (Get-HarnessVersion $current) -ge $latest) { return }

    if ($Provider -eq 'claude') {
        $candidate = Install-ClaudeRelease $release
    } else {
        $candidate = Install-NpmRelease $package $latest
    }
    $next = Join-Path $homeDir "$([guid]::NewGuid().ToString('N')).next"
    New-Item -ItemType Junction -Path $next -Target $candidate | Out-Null
    if (Test-Path -LiteralPath $current) {
        try {
            New-Item -ItemType Junction -Path $pending -Target (Get-Item -LiteralPath $current).Target | Out-Null
            Set-LiveJunction $current $next
            Complete-RollbackLink $current $previous $pending
        } finally { [IO.Directory]::Delete($next) }
    } else {
        [IO.Directory]::Move($next, $current)
    }
    Write-Output "Activated $Provider $latest at $current\$Provider.exe"
}

function Install-NpmRelease([string]$Package, [version]$Latest) {
    $prefix = Join-Path $homeDir "$latest-$([guid]::NewGuid().ToString('N'))"
    try {
        $candidate = Install-NpmPackage $Package $Latest $prefix
        if ((Get-HarnessVersion $candidate) -ne $latest) { throw "Unexpected $Provider version, expected $latest" }
    } catch {
        if (Test-Path -LiteralPath $prefix) {
            $failed = Get-Item -LiteralPath $prefix
            if (!$failed.LinkType -and $failed.Parent.FullName -eq $homeDir -and $failed.FullName -eq $prefix) {
                Remove-Item -LiteralPath $failed.FullName -Recurse -Force
            }
        }
        throw
    }
    return $candidate
}

function Get-DailyTaskParameters([string]$UserSid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value) {
    $arguments = '-NoProfile -NonInteractive -File "{0}" -Provider {1} -Root "{2}"' -f $PSCommandPath, $Provider, (Split-Path $homeDir)
    $action = New-ScheduledTaskAction -Execute "$PSHOME\pwsh.exe" -Argument $arguments
    $trigger = New-ScheduledTaskTrigger -Daily -At '03:00'
    $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -ExecutionTimeLimit (New-TimeSpan -Minutes 15) -MultipleInstances IgnoreNew
    return @{
        TaskName = "Multica-Update-$Provider-$UserSid"
        Action = $action
        Trigger = $trigger
        Settings = $settings
        Description = "Update managed Multica $Provider releases"
    }
}

function Ensure-DailyTask($Parameters, [scriptblock]$Lookup, [scriptblock]$Register) {
    $name = $Parameters.TaskName
    try {
        $existing = & $Lookup $name
    } catch {
        if (($_.FullyQualifiedErrorId -split ',', 2)[0] -ne 'CmdletizationQuery_NotFound_TaskPath') { throw }
        $existing = $null
    }
    if ($null -eq $existing) {
        & $Register $Parameters
        return
    }

    $owner = $existing.Principal.UserId
    if ($owner -and $owner -notlike 'S-1-*') {
        try {
            $owner = [Security.Principal.NTAccount]::new($owner).Translate([Security.Principal.SecurityIdentifier]).Value
        } catch { throw "Conflicting scheduled task '$name': cannot verify owner" }
    }
    $actions = @($existing.Actions)
    if ($owner -ne [Security.Principal.WindowsIdentity]::GetCurrent().User.Value -or
        $actions.Count -ne 1 -or !$actions[0].PSObject.Properties['Execute'] -or
        $actions[0].Execute -ne $Parameters.Action.Execute -or
        $actions[0].Arguments -ne $Parameters.Action.Arguments -or $actions[0].WorkingDirectory) {
        throw "Conflicting scheduled task '$name': owner or action differs; inspect it in Task Scheduler before retrying"
    }
    Write-Verbose "Keeping existing task '$name' and its schedule"
}

function Invoke-ProviderUpdate([string]$Provider, [scriptblock]$Lookup, [scriptblock]$Register) {
    $homeDir = [IO.Directory]::CreateDirectory((Join-Path $Root $Provider)).FullName
    $lock = [IO.File]::Open("$homeDir\update.lock", 'OpenOrCreate', 'Write', 'None')
    try {
        Push-Location -LiteralPath $homeDir
        try { Update-Harness } finally { Pop-Location }
        if ($RegisterDaily) {
            Ensure-DailyTask (Get-DailyTaskParameters) $Lookup $Register
        }
    } finally { $lock.Dispose() }
}

function Invoke-HarnessUpdates([scriptblock]$Lookup, [scriptblock]$Register) {
    if ($Provider -eq 'all') {
        foreach ($name in 'codex', 'copilot', 'claude') { Invoke-ProviderUpdate $name $Lookup $Register }
    } else {
        Invoke-ProviderUpdate $Provider.ToLowerInvariant() $Lookup $Register
    }
}

if ($MyInvocation.InvocationName -eq '.') { return }
if (!$IsWindows) { throw 'Windows is required' }
Invoke-HarnessUpdates -Lookup {
    param($TaskName)
    Get-ScheduledTask -TaskPath '\' -ErrorAction Stop | Where-Object TaskName -eq $TaskName
} -Register {
    param($Definition)
    Register-ScheduledTask @Definition -ErrorAction Stop
}
