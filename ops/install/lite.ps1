#Requires -Version 5.1
# This source template is pinned when the release archive is packaged.
# Use the generated installer. No application data is created until -Start.
[CmdletBinding()]
param(
    [string] $Archive,
    [switch] $Start
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$Expected = '@ZIP_SHA256@'
$Url = 'https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/@RELEASE_TAG@/blue-soc-lite-windows-amd64.zip'
if ($Expected -cnotmatch '^[0-9a-f]{64}$') { throw 'Use install-windows.ps1 from a verified release.' }

if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -or ![Environment]::Is64BitProcess) { throw 'Open 64-bit PowerShell on Windows x64.' }
$Base = $env:LOCALAPPDATA
if ($Base -notmatch '^[A-Za-z]:\\' -or [IO.DriveInfo]::new([IO.Path]::GetPathRoot($Base)).DriveType -ne 'Fixed') { throw 'Use local app storage on a fixed drive.' }
$Dir = [IO.DirectoryInfo]::new($Base)
while ($Dir) {
    if (!$Dir.Exists -or ($Dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Use a local folder without links.' }
    $Dir = $Dir.Parent
}
$Dest = Join-Path $Base 'BlueSOC-Lite'
if (Test-Path -LiteralPath $Dest) { throw 'BlueSOC-Lite already exists. Kept the app and data unchanged.' }

# Stage alongside the destination. Moving the verified tree cannot replace
# an existing directory, including one created during the download.
$Stage = New-Item -ItemType Directory -Path (Join-Path $Base ([guid]::NewGuid().ToString('N')))
try {
    $Zip = Join-Path $Stage.FullName 'lite.zip'
    if ($Archive) {
        [IO.File]::Copy((Get-Item -LiteralPath $Archive).FullName, $Zip)
    } else {
        Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $Zip -TimeoutSec 180
    }
    if ((Get-FileHash -LiteralPath $Zip -Algorithm SHA256).Hash -ne $Expected) { throw 'Archive SHA-256 mismatch. Nothing was installed.' }
    $Tree = Join-Path $Stage.FullName 'install'
    Expand-Archive -LiteralPath $Zip -DestinationPath $Tree
    [IO.Directory]::Move($Tree, $Dest)
} finally {
    [IO.Directory]::Delete($Stage.FullName, $true)
}

Write-Host 'Installed Blue SOC Lite in LocalAppData\BlueSOC-Lite. Ctrl+C stops Lite.'
if ($Start) {
    Start-Process -FilePath "$Dest\app\bluesoc.exe" -WorkingDirectory $Dest -ArgumentList 'start -home data -port 0'
}
