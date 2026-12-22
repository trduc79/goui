@echo off
rem Launch the goui MCP stdio server without PowerShell.
rem Resolves bin\goui.exe relative to the repository (not the caller's
rem directory) and runs "goui mcp" with stdin/stdout untouched, so the MCP
rem protocol still flows over stdio. Diagnostics go to stderr only.
rem Build the server first with build.ps1.
setlocal
set "exe=%~dp0..\bin\goui.exe"
if not exist "%exe%" (
  echo goui-mcp: goui.exe not found at "%exe%" - run build.ps1 first 1>&2
  exit /b 1
)
"%exe%" mcp
exit /b %ERRORLEVEL%
