@echo off
setlocal EnableExtensions
REM Start the locally built daemon with the same parameters used during testing.
REM Run scripts\build-local.bat first if dist\udd-local.exe is stale.

set "ROOT=F:\Users\bemin\WorkBuddy\ud"
cd /d "%ROOT%"
if not exist "dist\udd-local.exe" goto :missing
if not exist "config.yaml" goto :missing_config

dist\udd-local.exe --config config.yaml --listen 127.0.0.1:50196 --open-browser=false --log-level debug
exit /b %errorlevel%

:missing
echo dist\udd-local.exe not found. Run scripts\build-local.bat first.
exit /b 1

:missing_config
echo config.yaml not found in %ROOT%.
exit /b 1
