# Portable Go toolchain. The Go toolchain is installed once in the user's ~\.go
# folder, and every go* repo links its .tools\go to it, so the same Go works in
# every repo and from any drive. The build caches (GOCACHE, GOPATH, GOMODCACHE
# and GOENV) stay in each repo's own .tools\, so repos never share cache state.
# Nothing is installed system-wide, no admin rights are needed, and nothing is
# written to the Windows profile beyond ~\.go.
#
# Usage (dot-source so the environment sticks in your shell):
#   . .\scripts\Use-PortableGo.ps1                  # latest stable Go, shared in ~\.go
#   . .\scripts\Use-PortableGo.ps1 -Version 1.22.12 # installed in this repo only
#   go version
#
# Delete .tools\ to remove a repo's caches. Delete ~\.go\ to remove the shared Go.
[CmdletBinding()]
param(
  # Go version without the "go" prefix, or "latest" for the newest stable release.
  [string]$Version = 'latest',
  # Where this repo's caches and Go link go. Defaults to <repo>\.tools.
  [string]$ToolsDir = (Join-Path (Split-Path $PSScriptRoot -Parent) '.tools')
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # Invoke-WebRequest is very slow with the progress bar on

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  'AMD64' { 'amd64' } 'ARM64' { 'arm64' } 'x86' { '386' }
  default { throw "Unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

# Removes a junction or symlink only, or a real folder with its contents. A
# junction is never followed, so its target (the shared Go) is left alone.
function Remove-Link([string]$Path) {
  if (-not (Test-Path -LiteralPath $Path)) { return }
  $item = Get-Item -LiteralPath $Path -Force
  if ($item.LinkType) { [IO.Directory]::Delete($Path) } else { Remove-Item -LiteralPath $Path -Recurse -Force }
}

function Get-GoVersion([string]$Root) {
  $exe = Join-Path $Root 'bin\go.exe'
  if (-not (Test-Path -LiteralPath $exe)) { return $null }
  return ((& $exe env GOVERSION) -replace '^go', '').Trim()
}

# 'latest' uses the shared toolchain in ~\.go. A specific version is installed in
# this repo's .tools only, so it never replaces the shared toolchain.
$shared  = $Version -eq 'latest'
$goHome  = if ($shared) { Join-Path $HOME '.go' } else { $ToolsDir }
$goRoot  = Join-Path $goHome 'go'
$current = Get-GoVersion $goRoot
$need    = -not $current -or (-not $shared -and $Version -ne $current)

if ($need) {
  Write-Host 'Fetching Go release index from go.dev ...'
  $index = Invoke-RestMethod 'https://go.dev/dl/?mode=json&include=all'
  $relInfo = if ($Version -eq 'latest') {
    $index | Where-Object stable | Select-Object -First 1
  } else {
    $index | Where-Object version -eq "go$Version" | Select-Object -First 1
  }
  if (-not $relInfo) { throw "Go version '$Version' not found on go.dev/dl" }

  $file = $relInfo.files | Where-Object { $_.os -eq 'windows' -and $_.arch -eq $arch -and $_.kind -eq 'archive' } |
          Select-Object -First 1
  if (-not $file) { throw "No windows/$arch archive for $($relInfo.version)" }

  New-Item -ItemType Directory -Force -Path $goHome | Out-Null
  $zip = Join-Path $goHome $file.filename
  Write-Host "Downloading $($file.filename) ($([math]::Round($file.size/1MB)) MB) ..."
  Invoke-WebRequest "https://go.dev/dl/$($file.filename)" -OutFile $zip

  $hash = (Get-FileHash $zip -Algorithm SHA256).Hash.ToLower()
  if ($hash -ne $file.sha256) {
    Remove-Item $zip -Force
    throw "SHA256 mismatch for $($file.filename): expected $($file.sha256), got $hash"
  }

  Remove-Link $goRoot
  Write-Host 'Extracting ...'
  Expand-Archive $zip -DestinationPath $goHome -Force   # the zip contains a top-level go\ folder
  Remove-Item $zip -Force
}

# With the shared toolchain, this repo's .tools\go is a junction to ~\.go\go, so
# it resolves from any drive. A Go installed here with -Version is replaced by
# the junction on the next run without -Version.
if ($shared) {
  New-Item -ItemType Directory -Force -Path $ToolsDir | Out-Null
  $link = Join-Path $ToolsDir 'go'
  $item = if (Test-Path -LiteralPath $link) { Get-Item -LiteralPath $link -Force } else { $null }
  if (-not $item -or -not $item.LinkType -or "$($item.Target)" -ne $goRoot) {
    Remove-Link $link
    New-Item -ItemType Junction -Path $link -Target $goRoot | Out-Null
  }
  $goRoot = $link
}
$goExe = Join-Path $goRoot 'bin\go.exe'

# Point this session at the portable toolchain and this repo's caches.
$env:GOROOT      = $goRoot
$env:GOPATH      = Join-Path $ToolsDir 'gopath'
$env:GOMODCACHE  = Join-Path $ToolsDir 'gopath\pkg\mod'
$env:GOCACHE     = Join-Path $ToolsDir 'gocache'
$env:GOENV       = Join-Path $ToolsDir 'go.env'
$env:GOTOOLCHAIN = 'local'   # never auto-download another toolchain into the user profile
$goBin = Join-Path $goRoot 'bin'
if (($env:PATH -split ';') -notcontains $goBin) { $env:PATH = "$goBin;$env:PATH" }

$shown = if ($goRoot.StartsWith($HOME, [StringComparison]::OrdinalIgnoreCase)) { '~' + $goRoot.Substring($HOME.Length) }
         else { $goRoot -replace '^.*(?=\\\.tools\\)', '.' }
Write-Host "Using portable $(& $goExe version) from $shown" -ForegroundColor Green
