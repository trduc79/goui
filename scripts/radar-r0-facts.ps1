# R0 facts, short enough to type back.
# Run it in the remote session (where az / databricks / the factory access are):
#   powershell -ExecutionPolicy Bypass -File r0.ps1
# It only reads. It prints names, counts, codes and normalized messages - never
# a token, a secret or a data value. Every section is capped.
$ErrorActionPreference = 'SilentlyContinue'
$cap = 3

function Say($k, $v) { '{0}={1}' -f $k, $(if ($null -eq $v -or "$v" -eq '') { '-' } else { "$v" }) }

# A message with no data values: numbers, GUIDs and quoted values go.
function Norm($m) {
  if (-not $m) { return '' }
  $m = $m -replace '\s+', ' '
  $m = $m -replace 'https?://[^\s''"<>]+', { param($u) ($u -split '[?#]')[0] }
  $m = $m -replace '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}', '*'
  $m = $m -replace "'[^']*'", "'?'"
  $m = $m -replace '\d+', '#'
  if ($m.Length -gt 90) { $m = $m.Substring(0, 90) + '...' }
  return $m
}

Say 'host' ([Environment]::MachineName)
Say 'ps' ($PSVersionTable.PSVersion.ToString())
$goui = Get-Command goui
Say 'goui' ($(if ($goui) { (goui version 2>$null | Select-Object -First 1) } else { 'no' }))

# ---- az / ADF ----
$az = Get-Command az
Say 'az' ($(if ($az) { 'yes' } else { 'no' }))
if ($az) {
  Say 'sub' (az account show --query name -o tsv 2>$null)
  $exts = az extension list --query "[].name" -o tsv 2>$null
  Say 'adf-ext' ($(if (@($exts) -contains 'datafactory') { 'yes' } else { 'no - run: az extension add --name datafactory' }))
  # TSV lines, filtered: a wrapper banner before the output must not break it.
  $raw = @(az datafactory list --query "[].resourceGroup + '/' + name" -o tsv 2>$null |
    ForEach-Object { "$_".Trim() } | Where-Object { $_ -match '^[^/\s]+/[^/\s]+$' })
  Say 'factories' $raw.Count
  if ($raw.Count -eq 0) {
    $firstLine = az datafactory list -o tsv 2>$null | Where-Object { "$_".Trim() } | Select-Object -First 1
    Say 'factories-hint' ((Norm "$firstLine") + ' (default subscription; try az account set -s <name>)')
  }
  $first = $null
  foreach ($fg in $raw | Select-Object -First $cap) {
    $f = [pscustomobject]@{ rg = ($fg -split '/')[0]; name = ($fg -split '/')[1] }
    $pipes = @(az datafactory pipeline list -g $f.rg --factory-name $f.name --query "[].name" -o tsv 2>$null |
      ForEach-Object { "$_".Trim() } | Where-Object { $_ -match '^[^/\s]+$' })
    Say ("factory " + $f.name) ($pipes.Count.ToString() + " pipelines")
    if (-not $first) { $first = [pscustomobject]@{ rg = $f.rg; name = $f.name; pipes = $pipes } }
  }

  if ($first) {
    $rg, $df = $first.rg, $first.name
    # Definitions of a few pipelines: Execute Pipeline depth and SSIS use.
    # One list call carries every pipeline definition of the factory: scan them all.
    $defs = @{}
    $ssis = 0
    $databricks = 0
    $all = az datafactory pipeline list -g $rg --factory-name $df -o json 2>$null | ConvertFrom-Json
    foreach ($d in @($all)) {
      $kids = @()
      foreach ($a in @($d.properties.activities)) {
        if ($a.type -eq 'ExecutePipeline') { $kids += $a.typeProperties.pipeline.referenceName }
        if ($a.type -eq 'ExecuteSSISPackage') { $ssis++ }
        if ($a.type -like 'Databricks*') { $databricks++ }
      }
      $defs[$d.name] = @($kids | Where-Object { $_ })
    }
    Say 'scanned' ($defs.Count.ToString() + ' pipeline definitions')
    $max = 0
    foreach ($p in $defs.Keys) {
      $cur, $n, $seen = $p, 1, @{}
      while ($defs.ContainsKey($cur) -and -not $seen[$cur]) {
        $seen[$cur] = $true
        $kid = @($defs[$cur]) | Select-Object -First 1
        if (-not $kid) { break }
        $n++; $cur = $kid
      }
      if ($n -gt $max) { $max = $n }
    }
    Say 'exec-depth-max' ($max.ToString() + ' (of 8 sampled)')
    Say 'ssis-activities' $ssis
    Say 'dbx-activities' $databricks

    # A few recent failures: the leaf activity, its code and a safe message.
    $to = (Get-Date).ToUniversalTime()
    $from = $to.AddDays(-7)
    $a = $from.ToString('yyyy-MM-ddTHH:mm:ssZ')
    $b = $to.ToString('yyyy-MM-ddTHH:mm:ssZ')
    $runs = az datafactory pipeline-run query-by-factory -g $rg --factory-name $df --last-updated-after $a --last-updated-before $b --filters operand=Status operator=Equals values=Failed --query "[].{p:pipelineName,id:runId}" -o json 2>$null | ConvertFrom-Json
    Say 'failed-7d' (@($runs).Count)
    foreach ($r in @($runs) | Select-Object -First $cap) {
      $acts = az datafactory activity-run query-by-pipeline-run --run-id $r.id -g $rg --factory-name $df --last-updated-after $a --last-updated-before $b --query "[?status=='Failed'].{t:activityType,a:activityName,c:error.errorCode,m:error.message}" -o json 2>$null | ConvertFrom-Json
      foreach ($x in @($acts) | Select-Object -First 2) {
        Say 'fail' ($x.t + ' ' + $x.c + ' ' + (Norm $x.m))
      }
    }

    # Does the helper's az login reach Power BI? (yes/no, no token)
    $pbi = az account get-access-token --resource https://analysis.windows.net/powerbi/api --query expires_on -o tsv 2>$null
    Say 'pbi-token' ($(if ($pbi) { 'yes' } else { 'no' }))
  }
  $n = az storage account list --query "length(@)" -o tsv 2>$null | Select-Object -Last 1
  if ("$n" -match '^\d+$') { Say 'storage-accounts' $n } else { Say 'storage-accounts' '-' }
}

# ---- Databricks CLI ----
$dbx = Get-Command databricks
Say 'dbx-cli' ($(if ($dbx) { (databricks --version 2>$null | Select-Object -First 1) } else { 'no' }))
if ($dbx) {
  $profiles = databricks auth profiles 2>$null | Select-Object -First 6
  foreach ($l in $profiles) { if ("$l".Trim()) { Say 'dbx-profile' ("$l".Trim()) } }
}

# ---- what only you can answer (one short line each) ----
Say 'reports?' 'name, SLA, audience/owner (up to 3)'
Say 'promises?' 'dataset by when (up to 3)'
Say 'compliance?' 'unattended watch ok? PBI token ok? volume counts ok?'
Say 'repos?' 'where the ETL code lives'
