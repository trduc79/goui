# R0 follow-ups, short enough to type back.
# Run it in the remote session:
#   powershell -ExecutionPolicy Bypass -File radar-r0-followup.ps1
#   powershell -ExecutionPolicy Bypass -File radar-r0-followup.ps1 -RG <rg> -DF <factory>
# It only reads. Names and counts - never a token, profile record or data value.
param([string]$RG, [string]$DF)
$ErrorActionPreference = 'SilentlyContinue'

function Say($k, $v) { '{0}={1}' -f $k, $(if ($null -eq $v -or "$v" -eq '') { '-' } else { "$v" }) }

$az = Get-Command az
Say 'az' ($(if ($az) { 'yes' } else { 'no' }))
if ($az) {
  Say 'sub' (az account show --query name -o tsv 2>$null)
  $exts = az extension list --query "[].name" -o tsv 2>$null
  Say 'adf-ext' ($(if (@($exts) -contains 'datafactory') { 'yes' } else { 'no - run: az extension add --name datafactory' }))

  # Every subscription this login can see (names only, capped).
  $subs = az account list --query "[?state=='Enabled'].name" -o json 2>$null | ConvertFrom-Json
  Say 'subscriptions' (@($subs).Count)
  foreach ($s in @($subs) | Select-Object -First 3) { Say 'sub' $s }

  # Factories: all of them, or the one you name.
  $facs = az datafactory list --query "[].{rg:resourceGroup,name:name}" -o json 2>$null | ConvertFrom-Json
  Say 'factories' (@($facs).Count)
  foreach ($f in @($facs) | Select-Object -First 5) { Say 'factory' ($f.rg + '/' + $f.name) }
  if (@($facs).Count -eq 0 -and $RG) {
    $one = az datafactory show -g $RG --factory-name $DF --query "resourceGroup + '/' + name" -o tsv 2>$null
    Say 'factory' ($(if ($one) { $one } else { "$RG/$DF not visible to this login" }))
  }

  # Storage accounts (robust against az wrapper noise).
  $n = az storage account list --query "length(@)" -o tsv 2>$null | Select-Object -Last 1
  if ("$n" -match '^\d+$') { Say 'storage-accounts' $n } else { Say 'storage-accounts' 'unreadable' }
}

# Check whether goui.exe is under the profile without printing local paths.
$found = Get-ChildItem $env:USERPROFILE -Filter goui.exe -Recurse -Depth 4 -ErrorAction SilentlyContinue | Select-Object -First 2
Say 'goui-exe-under-profile' ($(if ($found) { 'yes' } else { 'no (depth 4)' }))

# Do not print the CLI's profile table: it may include host and identity fields.
if (Get-Command databricks) {
  $profileLines = @(databricks auth profiles 2>$null)
  if ($LASTEXITCODE -eq 0) {
    Say 'dbx-profiles-sampled' (@($profileLines | Select-Object -Skip 1 | Where-Object { "$_".Trim() }).Count)
  } else {
    Say 'dbx-profiles-sampled' 'unreadable'
  }
}

# Still yours to answer, one short line each:
Say 'reports?' 'name, SLA, audience/owner (up to 3)'
Say 'promises?' 'dataset by when (up to 3)'
Say 'compliance?' 'unattended watch ok? PBI token ok? volume counts ok?'
Say 'repos?' 'where the ETL code lives'
