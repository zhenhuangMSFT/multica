#requires -Version 7.2
if (!$IsWindows) { throw 'Windows junctions required' }
. "$PSScriptRoot/update-harness.ps1" -Provider codex

function Assert-Equal($Actual, $Expected) {
    if ($Actual -ne $Expected) { throw "Expected $Expected, got $Actual" }
}

function Assert-Fails([scriptblock]$Action, [string]$Message) {
    try { & $Action } catch {
        if ($_.Exception.Message -notlike $Message) { throw }
        return
    }
    throw "Expected failure: $Message"
}

function npm.cmd {
    $global:LASTEXITCODE = 0
    if ($args[0] -eq 'view') {
        Assert-Equal $args[1] $expectedPackage
        return $releases
    }
    Assert-Equal $args[0] 'install'
    Assert-Equal $args[2] '--prefix'
    Assert-Equal $args[4] "$expectedPackage@$expectedVersion"
    Assert-Equal ($args -contains '--ignore-scripts') $true
    $script:installs++
    $native = Join-Path $args[3] 'node_modules/vendor/native'
    [IO.Directory]::CreateDirectory($native) | Out-Null
    Copy-Item -LiteralPath "$env:SystemRoot\System32\cmd.exe" -Destination "$native\$Provider.exe"
    [IO.File]::WriteAllText("$native\version.txt", $probeVersion)
}

$fixtureBinary = "$env:SystemRoot\System32\cmd.exe"
$fixtureHash = (Get-FileHash $fixtureBinary).Hash.ToLowerInvariant()
$fixtureBase = 'https://downloads.claude.ai/claude-code-releases'
$signatureStatus = 'Valid'
$publisher = 'CN="Anthropic, PBC", O="Anthropic, PBC"'
$checksum = $fixtureHash

function Invoke-RestMethod($Uri, $TimeoutSec) {
    Assert-Equal $Provider 'claude'
    $channel = @($releases | ConvertFrom-Json)[-1]
    if ($Uri -eq "$fixtureBase/stable") { return $channel }
    Assert-Equal $Uri "$fixtureBase/$channel/manifest.json"
    return @{ version = $channel; platforms = @{ 'win32-x64' = @{ binary = 'claude.exe'; checksum = $checksum } } }
}

function Invoke-WebRequest($Uri, $OutFile, $TimeoutSec) {
    Assert-Equal $Uri "$fixtureBase/$expectedVersion/win32-x64/claude.exe"
    $script:installs++
    Copy-Item -LiteralPath $fixtureBinary -Destination $OutFile
    [IO.File]::WriteAllText((Join-Path (Split-Path $OutFile) 'version.txt'), "$probeVersion (Claude Code)")
}

function Get-AuthenticodeSignature($LiteralPath) {
    Assert-Equal (Split-Path $LiteralPath -Leaf) 'claude.exe'
    return @{ Status = $signatureStatus; SignerCertificate = @{ Subject = $publisher } }
}

function Get-HarnessVersion([string]$Directory) {
    Read-HarnessVersion ([IO.File]::ReadAllText("$Directory\version.txt"))
}

function Test-InterruptedActivation([version]$LiveVersion) {
    function Set-LiveJunction {
        Assert-Equal (Get-HarnessVersion "$homeDir\pending-rollback") $LiveVersion
        Assert-Equal (& "$homeDir\current\$Provider.exe" /d /c echo available) 'available'
        throw 'Interrupted before publication'
    }
    $lock = [IO.File]::Open("$homeDir\update.lock", 'OpenOrCreate', 'Write', 'None')
    try {
        Assert-Fails { Update-Harness } 'Interrupted before publication'
        Assert-Equal (& "$homeDir\current\$Provider.exe" /d /c echo available) 'available'
        Assert-Equal (Get-HarnessVersion "$homeDir\current") $LiveVersion
    } finally { $lock.Dispose() }
}

Assert-Equal (Read-HarnessVersion 'codex-cli 0.178.0') ([version]'0.178.0')
Assert-Equal (Read-HarnessVersion "GitHub Copilot CLI 1.0.42`nBuild: test") ([version]'1.0.42')
Assert-Equal (Read-HarnessVersion "GitHub Copilot CLI 1.0.125.`r`nRun 'copilot update' to check for updates.") ([version]'1.0.125')
Assert-Fails { Read-HarnessVersion 'GitHub Copilot CLI 1.0.130-1.' } '*Cannot verify*'
Assert-Fails { Read-HarnessVersion '1.0.125.1' } '*Cannot verify*'
Assert-Fails { Read-HarnessVersion '1.0.42-beta' } '*Cannot verify*'
$testRoot = Join-Path ([IO.Path]::GetTempPath()) "multica harness $([guid]::NewGuid())"
try {
    & {
        $Root = Join-Path $testRoot 'all'
        $Provider = 'all'
        $RegisterDaily = $false
        function Update-Harness { Split-Path $homeDir -Leaf }
        Assert-Equal ((Invoke-HarnessUpdates) -join ',') 'codex,copilot,claude'
        $RegisterDaily = $true
        $tasks = @{}
        $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
        $lookup = {
            param($TaskName)
            if (!$tasks.Count) {
                throw [Management.Automation.ErrorRecord]::new(
                    [Exception]::new('Empty task folder'), 'CmdletizationQuery_NotFound_TaskPath,Get-ScheduledTask',
                    [Management.Automation.ErrorCategory]::ObjectNotFound, '\')
            }
            $tasks[$TaskName]
        }
        $failCopilot = $true
        $register = {
            param($Definition)
            if ($failCopilot -and $Provider -eq 'copilot') { throw 'Simulated registration failure' }
            $tasks.Add($Definition.TaskName, @{
                Principal = @{ UserId = $sid }
                Actions = @($Definition.Action)
                Schedule = '03:00'
            })
        }
        $denied = { throw [UnauthorizedAccessException]::new('Scheduler access denied') }
        Assert-Fails { Invoke-HarnessUpdates $denied $register } 'Scheduler access denied'
        Assert-Equal $tasks.Count 0
        Assert-Fails { Invoke-HarnessUpdates $lookup $register } 'Simulated registration failure'
        Assert-Equal $tasks.Count 1
        $codex = $tasks["Multica-Update-codex-$sid"]
        $codex.Schedule = '06:30'
        $failCopilot = $false
        Assert-Equal ((Invoke-HarnessUpdates $lookup $register) -join ',') 'codex,copilot,claude'
        Assert-Equal $tasks.Count 3
        Assert-Equal $tasks["Multica-Update-codex-$sid"].Schedule '06:30'
        Assert-Equal ((Invoke-HarnessUpdates $lookup $register) -join ',') 'codex,copilot,claude'
        $codex.Principal.UserId = 'S-1-5-18'
        Assert-Fails { Invoke-HarnessUpdates $lookup $register } 'Conflicting scheduled task*codex*'
        $codex.Principal.UserId = $sid
        $Root = Join-Path $testRoot 'other'
        Assert-Fails { Invoke-HarnessUpdates $lookup $register } 'Conflicting scheduled task*codex*'
        Assert-Equal $tasks.Count 3
    }
    foreach ($Provider in 'codex', 'copilot', 'claude') {
        $expectedPackage = if ($Provider -eq 'codex') { '@openai/codex' } else { '@github/copilot' }
        $homeDir = [IO.Directory]::CreateDirectory("$testRoot\$Provider").FullName
        $script:installs = 0
        $releases = '["1.9.0", "1.10.0", "2.0.0-alpha", "2.1.0-win32-x64"]'
        $expectedVersion = $probeVersion = '1.10.0'
        if ($Provider -eq 'claude') {
            $releases = '["1.10.0"]'
            Assert-Fails { Read-HarnessVersion 'codex-cli 1.10.0' } '*Cannot verify*'
        }
        Update-Harness
        $first = (Get-Item "$homeDir\current").Target
        if ($Provider -eq 'claude') { Assert-Equal $first "$homeDir\1.10.0-$fixtureHash" }
        Update-Harness
        $releases = '["1.9.0"]'
        Update-Harness
        Assert-Equal $script:installs 1
        $releases = '["1.11.0"]'
        $expectedVersion = '1.11.0'
        if ($Provider -eq 'claude') {
            $checksum = 'bad'
            Assert-Fails { Update-Harness } 'Invalid Claude release manifest'
            $checksum = '0' * 64
            Assert-Fails { Update-Harness } 'Claude SHA-256*'
            $checksum = $fixtureHash
            $signatureStatus = 'NotTrusted'
            Assert-Fails { Update-Harness } 'Invalid Claude signature*'
            $signatureStatus = 'Valid'
            $publisher = 'CN="Anthropic, PBC" impostor'
            Assert-Fails { Update-Harness } 'Invalid Claude signature*'
            $publisher = 'CN="Anthropic, PBC"'
            Assert-Equal (Test-Path "$homeDir\1.11.0-$fixtureHash") $false
        }
        Assert-Fails { Update-Harness } 'Unexpected*'
        Assert-Equal (Get-Item "$homeDir\current").Target $first
        $probeVersion = $expectedVersion
        Test-InterruptedActivation '1.10.0'
        Assert-Equal (Test-Path "$homeDir\previous") $false
        Update-Harness
        Assert-Equal (Get-HarnessVersion "$homeDir\current") ([version]'1.11.0')
        Assert-Equal (Get-Item "$homeDir\previous").Target $first
        $releases = '["1.12.0"]'
        $expectedVersion = $probeVersion = '1.12.0'
        $second = (Get-Item "$homeDir\current").Target
        Test-InterruptedActivation '1.11.0'
        Assert-Equal (Get-Item "$homeDir\current").Target $second
        Assert-Equal (Get-Item "$homeDir\previous").Target $first
        Assert-Equal (Get-HarnessVersion "$homeDir\previous") ([version]'1.10.0')
        $releases = '["2.0.0-rc1"]'
        Assert-Fails { Update-Harness } 'No stable*'
        Assert-Equal (Test-Path "$homeDir\pending-rollback") $false
        Assert-Equal (Get-Item "$homeDir\previous").Target $first
        $releases = '["1.12.0"]'
        Update-Harness
        Assert-Equal (Get-HarnessVersion "$homeDir\current") ([version]'1.12.0')
        Assert-Equal (Get-Item "$homeDir\previous").Target $second
        Assert-Equal (Test-Path "$homeDir\pending-rollback") $false
        [IO.Directory]::Move("$homeDir\previous", "$homeDir\pending-rollback")
        New-Item -ItemType Junction -Path "$homeDir\previous" -Target $first | Out-Null
        Update-Harness
        Assert-Equal (Test-Path "$homeDir\pending-rollback") $false
        Assert-Equal (Get-Item "$homeDir\previous").Target $second
        Assert-Equal (Get-HarnessVersion $first) ([version]'1.10.0')
        Assert-Equal (Get-HarnessVersion "$homeDir\previous") ([version]'1.11.0')
        [IO.Directory]::Delete("$homeDir\current")
        $releases = '["2.0.0-rc1"]'
        Assert-Fails { Update-Harness } 'No stable*'
        Assert-Equal (Get-HarnessVersion "$homeDir\current") ([version]'1.11.0')
    }
    $Provider = 'codex'
    $homeDir = "$testRoot\codex"
    $task = Get-DailyTaskParameters
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    Assert-Equal $task.TaskName "Multica-Update-codex-$sid"
    $otherTask = Get-DailyTaskParameters -UserSid 'S-1-5-21-1-2-3-1001'
    Assert-Equal $otherTask.TaskName 'Multica-Update-codex-S-1-5-21-1-2-3-1001'
    Assert-Equal $task.Action.Execute "$PSHOME\pwsh.exe"
    Assert-Equal ($task.Action.Arguments.EndsWith("-Provider codex -Root `"$testRoot`"")) $true
    Assert-Equal $task.Trigger.DaysInterval 1
    Assert-Equal $task.Settings.StartWhenAvailable $true
} finally {
    $resolved = (Resolve-Path -LiteralPath $testRoot).Path
    if ($resolved -eq $testRoot -and (Split-Path $resolved -Leaf) -match '^multica harness [0-9a-f-]{36}$') {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
Write-Output 'Harness update tests passed'
