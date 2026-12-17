<#
.SYNOPSIS
  Launch the goui MCP stdio server for an OpenCode project config.

.DESCRIPTION
  OpenCode starts this script with the repository as its working directory.
  It resolves bin\goui.exe relative to the repository (not the caller's
  directory) and runs `goui mcp` with stdin/stdout untouched, so the MCP
  protocol still flows over stdio. Diagnostics go to stderr only.

  Build the server first with .\build.ps1.

.EXAMPLE
  .\scripts\Start-GouiMCP.ps1
#>
param()

$ErrorActionPreference = 'Stop'

function Write-Err([string]$Message) {
    [Console]::Error.WriteLine("goui-mcp: $Message")
}

$root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $root 'bin\goui.exe'
if (-not (Test-Path -LiteralPath $exe)) {
    Write-Err "goui.exe not found at $exe - run .\build.ps1 first"
    exit 1
}

& $exe mcp
exit $LASTEXITCODE
