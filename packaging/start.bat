@echo off
setlocal EnableExtensions
cd /d "%~dp0"

if not exist "%~dp0transfer.exe" (
  echo ERROR: transfer.exe was not found next to start.bat.
  pause
  exit /b 1
)

rem Installed mode is detected by the marker written by install.bat.
set "INSTALLED="
if exist "%ProgramData%\TransferExe\install.dir" set /p INSTALLED=<"%ProgramData%\TransferExe\install.dir"
if /I "%INSTALLED%"=="%~dp0" (
  set "DATA=%ProgramData%\TransferExe\data"
) else (
  set "DATA=%~dp0data"
)

if not exist "%DATA%" mkdir "%DATA%"
start "" "%~dp0transfer.exe" --data "%DATA%"
exit /b 0
