@echo off
setlocal EnableExtensions
REM Build local Windows artifacts for ud from the repository root.
REM Double-click this file, or run: scripts\build-local.bat

set "ROOT=F:\Users\bemin\WorkBuddy\ud"
cd /d "%ROOT%"
if errorlevel 1 goto :fail

REM WorkBuddy/sandbox exports GOFLAGS=-buildvcs=false globally. In this module
REM that makes `go build` hang before invoking the compiler. Clear the env var
REM and pass -buildvcs=false on the command line instead.
set "GOFLAGS="
set "GOTOOLCHAIN=local"
set "CGO_ENABLED=0"
set "GOMODCACHE=F:\DevCache\go-mod"
set "GOPROXY=off"

REM npm is not on PATH in this shell. Prefer the WorkBuddy-bundled Node, then
REM a system install, then whatever `where npm` can find. npm.cmd uses its own
REM node.exe, so no separate NODE_PATH setup is needed.
set "NPM_CMD="
if exist "C:\Users\bemin\.workbuddy\binaries\node\versions\22.22.2-6\npm.cmd" set "NPM_CMD=C:\Users\bemin\.workbuddy\binaries\node\versions\22.22.2-6\npm.cmd"
if not defined NPM_CMD if exist "%ProgramFiles%\nodejs\npm.cmd" set "NPM_CMD=%ProgramFiles%\nodejs\npm.cmd"
if not defined NPM_CMD for /f "delims=" %%P in ('where npm 2^>nul') do if not defined NPM_CMD set "NPM_CMD=%%P"
if not defined NPM_CMD goto :npm_missing

REM package.json's build script calls `npm run typecheck` recursively, so the
REM npm/node directory must also be on PATH, not just NPM_CMD.
for %%D in ("%NPM_CMD%") do set "PATH=%%~dpD;%PATH%"

echo [1/4] Build embedded Web UI (internal/api/ui/index.html)
cd /d "%ROOT%\web"
if exist "%ROOT%\internal\api\ui" rmdir /S /Q "%ROOT%\internal\api\ui"
call "%NPM_CMD%" run build
if errorlevel 1 goto :fail

echo [2/4] Build dist\udd-local.exe
cd /d "%ROOT%"
go build -buildvcs=false -o "dist\udd-local.exe" ".\cmd\udd"
if errorlevel 1 goto :fail

echo [3/4] Build dist\udctl-local.exe
go build -buildvcs=false -o "dist\udctl-local.exe" ".\cmd\udctl"
if errorlevel 1 goto :fail

echo [4/4] Smoke check
"dist\udctl-local.exe" version
if errorlevel 1 goto :fail

echo BUILD_OK
endlocal
exit /b 0

:npm_missing
echo npm not found. Install Node.js or add npm.cmd to PATH.
endlocal
exit /b 1

:fail
echo BUILD_FAILED
endlocal
exit /b 1
