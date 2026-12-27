#Requires -Version 5.1
# Native Windows x64 acceptance test. Use a trusted digest from the build job.
# Only -Online fetches the release ZIP. All application calls use loopback.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string] $PackageDir,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}$')][string] $ManifestSha256,
    [ValidatePattern('^[a-f0-9]{40}$')][string] $ExpectedRevision,
    [switch] $Online,
    [switch] $LocalKit
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
Set-StrictMode -Version 2
if ($env:OS -ne 'Windows_NT') { throw 'Use a clean Windows x64 host.' }
if ($LocalKit -and $Online) { throw 'A local kit must not request a download.' }
Add-Type -AssemblyName System.Net.Http

function Assert-True([bool]$Condition, [string]$Reason) {
    if (!$Condition) { throw $Reason }
}
function Get-Digest([string]$File) {
    (Get-FileHash -LiteralPath $File -Algorithm SHA256).Hash
}
function Test-Manifest([string]$Directory, [string[]]$Names) {
    $Seen = @{}
    foreach ($Line in [IO.File]::ReadAllLines("$Directory\SHA256SUMS")) {
        if ($Line -cnotmatch '^([0-9a-f]{64})  (.+)$') { throw 'Invalid checksum entry.' }
        $Hash = $Matches[1]
        $Name = $Matches[2]
        Assert-True (($Names -ccontains $Name) -and !$Seen.ContainsKey($Name)) 'Unexpected checksum entry.'
        Assert-True ((Get-Digest "$Directory\$Name") -eq $Hash) 'File digest mismatch.'
        $Seen[$Name] = $true
    }
    Assert-True ($Seen.Count -eq $Names.Count) 'Missing checksums.'
}
function Test-Installation {
    Test-Manifest "$Root\app" @(
        'bluesoc.exe', 'RUN.md', 'SOURCE_REVISION', 'LICENSE', 'NOTICE', 'third_party/yaml.NOTICE',
        'third_party/go.LICENSE', 'third_party/go-sqlite3.LICENSE', 'third_party/lib-pq.LICENSE',
        'third_party/react.LICENSE', 'third_party/react-dom.LICENSE', 'third_party/scheduler.LICENSE',
        'third_party/lucide-react.LICENSE', 'third_party/yaml.LICENSE'
    )
    $Revision = [IO.File]::ReadAllText("$Root\app\SOURCE_REVISION").Trim()
    Assert-True ($Revision -cmatch '^[0-9a-f]{40}$' -and (!$ExpectedRevision -or $Revision -ceq $ExpectedRevision)) 'Wrong revision.'
    Assert-True (!(Test-Path -LiteralPath "$Root\data")) 'Installer created application data.'
}
function Test-Private([string]$File, [bool]$Protected) {
    $Acl = Get-Acl -LiteralPath $File
    $Sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    $Type = [Security.Principal.SecurityIdentifier]
    Assert-True ($Acl.GetOwner($Type).Value -eq $Sid) 'Wrong data owner.'
    Assert-True (!$Protected -or $Acl.AreAccessRulesProtected) 'Unprotected private directory.'
    $Rules = $Acl.GetAccessRules($true, $true, $Type)
    Assert-True ($Rules.Count -gt 0) 'Missing private ACL.'
    foreach ($Rule in $Rules) {
        Assert-True ($Rule.IdentityReference.Value -eq $Sid -and $Rule.AccessControlType -eq 'Allow') 'Unexpected data access.'
    }
}
function Test-Refusal([scriptblock]$Action, [string]$Reason) {
    try { & $Action } catch {
        if ($_.Exception.Message.Contains($Reason)) { return }
        throw
    }
    throw 'Expected a safe refusal.'
}

# Run the command's real console launch. Capture only this child and its
# output so we can verify the live URL and exercise an interrupted restart.
function Start-Process([string]$FilePath, [string]$WorkingDirectory, [string]$ArgumentList) {
    Assert-True (!$Capture.Launch -and $FilePath -eq $Program -and $WorkingDirectory -eq $Root) 'Unexpected launch path.'
    Assert-True ($ArgumentList -ceq 'start -home data -port 0') 'Unexpected launch options.'
    Test-Installation
    $Capture.Launch = $ArgumentList
    $Options = @{
        FilePath=$FilePath; WorkingDirectory=$WorkingDirectory; ArgumentList=$ArgumentList
        RedirectStandardOutput="$Sandbox\launch.out"; RedirectStandardError="$Sandbox\launch.err"
        PassThru=$true
    }
    $Direct = Microsoft.PowerShell.Management\Start-Process @Options
    try {
        $Timer = [Diagnostics.Stopwatch]::StartNew()
        $Origin = $null
        while (!$Direct.HasExited -and $Timer.ElapsedMilliseconds -lt 20000) {
            $Line = Get-Content -LiteralPath $Options.RedirectStandardOutput -Raw -ErrorAction SilentlyContinue
            if ($Line -match '(?m)^Blue SOC Lite .+ (http://127\.0\.0\.1:[0-9]+)/#start\r?$') {
                $Origin = $Matches[1]
                break
            }
            Start-Sleep -Milliseconds 100
        }
        Assert-True ($null -ne $Origin) 'No live URL from Start-Process.'
        $Health = Invoke-Local GET /health
        Assert-True ($Health.status -eq 'ready' -and $Health.profile -eq 'lite') 'Unexpected initial profile.'
        Test-Private "$Root\data" $true
    } finally { Close-LiteProcess $Direct }
}
if (!$Online) {
    function Invoke-WebRequest([switch]$UseBasicParsing, [string]$Uri, [string]$OutFile, [int]$TimeoutSec) {
        if ($LocalKit) { throw 'Unexpected download attempt during a local installation.' }
        Assert-True ($UseBasicParsing -and $TimeoutSec -eq 180) 'Unexpected download parameters.'
        Assert-True ($Uri -cmatch '^https://github\.com/Imranqsl212/BlueTeam-SOC/releases/download/v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?/blue-soc-lite-windows-amd64\.zip$') 'Unexpected release URL.'
        $Capture.Downloads++
        [IO.File]::Copy($ArchiveFile, $OutFile)
    }
}

function New-LiteProcess([string]$Arguments) {
    $Child = [Diagnostics.Process]::new()
    $Child.StartInfo.FileName = $Program
    $Child.StartInfo.WorkingDirectory = $Root
    $Child.StartInfo.Arguments = $Arguments
    $Child.StartInfo.UseShellExecute = $false
    $Child.StartInfo.CreateNoWindow = $true
    $Child.StartInfo.RedirectStandardOutput = $true
    $Child.StartInfo.RedirectStandardError = $true
    Assert-True $Child.Start() 'Lite process did not start.'
    return $Child
}
function Close-LiteProcess($Child) {
    try {
        if (!$Child.HasExited) { $Child.Kill(); $Child.WaitForExit() }
    } finally { $Child.Dispose() }
}
function Invoke-Cli([string]$Arguments, [int]$Code, [string]$Message = '') {
    $Child = New-LiteProcess $Arguments
    try {
        $ErrText = $Child.StandardError.ReadToEndAsync()
        $Output = $Child.StandardOutput.ReadToEndAsync()
        Assert-True ($Child.WaitForExit(25000)) "CLI timeout for $Arguments"
        Assert-True ($Child.ExitCode -eq $Code -and $ErrText.Result.Contains($Message)) "CLI result mismatch for $Arguments"
    } finally { Close-LiteProcess $Child }
}
function Invoke-Local([string]$Method, [string]$Path, [hashtable]$Body, [string]$Workspace = 'demo-third-export') {
    $Request = [Net.Http.HttpRequestMessage]::new([Net.Http.HttpMethod]::new($Method), "$Origin$Path")
    try {
        $Request.Headers.Add('Origin', $Origin)
        $Request.Headers.Add('X-Workspace', $Workspace)
        if ($null -ne $Body) {
            $Json = ConvertTo-Json -InputObject $Body -Depth 10 -Compress
            $Request.Content = [Net.Http.StringContent]::new($Json, [Text.Encoding]::UTF8)
            $Request.Content.Headers.ContentType = [Net.Http.Headers.MediaTypeHeaderValue]::new('application/json')
        }
        $Response = $Client.SendAsync($Request).GetAwaiter().GetResult()
        try {
            Assert-True ($Response.StatusCode -eq 200) "HTTP request failed for $Method $Path"
            $Text = $Response.Content.ReadAsStringAsync().GetAwaiter().GetResult()
            if ($Path -eq '/' -or $Path -eq '/app.js' -or $Path -eq '/app.css') { return $Text }
            return ConvertFrom-Json -InputObject $Text
        } finally { $Response.Dispose() }
    } finally { $Request.Dispose() }
}
function Invoke-Session([string]$Arguments, [scriptblock]$Verify) {
    $Server = New-LiteProcess "$Arguments -control ctl.sock"
    try {
        $Ready = $Server.StandardOutput.ReadLineAsync()
        Assert-True ($Ready.Wait(20000)) 'Lite startup timed out.'
        if (!$Ready.Result -or $Ready.Result -notmatch '^Blue SOC Lite .+ (http://127\.0\.0\.1:[0-9]+)/#start$') {
            # Never include paths, identifiers or arbitrary child output in CI.
            $Reason = 'output did not match'
            if ($Server.WaitForExit(3000)) {
                $Failure = $Server.StandardError.ReadToEnd()
                $Reason = 'unclassified exit'
                foreach ($Category in 'listen unix', 'cannot lock private home', 'expected a private evidence.db-wal', 'expected a private evidence.db-shm', 'expected a private evidence.db-journal', 'expected a private evidence.db', 'expected a private', 'expected private state', 'restore into a new private home', 'database is locked', 'cannot start the management UI', 'disk I/O error', 'access is denied') {
                    if ($Failure.IndexOf($Category, [StringComparison]::OrdinalIgnoreCase) -ge 0) {
                        $Reason = $Category
                        break
                    }
                }
                $Reason += " (exit $($Server.ExitCode))"
            }
            throw "No loopback Lite URL for $Arguments. Stage $Reason"
        }
        $Origin = $Matches[1]
        $Health = Invoke-Local GET /health
        Assert-True ($Health.status -eq 'ready' -and $Health.profile -eq 'lite') 'Expected a healthy Lite server.'
        $State = Invoke-Local GET /api/v1/state
        Assert-True ($State.count -eq 8 -and $State.cases[0].alerts.Count -eq 3) 'Expected the synthetic demo.'
        Assert-True ($State.profile -eq 'lite' -and !$State.local_model -and !$State.fleet_workspace) 'Unexpected integration.'
        & $Verify
        Invoke-Cli 'stop -control ctl.sock' 0
        Assert-True ($Server.WaitForExit(10000) -and $Server.ExitCode -eq 0) 'Unclean Lite exit.'
    } finally { Close-LiteProcess $Server }
}
function Test-LocalServices([switch]$First) {
    $Services = '/api/v1/services'
    $Space = 'svc-check'
    $Shop = "$Services/shop"
    if ($First) {
        $Created = Invoke-Local POST "$Services/workspaces" @{id='check'}
        Assert-True ($Created.workspace -ceq $Space) 'Unexpected service workspace.'
        $null = Invoke-Local POST $Services @{
            id='shop'; name='Shop'; environment='test'; owner='retail'; routes=@('/api/orders')
        } $Space
        $Observed = [DateTime]::UtcNow.ToString('o')
        foreach ($Format in 'nginx', 'app') {
            $InputId = 'copy-' + $Format
            $null = Invoke-Local POST "$Shop/sources" @{
                id=$InputId; format=$Format; mode='import'; resource=$InputId; trusted_request_id=$true
            } $Space
            $Record = @{
                id='op-' + $Format; ts=$Observed; method='GET'; route='/api/orders'
                request_id='1234567890abcdef1234567890abcdef'; status=200
            }
            if ($Format -eq 'nginx') { $Record.request_time = 0.125 }
            else { $Record.latency_ms = 120 }
            $Batch = @{data=(ConvertTo-Json -InputObject $Record -Compress)}
            $Result = Invoke-Local POST "$Shop/sources/$InputId/import" $Batch $Space
            Assert-True ($Result.accepted -eq 1) 'Expected an accepted private service event.'
            $Repeat = Invoke-Local POST "$Shop/sources/$InputId/import" $Batch $Space
            Assert-True ($Repeat.accepted -eq 0 -and $Repeat.duplicates -eq 1) 'Unexpected repeated import.'
        }
    }
    $Current = Invoke-Local GET $Shop $null $Space
    Assert-True ($Current.traffic.requests -eq 1 -and $Current.traffic.paired -eq 1) 'Expected one observed order.'
    $Records = Invoke-Local GET "$Shop/events" $null $Space
    Assert-True ($Records.events.Count -eq 2) 'Expected two observations.'
    $Control = Invoke-Local GET "$Shop/protection" $null $Space
    Assert-True (!$Control.available) 'Unexpected gateway in the private install.'
    Write-Host 'Verified a local service import with two records and one counted order.'
}
function Test-Saved {
    if ($LocalKit) { Test-LocalServices }
    Assert-True ($State.cases[0].notes[0] -eq $Note) 'Saved note missing.'
    Assert-True ($State.tests.Count -eq 1 -and $State.tests[0].id -eq $TestId) 'Saved test missing.'
    $Result = Invoke-Local POST "/api/v1/tests/$TestId/run" @{}
    Assert-True ($Result.pass -and ($Result.matches -join ',') -eq 'e06') 'Stored rule did not pass.'
}

$PackageDir = (Get-Item -LiteralPath $PackageDir).FullName
Assert-True ((Get-Digest "$PackageDir\SHA256SUMS") -eq $ManifestSha256) 'Untrusted release manifest.'
Test-Manifest $PackageDir @('blue-soc-lite-windows-amd64.zip', 'install-windows.ps1', 'one-command.txt')
$ArchiveFile = "$PackageDir\blue-soc-lite-windows-amd64.zip"
$Installer = "$PackageDir\install-windows.ps1"
$OriginalBase = $env:LOCALAPPDATA
$OriginalPath = $env:PATH
$Handler = [Net.Http.HttpClientHandler]::new()
$Handler.UseProxy = $false
$Handler.AllowAutoRedirect = $false
$Client = [Net.Http.HttpClient]::new($Handler)
$Client.Timeout = [TimeSpan]::FromSeconds(10)
$Capture = @{Launch=$null; Downloads=0}
$Note = 'Synthetic Windows installation check'
$Sandbox = (New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ("Lite test #" + [guid]::NewGuid().ToString('N')))).FullName
try {
    $env:PATH = "$env:SystemRoot\System32;$env:SystemRoot;$PSHOME"
    $env:LOCALAPPDATA = (New-Item -ItemType Directory -Path "$Sandbox\Local").FullName
    $Root = "$env:LOCALAPPDATA\BlueSOC-Lite"
    $Program = "$Root\app\bluesoc.exe"
    $Command = "$Sandbox\one-command.ps1"
    [IO.File]::Copy("$PackageDir\one-command.txt", $Command)
    if ($LocalKit) {
        foreach ($Script in @($Command, $Installer)) {
            Assert-True ((Get-Content -Raw -LiteralPath $Script) -notmatch 'https?:|WebRequest|\$Url') 'Unexpected URL in local setup.'
        }
        Test-Refusal { & $Installer } 'Specify -Archive'
        Test-Refusal { & $Installer -Archive 'Z:relative.zip' } 'Use a drive path'
        Assert-True (!$Capture.Launch -and [IO.Directory]::GetFileSystemEntries($env:LOCALAPPDATA).Length -eq 0) 'Missing ZIP left state.'
    }
    [IO.File]::WriteAllText("$Sandbox\bad.zip", 'synthetic')
    Test-Refusal { & $Installer -Archive "$Sandbox\bad.zip" -Start } 'SHA-256 mismatch'
    Assert-True (!$Capture.Launch -and [IO.Directory]::GetFileSystemEntries($env:LOCALAPPDATA).Length -eq 0) 'Bad archive left state.'
    & $Installer -Archive $ArchiveFile
    Test-Installation
    Assert-True (!$Capture.Launch -and !$Capture.Downloads) 'Unexpected launch or download.'
    Test-Refusal { & $Command } 'already exists'
    [IO.Directory]::Move($Root, "$Sandbox\offline")
    $InstallClock = [Diagnostics.Stopwatch]::StartNew()
    if ($LocalKit) {
        Push-Location -LiteralPath $PackageDir
        try { & $Command } finally { Pop-Location }
        Assert-True ($Capture.Launch -and $Capture.Downloads -eq 0) 'Expected a local install and launch.'
    } else {
        & $Command
        Assert-True ($Capture.Launch -and ($Online -or $Capture.Downloads -eq 1)) 'Expected one install and launch.'
    }
    Write-Host "Verified installer, refusal and one-command launch. Online = $Online. Local kit = $LocalKit."

    Test-Private "$Root\data\evidence.db" $true
    Invoke-Session $Capture.Launch {
        Invoke-Cli 'start -home data' 2 'cannot lock private home'
        Test-Private "$Root\data" $true
        Assert-True ((Invoke-Local GET /).Contains('/app.js')) 'Missing UI.'
        Assert-True ((Invoke-Local GET /app.js).Length -gt 0 -and (Invoke-Local GET /app.css).Length -gt 0) 'Missing assets.'
        $Case = $State.cases[0]
        $Preview = Invoke-Local POST /api/v1/preview @{case_id=$Case.id; rule=$State.rule_b}
        Assert-True (($Preview.removed -join ',') -eq 'e03,e04' -and ($Preview.retained -join ',') -eq 'e06') 'Preview mismatch.'
        $Saved = Invoke-Local POST /api/v1/tests @{
            case_id=$Case.id; rule=$State.rule_b; snapshot=$Preview.candidate.snapshot
            positive=@('e06'); negative=@('e03','e04')
        }
        $script:TestId = $Saved.id
        $Run = "/api/v1/tests/$TestId/run"
        $Pass = Invoke-Local POST $Run @{}
        Assert-True ($Pass.pass -and ($Pass.matches -join ',') -eq 'e06') 'Saved test failed.'
        Write-Host "One-command install to first passing rule, including interrupted restart = $($InstallClock.ElapsedMilliseconds) ms"
        $Fail = Invoke-Local POST $Run @{rule=$State.rule_b.Replace('SheetViewer.exe','DifferentParent.exe')}
        Assert-True (!$Fail.pass -and ($Fail.missed -join ',') -eq 'e06') 'Regression did not detect changed rule.'
        $Replay = Invoke-Local POST $Run @{}
        Assert-True ($Replay.pass -and ($Replay.matches -join ',') -eq 'e06') 'Stored rule changed after draft.'
        $null = Invoke-Local PATCH "/api/v1/cases/$($Case.id)" @{version=$Case.version; note=$Note}
        if ($LocalKit) { Test-LocalServices -First }
    }
    Test-Private "$Root\data\evidence.db" $true
    Invoke-Session $Capture.Launch { Test-Saved }
    $Listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try {
        $Listener.ExclusiveAddressUse = $true
        $Listener.Start()
        Invoke-Cli "start -home busy -port $($Listener.LocalEndpoint.Port)" 2 'Try -port 0'
    } finally { $Listener.Stop() }
    [void][IO.Directory]::CreateDirectory("$Root\inherited")
    Invoke-Cli 'start -home inherited' 2 'expected private state'
    Write-Host 'Verified Lite permissions, ports, home lock, UI, sample, regression and restart.'

    Invoke-Cli 'backup -db data/evidence.db -file data/backup.db' 0
    Test-Private "$Root\data\backup.db" $true
    $Backup = Get-Digest "$Root\data\backup.db"
    Invoke-Cli 'backup -db data/evidence.db -file data/backup.db' 2 'already exists'
    $Original = Get-Digest "$Root\data\evidence.db"
    Test-Refusal { & $Installer -Archive $ArchiveFile -Start } 'already exists'
    Assert-True ((Get-Digest "$Root\data\evidence.db") -eq $Original) 'Reinstall modified existing data.'
    [IO.Directory]::Move($Root, "$env:LOCALAPPDATA\prior")
    & $Installer -Archive $ArchiveFile
    Test-Installation
    Invoke-Session "$($Capture.Launch) -restore ../prior/data/backup.db" { Test-Saved }
    Assert-True ((Get-Digest "$env:LOCALAPPDATA\prior\data\backup.db") -eq $Backup) 'Backup changed during recovery.'
    Assert-True ((Get-Digest "$env:LOCALAPPDATA\prior\data\evidence.db") -eq $Original) 'Original evidence changed.'
    $Restored = Get-Digest "$Root\data\evidence.db"
    [IO.Directory]::Delete("$Root\app", $true)
    Assert-True ((Get-Digest "$Root\data\evidence.db") -eq $Restored) 'App removal affected data.'
    Write-Host 'Verified backup, restore into a new install, preserved originals and app-only removal.'
} finally {
    $env:PATH = $OriginalPath
    $env:LOCALAPPDATA = $OriginalBase
    $Client.Dispose()
    [IO.Directory]::Delete($Sandbox, $true)
}
