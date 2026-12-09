@echo off
setlocal EnableExtensions
cd /d "%~dp0"

rem Self-elevate. The elevated process starts this file again.
net session >nul 2>&1
if errorlevel 1 (
  echo Requesting administrator privileges...
  set "SELF=%~f0"
  powershell -NoProfile -ExecutionPolicy Bypass -Command "Start-Process -FilePath $env:SELF -Verb RunAs"
  exit /b
)

set "INSTALL_DIR=%ProgramFiles%\TransferExe"
set "DATA_ROOT=%ProgramData%\TransferExe"
set "TARGET=%INSTALL_DIR%\transfer.exe"

rem Stop only the installed copy, never a portable copy elsewhere.
powershell -NoProfile -ExecutionPolicy Bypass -Command "Get-Process transfer -ErrorAction SilentlyContinue | Where-Object { try { $_.Path -eq $env:TARGET } catch { $false } } | Stop-Process -Force -ErrorAction SilentlyContinue"
ping -n 2 127.0.0.1 >nul

netsh advfirewall firewall delete rule name="TRANSFER.EXE" >nul 2>&1
if errorlevel 1 echo WARNING: could not remove the firewall rule "TRANSFER.EXE".

powershell -NoProfile -ExecutionPolicy Bypass -Command "foreach($d in @([Environment]::GetFolderPath('Desktop'),[Environment]::GetFolderPath('Programs'),[Environment]::GetFolderPath('Startup'))){ Remove-Item -LiteralPath (Join-Path $d 'TRANSFER.EXE.lnk') -Force -ErrorAction SilentlyContinue }"

echo.
echo Uninstalling TRANSFER.EXE from "%INSTALL_DIR%".
echo.
set "DELDATA=N"
echo Delete uploaded data in "%DATA_ROOT%"?
set /p "DELDATA=Delete data? [y/N]: "
if not defined DELDATA set "DELDATA=N"

if /I "%DELDATA%"=="Y" (
  rmdir /s /q "%DATA_ROOT%" >nul 2>&1
) else (
  if exist "%DATA_ROOT%\install.dir" del /q "%DATA_ROOT%\install.dir" >nul 2>&1
)

echo.
echo Uninstall complete.
if /I not "%DELDATA%"=="Y" echo Data kept in "%DATA_ROOT%".

if /I "%~dp0"=="%INSTALL_DIR%\" (
  rem The running .bat lives in the folder being removed. Delete it from a
  rem detached helper after this process exits, so Windows releases the file.
  > "%TEMP%\TRANSFER-remove-install.bat" (
    echo @echo off
    echo cd /d "%%TEMP%%"
    echo ping -n 2 127.0.0.1 ^>nul
    echo rmdir /s /q "%INSTALL_DIR%"
    echo del "%%~f0"
  )
  start "" "%TEMP%\TRANSFER-remove-install.bat"
  echo Install folder removal started.
  exit /b 0
)

cd /d "%TEMP%"
rmdir /s /q "%INSTALL_DIR%" >nul 2>&1
if exist "%INSTALL_DIR%" (
  echo WARNING: could not remove "%INSTALL_DIR%". Close any open files and remove it manually.
  pause
  exit /b 1
)
exit /b 0
