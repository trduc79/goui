# Import-DotEnv loads a .env file into the process environment the same way the
# goui binary does at runtime (internal/dotenv): blank lines and # comments are
# skipped, an optional "export " prefix and one pair of surrounding quotes are
# removed, only GOUI_/EDGEAI_ names are set, and an already set variable is
# never overridden. It prints the names it set, never the values.
function Import-DotEnv {
  param([string]$Path)
  if (-not $Path -or -not (Test-Path -LiteralPath $Path)) { return }
  foreach ($raw in Get-Content -LiteralPath $Path) {
    $line = $raw.Trim().TrimStart([char]0xFEFF)
    if ($line -eq '' -or $line.StartsWith('#')) { continue }
    if ($line.StartsWith('export ')) { $line = $line.Substring(7).Trim() }
    $i = $line.IndexOf('=')
    if ($i -lt 0) { continue }
    $name = $line.Substring(0, $i).Trim()
    $value = $line.Substring($i + 1).Trim()
    if ($value.Length -ge 2) {
      $first, $last = $value[0], $value[$value.Length - 1]
      if (($first -eq '"' -and $last -eq '"') -or ($first -eq "'" -and $last -eq "'")) {
        $value = $value.Substring(1, $value.Length - 2)
      }
    }
    if ($name -eq '' -or -not ($name.StartsWith('GOUI_') -or $name.StartsWith('EDGEAI_'))) { continue }
    if ($null -ne [Environment]::GetEnvironmentVariable($name)) { continue }
    [Environment]::SetEnvironmentVariable($name, $value)
    Write-Host "Loaded $name from $Path"
  }
}
