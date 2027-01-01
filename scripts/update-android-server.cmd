@echo off
setlocal
set "SERAPH_PHONE_PWSH=%~dp0..\tools\pwsh7\pwsh.exe"
if not exist "%SERAPH_PHONE_PWSH%" (
  echo Project PowerShell 7 runtime is missing.
  exit /b 1
)
"%SERAPH_PHONE_PWSH%" -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0update-android-server.ps1" %*
exit /b %ERRORLEVEL%
