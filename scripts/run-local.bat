@echo off
setlocal EnableExtensions
REM Start the locally built daemon with the same parameters used during testing.
REM Run scripts\build-local.bat first if dist\udd-local.exe is stale.

set "ROOT=F:\Users\bemin\WorkBuddy\ud"
cd /d "%ROOT%"
if not exist "dist\udd-local.exe" goto :missing
if not exist "config.yaml" goto :missing_config

REM Output stays on the console by default. To keep a full debug log for
REM resume/credit regressions, set UDD_LOG_FILE first, for example:
REM   set UDD_LOG_FILE=dist\udd-local-run.log
if defined UDD_LOG_FILE (
  echo Logging daemon output to %UDD_LOG_FILE%
  dist\udd-local.exe --config config.yaml --listen 127.0.0.1:50196 --open-browser=false --log-level debug > "%UDD_LOG_FILE%" 2>&1
) else (
  dist\udd-local.exe --config config.yaml --listen 127.0.0.1:50196 --open-browser=false --log-level debug
)
exit /b %errorlevel%

:missing
echo dist\udd-local.exe not found. Run scripts\build-local.bat first.
exit /b 1

:missing_config
echo config.yaml not found in %ROOT%.
exit /b 1
