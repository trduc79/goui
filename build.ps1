# Build a small, static goui.exe (no runtime needed).
# By default a portable Go is downloaded into .tools\ (once, checksum-verified)
# and used for the build; nothing is installed system-wide. Pass -SystemGo to
# build with a Go already on PATH instead (Go 1.22+). -SkipVet and -SkipTests
# shorten the checks for a quick local build.
param(
  [string]$Out = "bin\goui.exe",
  [switch]$SystemGo,
  [switch]$SkipVet,
  [switch]$SkipTests,
  [string]$GoVersion = 'latest'
)
$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
  # Load .env (if any) the same way the binary does at runtime, so tests and
  # builds see GOUI_*/EDGEAI_* settings such as GOUI_PS_EXE.
  . (Join-Path $PSScriptRoot 'scripts\Import-DotEnv.ps1')
  Import-DotEnv (Join-Path $PSScriptRoot '.env')
  if ($SystemGo) {
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) { throw "-SystemGo given but 'go' is not on PATH" }
  } else {
    . (Join-Path $PSScriptRoot 'scripts\Use-PortableGo.ps1') -Version $GoVersion
  }
  New-Item -ItemType Directory -Force -Path (Split-Path $Out) | Out-Null
  $env:CGO_ENABLED = '0'
  # The raw COM/UIA wrapper intentionally uses uintptr-to-pointer conversions
  # for Windows vtables and SafeArray/BSTR payloads. Disable only vet's
  # unsafeptr analyzer; all other vet checks still run.
  if (-not $SkipVet) {
    go vet -unsafeptr=false ./...
    if ($LASTEXITCODE) { throw "go vet failed" }
  }
  if (-not $SkipTests) {
    go test ./...
    if ($LASTEXITCODE) { throw "go test failed" }
  }
  # A running goui (MCP server holding pins/queue) locks the exe and Windows
  # refuses to overwrite it, but it does allow a rename. Move the old one aside,
  # build in its place; running processes keep the old file until they restart.
  $old = "$Out.old"
  $moved = $false
  if (Test-Path $Out) {
    Remove-Item $old -Force -ErrorAction SilentlyContinue   # leftover from a previous build; may still be running
    if (Test-Path $old) { $old = "$Out.$([DateTime]::Now.ToString('HHmmss')).old" }
    Move-Item $Out $old -Force
    $moved = $true
  }
  # Stamp the git commit into the exe (shown by `goui --version`).
  $commit = 'unknown'
  if (Get-Command git -ErrorAction SilentlyContinue) {
    $rev = (git rev-parse --short=8 HEAD 2>$null)
    if ($LASTEXITCODE -eq 0 -and $rev) {
      $commit = $rev.Trim()
      if (git status --porcelain 2>$null) { $commit += '+' + (Get-Date -Format 'MMddHHmm') }
    }
    $global:LASTEXITCODE = 0
  }
  Write-Host "Commit stamp: $commit"
  go build -trimpath -ldflags "-s -w -X main.commit=$commit" -o $Out ./cmd/goui
  if ($LASTEXITCODE) {
    if ($moved -and -not (Test-Path $Out)) { Move-Item $old $Out -Force }   # keep the last good exe
    throw "go build failed"
  }
  if ($moved) {
    Remove-Item $old -Force -ErrorAction SilentlyContinue
    if (Test-Path $old) { Write-Host "Old build still in use ($old); running goui keeps it until restarted." -ForegroundColor Yellow }
  }
  Write-Host "Built $Out ($([math]::Round((Get-Item $Out).Length/1MB,1)) MB)" -ForegroundColor Green
} finally { Pop-Location }
