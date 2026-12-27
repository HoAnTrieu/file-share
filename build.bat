@echo off
setlocal
cd /d "%~dp0"
set CGO_ENABLED=0
if "%VERSION%"=="" set VERSION=dev
go build -trimpath -ldflags="-H windowsgui -s -w -X main.version=%VERSION%" -o transfer.exe .
if errorlevel 1 exit /b 1
echo built transfer.exe (%VERSION%)
endlocal
