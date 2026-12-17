# Portable Go toolchain: downloads Go into .tools\ in this repo and points the
# current PowerShell session at it. Nothing is installed system-wide, no admin
# rights are needed, and nothing is written to the user profile (GOPATH,
# GOCACHE, GOMODCACHE and GOENV all live under .tools\ as well).
#
# Usage (dot-source so the environment sticks in your shell):
#   . .\scripts\Use-PortableGo.ps1                 # latest stable Go
#   . .\scripts\Use-PortableGo.ps1 -Version 1.22.12
#   go version
#
# Delete .tools\ to remove it completely.
[CmdletBinding()]
param(
  # Go version without the "go" prefix, or "latest" for the newest stable release.
  [string]$Version = 'latest',
  # Where the toolchain and caches go. Defaults to <repo>\.tools.
  [string]$ToolsDir = (Join-Path (Split-Path $PSScriptRoot -Parent) '.tools')
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # Invoke-WebRequest is very slow with the progress bar on

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  'AMD64' { 'amd64' } 'ARM64' { 'arm64' } 'x86' { '386' }
  default { throw "Unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

$goRoot  = Join-Path $ToolsDir 'go'
$goExe   = Join-Path $goRoot 'bin\go.exe'
$current = if (Test-Path $goExe) { ((& $goExe env GOVERSION) -replace '^go', '').Trim() } else { $null }

# Reuse an existing toolchain unless a different, explicit version was asked for.
$need = -not $current -or ($Version -ne 'latest' -and $Version -ne $current)

if ($need) {
  Write-Host 'Fetching Go release index from go.dev ...'
  $index = Invoke-RestMethod 'https://go.dev/dl/?mode=json&include=all'
  $release = if ($Version -eq 'latest') {
    $index | Where-Object stable | Select-Object -First 1
  } else {
    $index | Where-Object version -eq "go$Version" | Select-Object -First 1
  }
  if (-not $release) { throw "Go version '$Version' not found on go.dev/dl" }

  $file = $release.files | Where-Object { $_.os -eq 'windows' -and $_.arch -eq $arch -and $_.kind -eq 'archive' } |
          Select-Object -First 1
  if (-not $file) { throw "No windows/$arch archive for $($release.version)" }

  New-Item -ItemType Directory -Force -Path $ToolsDir | Out-Null
  $zip = Join-Path $ToolsDir $file.filename
  Write-Host "Downloading $($file.filename) ($([math]::Round($file.size/1MB)) MB) ..."
  Invoke-WebRequest "https://go.dev/dl/$($file.filename)" -OutFile $zip

  $hash = (Get-FileHash $zip -Algorithm SHA256).Hash.ToLower()
  if ($hash -ne $file.sha256) {
    Remove-Item $zip -Force
    throw "SHA256 mismatch for $($file.filename): expected $($file.sha256), got $hash"
  }

  if (Test-Path $goRoot) { Remove-Item $goRoot -Recurse -Force }
  Write-Host 'Extracting ...'
  Expand-Archive $zip -DestinationPath $ToolsDir -Force   # the zip contains a top-level go\ folder
  Remove-Item $zip -Force
}

# Point this session at the portable toolchain.
$env:GOROOT      = $goRoot
$env:GOPATH      = Join-Path $ToolsDir 'gopath'
$env:GOMODCACHE  = Join-Path $ToolsDir 'gopath\pkg\mod'
$env:GOCACHE     = Join-Path $ToolsDir 'gocache'
$env:GOENV       = Join-Path $ToolsDir 'go.env'
$env:GOTOOLCHAIN = 'local'   # never auto-download another toolchain into the user profile
$goBin = Join-Path $goRoot 'bin'
if (($env:PATH -split ';') -notcontains $goBin) { $env:PATH = "$goBin;$env:PATH" }

Write-Host "Using portable $(& $goExe version) from $goRoot" -ForegroundColor Green
