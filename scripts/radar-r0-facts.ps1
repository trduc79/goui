# R0 facts, short enough to type back.
# Run it in the remote session (where az / databricks / the factory access are):
#   powershell -ExecutionPolicy Bypass -File radar-r0-facts.ps1
# It only reads. It prints names, counts, codes and normalized messages - never
# a token, a secret or a data value. Every section is capped.
param([string]$Match)
$ErrorActionPreference = 'SilentlyContinue'
$cap = 3

function Say($k, $v) { '{0}={1}' -f $k, $(if ($null -eq $v -or "$v" -eq '') { '-' } else { "$v" }) }

# JSON from a command's output, from the first '[' or '{' on (a wrapper banner
# may come before it).
function JsonOf($text) {
  $t = ($text | Out-String)
  $i1 = $t.IndexOf('[')
  $i2 = $t.IndexOf('{')
  $i = if ($i1 -lt 0) { $i2 } elseif ($i2 -lt 0) { $i1 } else { [Math]::Min($i1, $i2) }
  if ($i -lt 0) { return $null }
  return ($t.Substring($i) | ConvertFrom-Json)
}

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

  # Factories of the default subscription; when it has none, say what the
  # other visible subscriptions have (the ADF may live in another one).
  $facs = @(JsonOf (az datafactory list --query "[].{rg:resourceGroup,name:name,id:id}" -o json 2>$null))
  $facs = @($facs | Where-Object { $_ -and $_.name })
  Say 'factories' $facs.Count
  if ($facs.Count -eq 0) {
    foreach ($sn in az account list --query "[].name" -o tsv 2>$null | Where-Object { $_ } | Select-Object -First 3) {
      $n = @(JsonOf (az datafactory list --subscription $sn --query "[].name" -o json 2>$null)).Count
      Say ('sub ' + $sn) ($n.ToString() + ' factories')
    }
    Say 'factories-hint' 'set one with az account set -s <name> and rerun'
  }
  $first = $null
  $scan = $facs
  if ($Match) {
    $scan = @($facs | Where-Object { $_.name -match $Match })
    Say 'factory-filter' ($Match + ' (' + $scan.Count.ToString() + ' matching)')
  }
  foreach ($f in $scan | Select-Object -First $cap) {
    # resourceGroup can be null in the list answer; the ARM id always has it.
    $frg = $f.rg
    if (-not $frg -and $f.id) { $frg = ($f.id -split '/')[4] }
    if (-not $frg) { continue }
    $pipes = @(JsonOf (az datafactory pipeline list -g $frg --factory-name $f.name --query "[].name" -o json 2>$null))
    Say ("factory " + $f.name) ($pipes.Count.ToString() + " pipelines")
    if (-not $first) { $first = [pscustomobject]@{ rg = $frg; name = $f.name; pipes = $pipes } }
  }

  if ($first) {
    $rg, $df = $first.rg, $first.name

    # The list carries the names only on this CLI, so sample the definitions:
    # the names that hint at SSIS/Databricks/master first, then the first ones.
    $defs = @{}
    $ssis = 0
    $databricks = 0
    $types = @{}
    $names = @(JsonOf (az datafactory pipeline list -g $rg --factory-name $df -o json 2>$null) | ForEach-Object { $_.name })
    $hinted = @($names | Where-Object { $_ -match '(?i)ssis|dbx|databricks|master|extract|exec' } | Select-Object -First 10)
    $sample = @($hinted + @($names | Select-Object -First 10)) | Select-Object -Unique -First 10
    foreach ($p in $sample) {
      $rawShow = (az datafactory pipeline show -g $rg --factory-name $df --name $p -o json 2>$null | Out-String)
      $d = JsonOf $rawShow
      $kids = @()
      $acts = @($d.properties.activities)
      if (-not $d.properties.activities) { $acts = @($d.activities) } # the show form may be flat
      foreach ($a in $acts) {
        $types[$a.type] = 1 + $types[$a.type]
        if ($a.type -eq 'ExecutePipeline') { $kids += $a.typeProperties.pipeline.referenceName }
        if ($a.type -eq 'ExecuteSSISPackage') { $ssis++ }
        if ($a.type -like 'Databricks*') { $databricks++ }
      }
      $defs[$p] = @($kids | Where-Object { $_ })
    }
    Say 'scanned' ($defs.Count.ToString() + ' pipeline definitions (sampled of ' + $names.Count + ')')
    Say 'sample' (($sample | Select-Object -First 3) -join ',')
    Say 'show-len' $rawShow.Length
    Say 'show-head' (($rawShow -replace '\s+', ' ').Substring(0, [Math]::Min(90, ($rawShow -replace '\s+', ' ').Length)))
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
    Say 'exec-depth-max' $max
    Say 'ssis-activities' $ssis
    Say 'dbx-activities' $databricks
    Say 'activity-types' (($types.GetEnumerator() | Sort-Object Value -Descending | Select-Object -First 5 | ForEach-Object { $_.Key + '=' + $_.Value }) -join ' ')

    # A week of failures: the leaf activity, its code and a safe message.
    $to = (Get-Date).ToUniversalTime()
    $from = $to.AddDays(-7)
    $a = $from.ToString('yyyy-MM-ddTHH:mm:ssZ')
    $b = $to.ToString('yyyy-MM-ddTHH:mm:ssZ')
    $runs = JsonOf (az datafactory pipeline-run query-by-factory -g $rg --factory-name $df --last-updated-after $a --last-updated-before $b --filters operand=Status operator=Equals values=Failed --query "[].{p:pipelineName,id:runId}" -o json 2>$null)
    Say 'failed-7d' (@($runs).Count)
    foreach ($r in @($runs) | Select-Object -First $cap) {
      $acts = JsonOf (az datafactory activity-run query-by-pipeline-run --run-id $r.id -g $rg --factory-name $df --last-updated-after $a --last-updated-before $b --query "[?status=='Failed'].{t:activityType,a:activityName,c:error.errorCode,m:error.message}" -o json 2>$null)
      foreach ($x in @($acts) | Select-Object -First 2) {
        Say 'fail' ($x.t + ' ' + $x.c + ' ' + (Norm $x.m))
      }
      if (-not $acts) { Say 'fail' ('run ' + $r.p + ' (no failed activity in the window)') }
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
  foreach ($l in (databricks auth profiles 2>$null | Select-Object -First 6)) {
    if ("$l".Trim()) { Say 'dbx-profile' ("$l".Trim()) }
  }
}

# ---- what only you can answer (one short line each) ----
Say 'reports?' 'name, SLA, audience/owner (up to 3)'
Say 'promises?' 'dataset by when (up to 3)'
Say 'compliance?' 'unattended watch ok? PBI token ok? volume counts ok?'
Say 'repos?' 'where the ETL code lives'
