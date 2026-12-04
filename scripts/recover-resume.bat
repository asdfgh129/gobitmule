@echo off
setlocal EnableExtensions
REM Rebuild the eD2k piece bitmap from the bytes already on disk.
REM Run this with the daemon STOPPED; otherwise the autosave overwrites the
REM repaired resume file. Works both when the resume still holds expected
REM hashes (verified match) and when they were lost (rebuild from disk data).
REM -size is the full file size from the ed2k link.

set "ROOT=F:\Users\bemin\WorkBuddy\ud"
cd /d "%ROOT%"
set "GOFLAGS="
set "GOTOOLCHAIN=local"
set "CGO_ENABLED=0"
set "GOMODCACHE=F:\DevCache\go-mod"
set "GOPROXY=off"

echo [1/4] Stopping daemon
taskkill /IM GoBitMule.exe /F >nul 2>&1

echo [2/4] Recovering video task bitmap (full size 491276629)
go run -buildvcs=false ./tools/ed2kresumerecover ^
  -state "%APPDATA%\ud\ed2k-resume\86c5b709d0fc796297824bf534f19245.json" ^
  -target "C:\Users\bemin\Downloads\ud\ed2k-out\Blacked - Zara - Petite Beauty Gets Filled Up By Bbc (18.01.2026) Rq.mp4" ^
  -size 491276629 -apply
if errorlevel 1 goto :fail

echo [3/4] Recovering Budgie task bitmap (full size 4121487360)
go run -buildvcs=false ./tools/ed2kresumerecover ^
  -state "%APPDATA%\ud\ed2k-resume\54810141da74b5cb09626dd8a8a338af.json" ^
  -target "C:\Users\bemin\Downloads\ud\ed2k-out\ubuntu-budgie-26.04-desktop-amd64.iso" ^
  -size 4121487360 -apply
if errorlevel 1 goto :fail

echo [4/4] Done. Start the daemon with: go run . run
echo RECOVER_OK
endlocal
exit /b 0

:fail
echo RECOVER_FAILED
endlocal
exit /b 1
