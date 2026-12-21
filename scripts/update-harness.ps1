#requires -Version 7.2
param(
    [Parameter(Mandatory)][ValidateSet('codex', 'copilot')][string]$Provider,
    [string]$Root = "$env:LOCALAPPDATA\Multica\harnesses",
    [switch]$RegisterDaily
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Get-StableRelease([string]$Package) {
    $versions = & npm.cmd view $Package versions --json --fetch-retries=1 --fetch-timeout=30000
    if ($LASTEXITCODE) { throw "Cannot query $Package" }
    $latest = ($versions | ConvertFrom-Json) | Where-Object { $_ -cmatch '^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$' } |
        ForEach-Object { [version]$_ } | Sort-Object -Descending | Select-Object -First 1
    if (!$latest) { throw "No stable version of $Package" }
    return $latest
}

function Install-Release([string]$Package, [version]$Version, [string]$Prefix) {
    & npm.cmd install --global --prefix $Prefix "$Package@$Version" --ignore-scripts --include=optional --no-audit --no-fund --fetch-retries=1 --fetch-timeout=60000 | Out-Host
    if ($LASTEXITCODE) { throw "Cannot install $Package@$Version" }
    $executables = @(Get-ChildItem -LiteralPath "$Prefix\node_modules" -Recurse -File -Filter "$Provider.exe")
    if ($executables.Count -ne 1) { throw "Expected one native $Provider executable" }
    return $executables[0].DirectoryName
}

function Read-HarnessVersion([string]$Text) {
    if ($Text -notmatch '^(?:codex-cli |GitHub Copilot (?:CLI )?(?:version )?|copilot )?v?(\d+\.\d+\.\d+)(?=\s|$)') {
        throw "Cannot verify $Provider version"
    }
    return [version]$Matches[1]
}

function Get-HarnessVersion([string]$Directory) {
    $start = [Diagnostics.ProcessStartInfo]::new((Join-Path $Directory "$Provider.exe"), '--version')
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

function Update-Harness {
    $package = if ($Provider -eq 'codex') { '@openai/codex' } else { '@github/copilot' }
    $current = Join-Path $homeDir 'current'
    $previous = Join-Path $homeDir 'previous'
    foreach ($link in $current, $previous) {
        if ((Test-Path -LiteralPath $link) -and (Get-Item -LiteralPath $link).LinkType -ne 'Junction') {
            throw "Not a managed junction: $link"
        }
    }
    if (!(Test-Path -LiteralPath $current) -and (Test-Path -LiteralPath $previous)) {
        [IO.Directory]::Move($previous, $current)
    }
    $latest = Get-StableRelease $package
    if ((Test-Path -LiteralPath $current) -and (Get-HarnessVersion $current) -ge $latest) { return }

    $prefix = Join-Path $homeDir "$latest-$([guid]::NewGuid().ToString('N'))"
    try {
        $candidate = Install-Release $package $latest $prefix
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
    $next = "$prefix.next"
    New-Item -ItemType Junction -Path $next -Target $candidate | Out-Null
    if (Test-Path -LiteralPath $previous) { [IO.Directory]::Delete($previous) }
    if (Test-Path -LiteralPath $current) { [IO.Directory]::Move($current, $previous) }
    try { [IO.Directory]::Move($next, $current) }
    catch {
        if (Test-Path -LiteralPath $previous) { [IO.Directory]::Move($previous, $current) }
        throw
    }
    Write-Output "Activated $Provider $latest at $current\$Provider.exe"
}

function Get-DailyTaskParameters {
    $arguments = '-NoProfile -NonInteractive -File "{0}" -Provider {1} -Root "{2}"' -f $PSCommandPath, $Provider, (Split-Path $homeDir)
    $action = New-ScheduledTaskAction -Execute "$PSHOME\pwsh.exe" -Argument $arguments
    $trigger = New-ScheduledTaskTrigger -Daily -At '03:00'
    $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -ExecutionTimeLimit (New-TimeSpan -Minutes 15) -MultipleInstances IgnoreNew
    return @{
        TaskName = "Multica-Update-$Provider"
        Action = $action
        Trigger = $trigger
        Settings = $settings
        Description = "Update managed Multica $Provider releases"
    }
}

if ($MyInvocation.InvocationName -eq '.') { return }
if (!$IsWindows) { throw 'Windows is required' }
$Provider = $Provider.ToLowerInvariant()
$homeDir = [IO.Directory]::CreateDirectory((Join-Path $Root $Provider)).FullName
$lock = [IO.File]::Open("$homeDir\update.lock", 'OpenOrCreate', 'Write', 'None')
try {
    Push-Location -LiteralPath $homeDir
    try { Update-Harness } finally { Pop-Location }
    if ($RegisterDaily) {
        $parameters = Get-DailyTaskParameters
        Register-ScheduledTask @parameters
    }
} finally { $lock.Dispose() }
