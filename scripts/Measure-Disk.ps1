# Measures the redirected drive from INSIDE the remote session (Phase D0 of
# docs/plan-disktalk.md) and leaves the report on the share, so the host can
# read it back and the defaults of the disk path can be checked against it.
#
#   .\Measure-Disk.ps1                          # \\tsclient\G\goui-disk, 16 MB per run
#   .\Measure-Disk.ps1 -Share \\tsclient\G\goui-disk -SizeMB 64 -Through
#   .\Measure-Disk.ps1 -Quick                   # one file at a time, no write-through
#
# Run it inside the remote desktop session, with goui.exe next to it (or -Goui).
# It writes only in its own folder on the share (the bench removes it unless
# -Keep) and one report file at the share's root. Nothing else is touched.
# Windows PowerShell 5.1 is the target.
param(
  [string]$Share = '',
  [string]$Goui = '',
  [int]$SizeMB = 16,
  [int]$Tries = 20,
  [string]$Streams = '1,2,4',
  [switch]$Through,
  [switch]$Quick,
  [switch]$Keep,
  [switch]$Full          # the whole table instead of the compact summary
)
$ErrorActionPreference = 'Stop'

function Say($s) { Write-Host $s }

if ($SizeMB -lt 1) { throw '-SizeMB must be at least 1' }
if ($Tries -lt 1) { throw '-Tries must be at least 1' }

# ---- the tools and the share ----
if (-not $Goui) {
  $here = Join-Path $PSScriptRoot 'goui.exe'
  if (Test-Path $here) { $Goui = $here }
  else {
    $cmd = Get-Command goui.exe -ErrorAction SilentlyContinue
    if ($cmd) { $Goui = $cmd.Source }
  }
}
if (-not $Goui -or -not (Test-Path $Goui)) {
  throw 'goui.exe not found: put it next to this script, or pass -Goui <path>'
}
# goui.exe reads a .env next to itself; PowerShell does not, so the same file is
# read here (KEY=VALUE lines, # comments). A variable already set wins.
$envFile = Join-Path $PSScriptRoot '.env'
if (Test-Path $envFile) {
  foreach ($line in Get-Content $envFile) {
    $l = $line.Trim()
    if (-not $l -or $l.StartsWith('#')) { continue }
    if ($l -match '^export\s+') { $l = $l.Substring(7) }
    $i = $l.IndexOf('=')
    if ($i -lt 1) { continue }
    $k = $l.Substring(0, $i).Trim()
    $v = $l.Substring($i + 1).Trim().Trim('"').Trim("'")
    if (-not [Environment]::GetEnvironmentVariable($k)) { Set-Item -Path "env:$k" -Value $v }
  }
}
if (-not $Share) {
  # This script runs in the remote session, where GOUI_DISK is the share's name;
  # GOUI_DISK_DIR is the host's view and only a fallback.
  if ($env:GOUI_DISK) { $Share = $env:GOUI_DISK }
  elseif ($env:GOUI_DISK_DIR) { $Share = $env:GOUI_DISK_DIR }
  else { $Share = '\\tsclient\G\goui-disk' }
}
if (-not (Test-Path $Share)) {
  Say "The share $Share is not there."
  if (Test-Path '\\tsclient') {
    Say 'Redirected drives the session offers:'
    Get-ChildItem '\\tsclient' | ForEach-Object { Say ('  ' + $_.FullName) }
  } else {
    Say 'There is no \\tsclient at all: drive redirection is off (mstsc: Local Resources -> More -> Drives).'
  }
  throw "share not found: $Share"
}

# ---- the facts (the plan's D0 table needs them next to the numbers) ----
$facts = New-Object System.Collections.Generic.List[string]
$facts.Add("date          $(Get-Date -Format o)")
$facts.Add("machine       $env:COMPUTERNAME  user $env:USERNAME  session $env:SESSIONNAME")
if ($env:CLIENTNAME) { $facts.Add("rdp client    $env:CLIENTNAME") }
$facts.Add("powershell    $($PSVersionTable.PSVersion)  ($([Environment]::OSVersion.VersionString))")
$facts.Add("goui          goui.exe at $Goui")
$full = (Get-Item $Share).FullName
$facts.Add("share         $full")
if ($full -match '^[A-Za-z]:') {
  try {
    $di = New-Object System.IO.DriveInfo ($full.Substring(0, 2))
    $facts.Add("share volume  $($di.DriveType), $([math]::Round($di.AvailableFreeSpace / 1MB)) MB free of $([math]::Round($di.TotalSize / 1MB)) MB")
  } catch {
    $facts.Add("share volume  (not readable: $($_.Exception.Message))")
  }
} else {
  $facts.Add('share volume  a redirected path; its free space is the host''s to report (goui disk ls)')
}
if (Test-Path '\\tsclient') {
  $facts.Add('redirected    ' + ((Get-ChildItem '\\tsclient' | ForEach-Object { $_.Name }) -join ', '))
} else {
  $facts.Add('redirected    none (no \\tsclient)')
}

# ---- the measurement ----
$goArgs = @('disk', 'bench', '-disk-dir', $Share, '-mb', $SizeMB, '-tries', $Tries)
if ($Quick) {
  $goArgs += @('-streams', '1', '-through=false')
} else {
  $thValue = 'false'
  if ($Through) { $thValue = 'true' }
  $goArgs += @('-streams', $Streams, "-through=$thValue")
}
if ($Keep) { $goArgs += '-keep' }
if (-not $Full) { $goArgs += '-short' }
Say ''
Say ("Measuring $Share with {0} MB per run (this can take a while on a slow drive)..." -f $SizeMB)
$output = @()
$exit = 0
$prev = $ErrorActionPreference
# 5.1 turns a native command's stderr (merged by 2>&1) into a terminating error
# under 'Stop'; the report must be written even then.
$ErrorActionPreference = 'Continue'
try {
  $output = & $Goui @goArgs 2>&1
  $exit = $LASTEXITCODE
} finally {
  $ErrorActionPreference = $prev
  if ($null -eq $exit) { $exit = 0 }

  # ---- the report, left on the share for the host ----
  $report = @()
  $report += '# goui disk bench report'
  $report += ''
  $report += "## facts (bench exit code $exit)"
  $report += $facts
  $report += ''
  $report += '## bench'
  $report += $output
  $report += ''
  $report += '## still to do by hand (needs the host side)'
  $report += '- end-to-end delay: after a `goui remote disk probe`, `goui disk ls` on the host shows when the file was seen.'
  $report += '- disconnect: unplug or minimize the RDP client during a big write and watch the helper log.'
  $report += '- billboard busy vs idle: run the bench while a screen request runs, and compare.'
  $report += '- antivirus: an exclusion is an IT decision; the close times above include any scanning.'
  $report += '- whether the host drive is a local folder or a network share is checked on the host.'
  $name = 'goui-bench-' + $env:COMPUTERNAME + '-' + (Get-Date -Format 'yyyyMMdd-HHmmss-fff') + '.txt'
  $file = Join-Path $Share $name
  try {
    $report | Set-Content -Path $file -Encoding UTF8
  } catch {
    $file = Join-Path $PSScriptRoot $name
    $report | Set-Content -Path $file -Encoding UTF8
    Say "The share is not writable; the report is next to the script instead."
  }
  Say ''
  $output | ForEach-Object { Say $_ }
  Say ''
  Say "The report is: $file"
  Say 'Send it back (it is in the redirected folder on the host) and I will fill in metrics-and-tuning.md.'
}
if ($exit -ne 0) { exit $exit }
