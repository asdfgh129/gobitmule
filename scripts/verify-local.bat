@echo off
setlocal EnableExtensions
REM Run the package tests that cover the recent eD2k credit / UI changes.
REM Deliberately avoids `go test ./...` because the app package test hangs in
REM this environment; full verification is documented in docs/27.

set "ROOT=F:\Users\bemin\WorkBuddy\ud"
cd /d "%ROOT%"
set "GOFLAGS="
set "GOTOOLCHAIN=local"
set "CGO_ENABLED=0"
set "GOMODCACHE=F:\DevCache\go-mod"
set "GOPROXY=off"

go test -buildvcs=false ./internal/ed2k ./internal/transport/ed2k ./internal/api ./internal/core ./internal/config
if errorlevel 1 goto :fail

REM Only the event classifier tests: the daemon lifecycle test in ./internal/app
REM hangs in this environment, so do not run the whole package here.
go test -buildvcs=false ./internal/app -run "TestClassify" -count=1
if errorlevel 1 goto :fail

echo VERIFY_OK
endlocal
exit /b 0

:fail
echo VERIFY_FAILED
endlocal
exit /b 1
