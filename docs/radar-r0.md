# Radar R0: what the remote session needs

The helper reads Azure, Databricks, SQL, SSIS and Power BI from the remote
session. This is the checklist for that box (docs/plan-radar.md, Phase R0), and
the short commands that prove each one.

## The tools

| Need | Check (short output) | If missing |
|---|---|---|
| az, logged in | `az account show --query name -o tsv` | `az login` |
| **datafactory extension** | `az extension list --query "[?name=='datafactory'].name" -o tsv` | `az extension add --name datafactory` |
| blob storage (core az, **no extension**) | `az storage blob show --help` | it is part of az; the login needs the **Storage Blob Data Reader** role on the containers, and the helper needs `GOUI_BLOB_ALLOW=account/container[/prefix],...` |
| Databricks CLI v0.200+ | `databricks --version` | install it; then `databricks auth login --profile <name>` (a person does this once) |
| SQL alias + login | the `GOUI_SQL_<ALIAS>_SERVER` setting in the .env next to goui.exe | set it; `ssis_logreader` on SSISDB for `ssis.*` |
| Power BI token | `az account get-access-token --resource https://analysis.windows.net/powerbi/api --query expires_on -o tsv` | conditional access may refuse it; that is an R0 finding |

`databricks` is **not** an az extension, and there is no az extension for it:
it is the separate Databricks CLI with a login profile. Blob storage needs no
extension either - only the role on the storage account.

## Installing an extension when TLS is inspected

A corporate proxy with a self-signed root makes `az extension add` fail with
"self-signed certificate in certificate chain". Either trust the root:

```powershell
$env:REQUESTS_CA_BUNDLE = "C:\path\to\corp-root.cer"
$env:CURL_CA_BUNDLE = $env:REQUESTS_CA_BUNDLE
az extension add --name datafactory
```

or, for this one install only, skip the check (insecure):

```powershell
$env:AZURE_CLI_DISABLE_CONNECTION_VERIFICATION = "1"
az extension add --name datafactory
Remove-Item Env:\AZURE_CLI_DISABLE_CONNECTION_VERIFICATION
```

The helper session that runs goui.exe may already have the extension: check
with `where.exe az` and `az extension list` there before installing anything.

## The scripts

- `scripts/radar-r0-facts.ps1` - the facts (subscription, factories, pipeline
  counts, sampled Execute Pipeline depth, SSIS/Databricks activities, recent
  failure types and bounded error codes, Power BI token availability, storage
  accounts, Databricks CLI and profile count).
- `scripts/radar-r0-followup.ps1` - the gaps (visible subscriptions, factories
  when the login sees none, the storage count, whether goui.exe is under the
  profile, and the profile count).

Both are read-only and cap the enumerated detail. They do not print raw
pipeline JSON, error messages or Databricks profile records. They still print
environment-specific subscription/factory/pipeline names: review the output
locally and copy only sanitized aggregates into repository notes. Sampled
counts and depths are not complete inventories.

## Roles (least privilege)

Data Factory Reader; Storage Blob Data Reader on the allowlisted containers
(plus a lease-capable role only where `-fix lease` is enabled, with the blobs listed in `GOUI_FIX_LEASE_ALLOW`); `ssis_logreader`
on SSISDB; `VIEW DEFINITION` for `sql.refs`; Power BI Viewer on the workspaces in
scope. Databricks acts as the user behind the login profile: prefer a read-only
account or group with CAN VIEW on the jobs.
